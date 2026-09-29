package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	releasepkg "github.com/Ithildur/virtoka/internal/release"
	"github.com/Ithildur/virtoka/internal/version"
)

// CurrentRelease returns the installed Panel release version and digest.
func (s *Platform) CurrentRelease(ctx context.Context) (string, string, error) {
	var productVersion, digest string
	if err := s.db.QueryRowContext(ctx, `SELECT release_version, release_digest
		FROM platform_state WHERE singleton = 1`).Scan(&productVersion, &digest); err != nil {
		return "", "", fmt.Errorf("read installed release: %w", err)
	}
	return productVersion, digest, nil
}

// InitializePlatformRelease anchors a clean installation to an already verified release.
func (tx *PlatformTx) InitializePlatformRelease(ctx context.Context, productVersion, digest string) error {
	imported, found, err := getImportedRelease(ctx, tx.rw, productVersion)
	if err != nil {
		return err
	}
	if !found || imported.Digest != digest {
		return fmt.Errorf("%w: initial release is not imported and verified", ErrInvalid)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE platform_state SET
		release_version = ?, release_digest = ?, mode = 'ready', updated_at = ?
		WHERE singleton = 1 AND release_version = '' AND release_digest = ''
		  AND mode IN ('starting', 'reconciling')`, productVersion, digest, databaseTime(tx.now))
	if err != nil {
		return dbError(err)
	}
	return requireChanged(result)
}

// BeginReleaseUpdate enters the Panel maintenance window and queues every
// enrolled Node for delivery after the Panel candidate commits.
func (tx *PlatformTx) BeginReleaseUpdate(ctx context.Context, candidateVersion string,
	actor domain.PrincipalRef) (releasepkg.UpdateTransaction, error) {
	if (actor.Kind != domain.PrincipalKindUser && actor.Kind != domain.PrincipalKindAPIToken) ||
		actor.ID == "" || actor.Role != domain.RoleAdministrator {
		return releasepkg.UpdateTransaction{}, fmt.Errorf("%w: update actor is invalid", ErrInvalid)
	}
	candidate, found, err := getImportedRelease(ctx, tx.rw, candidateVersion)
	if err != nil {
		return releasepkg.UpdateTransaction{}, err
	}
	if !found {
		return releasepkg.UpdateTransaction{}, ErrNotFound
	}
	var pendingNodes int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM update_hosts
		WHERE state IN ('queued', 'running')`).Scan(&pendingNodes); err != nil {
		return releasepkg.UpdateTransaction{}, err
	}
	if pendingNodes != 0 {
		return releasepkg.UpdateTransaction{}, fmt.Errorf("%w: the previous release still has pending Node deliveries", ErrConflict)
	}
	var currentVersion, currentDigest, mode string
	if err := tx.rw.QueryRowContext(ctx, `SELECT release_version, release_digest, mode
		FROM platform_state WHERE singleton = 1`).Scan(&currentVersion, &currentDigest, &mode); err != nil {
		return releasepkg.UpdateTransaction{}, err
	}
	if mode != "ready" || currentVersion == "" || !validSHA256Digest(currentDigest) ||
		!version.Newer(candidateVersion, currentVersion) {
		return releasepkg.UpdateTransaction{}, fmt.Errorf("%w: platform cannot begin this release update", ErrConflict)
	}
	id, err := newID("update")
	if err != nil {
		return releasepkg.UpdateTransaction{}, err
	}
	now := databaseTime(tx.now)
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO update_transactions (
		id, candidate_version, candidate_digest, previous_version, phase,
		outcome, actor_kind, actor_id, actor_role, started_at, updated_at
	) VALUES (?, ?, ?, ?, 'preflight', 'pending', ?, ?, ?, ?, ?)`,
		id, candidateVersion, candidate.Digest, currentVersion,
		actor.Kind, actor.ID, actor.Role, now, now)
	if err != nil {
		return releasepkg.UpdateTransaction{}, dbError(err)
	}
	rows, err := tx.rw.QueryContext(ctx, `SELECT id, version, release_digest FROM hosts
		WHERE lifecycle = 'enrolled' ORDER BY id`)
	if err != nil {
		return releasepkg.UpdateTransaction{}, err
	}
	var hosts []releasepkg.UpdateHost
	for rows.Next() {
		var host releasepkg.UpdateHost
		var nodeVersion string
		if err := rows.Scan(&host.HostID, &nodeVersion, &host.OldDigest); err != nil {
			_ = rows.Close()
			return releasepkg.UpdateTransaction{}, err
		}
		if !validSHA256Digest(host.OldDigest) {
			_ = rows.Close()
			return releasepkg.UpdateTransaction{}, fmt.Errorf("%w: Host has no committed release digest", ErrConflict)
		}
		if !version.Newer(candidate.Manifest.NodeVersion, nodeVersion) &&
			(nodeVersion != candidate.Manifest.NodeVersion || host.OldDigest != candidate.Digest) {
			_ = rows.Close()
			return releasepkg.UpdateTransaction{}, fmt.Errorf("%w: Host %d cannot upgrade Node from %s to %s", ErrConflict, host.HostID, nodeVersion, candidate.Manifest.NodeVersion)
		}
		host.State = releasepkg.UpdateHostQueued
		host.NextAttemptAt = tx.now
		hosts = append(hosts, host)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return releasepkg.UpdateTransaction{}, err
	}
	if err := rows.Close(); err != nil {
		return releasepkg.UpdateTransaction{}, err
	}
	for _, host := range hosts {
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO update_hosts (
			update_id, host_id, old_digest, state, next_attempt_at
		) VALUES (?, ?, ?, 'queued', ?)`, id, host.HostID, host.OldDigest, now); err != nil {
			return releasepkg.UpdateTransaction{}, dbError(err)
		}
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE platform_state SET mode = 'maintenance', updated_at = ?
		WHERE singleton = 1 AND mode = 'ready'`, now)
	if err != nil {
		return releasepkg.UpdateTransaction{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return releasepkg.UpdateTransaction{}, ErrConflict
	}
	return releasepkg.UpdateTransaction{
		ID: id, CandidateVersion: candidateVersion, CandidateDigest: candidate.Digest,
		PreviousVersion: currentVersion, Phase: releasepkg.UpdatePreflight,
		Outcome: releasepkg.UpdateOutcomePending, Actor: actor,
		StartedAt: tx.now, UpdatedAt: tx.now, Hosts: hosts,
	}, nil
}

// AbortReleaseUpdateBeforePanelSwitch closes a preparation that did not cross
// the database migration or Panel switch boundary.
func (tx *PlatformTx) AbortReleaseUpdateBeforePanelSwitch(ctx context.Context, id string,
	productVersion, digest string) (releasepkg.UpdateTransaction, error) {
	update, err := getReleaseUpdate(ctx, tx.rw, id)
	if err != nil {
		return releasepkg.UpdateTransaction{}, err
	}
	effective := update.Phase
	if effective == releasepkg.UpdateIncomplete {
		effective = update.ResumePhase
	}
	if update.CandidateVersion != productVersion || update.CandidateDigest != digest ||
		update.Outcome != releasepkg.UpdateOutcomePending ||
		(effective != releasepkg.UpdatePreflight && effective != releasepkg.UpdateDraining) {
		return releasepkg.UpdateTransaction{}, fmt.Errorf("%w: release update crossed the Panel switch boundary", ErrConflict)
	}
	now := databaseTime(tx.now)
	result, err := tx.rw.ExecContext(ctx, `UPDATE update_transactions SET
		phase = 'complete', resume_phase = '', outcome = 'aborted', updated_at = ?, finished_at = ?
		WHERE id = ? AND outcome = 'pending'`, now, now, id)
	if err != nil {
		return releasepkg.UpdateTransaction{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return releasepkg.UpdateTransaction{}, ErrConflict
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE update_hosts SET state = 'skipped', finished_at = ?
		WHERE update_id = ? AND state = 'queued'`, now, id); err != nil {
		return releasepkg.UpdateTransaction{}, dbError(err)
	}
	stateResult, err := tx.rw.ExecContext(ctx, `UPDATE platform_state SET mode = 'ready', updated_at = ?
		WHERE singleton = 1 AND release_version = ? AND mode IN ('maintenance', 'update_incomplete')`,
		now, update.PreviousVersion)
	if err != nil {
		return releasepkg.UpdateTransaction{}, dbError(err)
	}
	if err := requireChanged(stateResult); err != nil {
		return releasepkg.UpdateTransaction{}, ErrConflict
	}
	return getReleaseUpdate(ctx, tx.rw, id)
}

// AdvanceReleaseUpdate moves one Panel phase and waits for ordinary mutating
// operations to drain before the root updater stops the Panel.
func (tx *PlatformTx) AdvanceReleaseUpdate(ctx context.Context, id string, expected,
	next releasepkg.UpdatePhase) (releasepkg.UpdateTransaction, error) {
	if !allowedUpdateTransition(expected, next) {
		return releasepkg.UpdateTransaction{}, fmt.Errorf("%w: release update transition is invalid", ErrInvalid)
	}
	if expected == releasepkg.UpdatePreflight && next == releasepkg.UpdateDraining {
		var active bool
		if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM operations operation
			WHERE `+activeOperationSQL+` AND type <> 'release.update'
		)`).Scan(&active); err != nil {
			return releasepkg.UpdateTransaction{}, err
		}
		if active {
			return releasepkg.UpdateTransaction{}, fmt.Errorf("%w: active Operations must resolve before update", ErrConflict)
		}
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE update_transactions SET phase = ?, updated_at = ?
		WHERE id = ? AND phase = ? AND outcome = 'pending'`, next, databaseTime(tx.now), id, expected)
	if err != nil {
		return releasepkg.UpdateTransaction{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return releasepkg.UpdateTransaction{}, fmt.Errorf("%w: release update phase changed", ErrConflict)
	}
	return getReleaseUpdate(ctx, tx.rw, id)
}

// CompleteReleaseUpdate commits only the Panel release. Node deliveries remain
// queued and do not hold the control plane in maintenance.
func (tx *PlatformTx) CompleteReleaseUpdate(ctx context.Context, id string) (releasepkg.UpdateTransaction, error) {
	update, err := getReleaseUpdate(ctx, tx.rw, id)
	if err != nil {
		return releasepkg.UpdateTransaction{}, err
	}
	if update.Phase != releasepkg.UpdateCommitting {
		return releasepkg.UpdateTransaction{}, fmt.Errorf("%w: release update is not committing", ErrConflict)
	}
	now := databaseTime(tx.now)
	result, err := tx.rw.ExecContext(ctx, `UPDATE update_transactions SET
		phase = 'complete', outcome = 'committed', updated_at = ?, finished_at = ?
		WHERE id = ? AND phase = 'committing' AND outcome = 'pending'`, now, now, id)
	if err != nil {
		return releasepkg.UpdateTransaction{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return releasepkg.UpdateTransaction{}, ErrConflict
	}
	stateResult, err := tx.rw.ExecContext(ctx, `UPDATE platform_state SET
		release_version = ?, release_digest = ?, mode = 'ready', updated_at = ?
		WHERE singleton = 1 AND release_version = ? AND mode = 'maintenance'`,
		update.CandidateVersion, update.CandidateDigest, now, update.PreviousVersion)
	if err != nil {
		return releasepkg.UpdateTransaction{}, dbError(err)
	}
	if err := requireChanged(stateResult); err != nil {
		return releasepkg.UpdateTransaction{}, ErrConflict
	}
	after, err := json.Marshal(map[string]any{
		"version": update.CandidateVersion, "digest": update.CandidateDigest,
	})
	if err != nil {
		return releasepkg.UpdateTransaction{}, err
	}
	if _, err := tx.AppendAudit(ctx, AuditCreate{
		RequestID: "release-update:" + update.ID,
		Actor:     update.Actor,
		Action:    "release.update.committed",
		Resource:  domain.ResourceRef{Kind: domain.ResourceKindRelease, ID: update.CandidateVersion},
		After:     after,
		Result:    domain.AuditSucceeded,
	}); err != nil {
		return releasepkg.UpdateTransaction{}, err
	}
	return getReleaseUpdate(ctx, tx.rw, id)
}

// MarkReleaseUpdateIncomplete keeps writes disabled and exposes the exact Panel phase to resume.
func (tx *PlatformTx) MarkReleaseUpdateIncomplete(ctx context.Context, id string) (releasepkg.UpdateTransaction, error) {
	result, err := tx.rw.ExecContext(ctx, `UPDATE update_transactions SET
		resume_phase = phase, phase = 'update_incomplete', updated_at = ?
		WHERE id = ? AND phase NOT IN ('complete', 'update_incomplete') AND outcome = 'pending'`, databaseTime(tx.now), id)
	if err != nil {
		return releasepkg.UpdateTransaction{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return releasepkg.UpdateTransaction{}, ErrConflict
	}
	stateResult, err := tx.rw.ExecContext(ctx, `UPDATE platform_state SET mode = 'update_incomplete', updated_at = ?
		WHERE singleton = 1 AND mode = 'maintenance'`, databaseTime(tx.now))
	if err != nil {
		return releasepkg.UpdateTransaction{}, dbError(err)
	}
	if err := requireChanged(stateResult); err != nil {
		return releasepkg.UpdateTransaction{}, ErrConflict
	}
	return getReleaseUpdate(ctx, tx.rw, id)
}

// ResumeReleaseUpdate restores the recorded Panel phase without inferring state from Node reachability.
func (tx *PlatformTx) ResumeReleaseUpdate(ctx context.Context, id string) (releasepkg.UpdateTransaction, error) {
	update, err := getReleaseUpdate(ctx, tx.rw, id)
	if err != nil {
		return releasepkg.UpdateTransaction{}, err
	}
	if update.Phase != releasepkg.UpdateIncomplete || update.ResumePhase == "" ||
		update.Outcome != releasepkg.UpdateOutcomePending {
		return releasepkg.UpdateTransaction{}, fmt.Errorf("%w: release update is not repairable", ErrConflict)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE update_transactions SET
		phase = resume_phase, resume_phase = '', updated_at = ?
		WHERE id = ? AND phase = 'update_incomplete' AND resume_phase = ? AND outcome = 'pending'`,
		databaseTime(tx.now), id, update.ResumePhase)
	if err != nil {
		return releasepkg.UpdateTransaction{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return releasepkg.UpdateTransaction{}, ErrConflict
	}
	stateResult, err := tx.rw.ExecContext(ctx, `UPDATE platform_state SET mode = 'maintenance', updated_at = ?
		WHERE singleton = 1 AND mode = 'update_incomplete'`, databaseTime(tx.now))
	if err != nil {
		return releasepkg.UpdateTransaction{}, dbError(err)
	}
	if err := requireChanged(stateResult); err != nil {
		return releasepkg.UpdateTransaction{}, ErrConflict
	}
	return getReleaseUpdate(ctx, tx.rw, id)
}

const expiredReleaseUpdateHosts = `state = 'running' AND last_attempt_at <= ?`

const claimableReleaseUpdateHosts = `FROM update_hosts host
	JOIN update_transactions release_update ON release_update.id = host.update_id
	WHERE release_update.phase = 'complete' AND release_update.outcome = 'committed'
	  AND host.state = 'queued' AND host.attempt_count < 3 AND host.next_attempt_at <= ?`

// HasDueReleaseUpdateHosts checks for expired or claimable Node deliveries.
func (s *Platform) HasDueReleaseUpdateHosts(ctx context.Context, cutoff time.Time) (bool, error) {
	return s.hasDueWork(ctx, `SELECT 1 FROM update_hosts WHERE `+expiredReleaseUpdateHosts+
		` UNION ALL SELECT 1 `+claimableReleaseUpdateHosts, databaseTime(cutoff), databaseTime(time.Now()))
}

// ResetRunningReleaseUpdateHosts requeues interrupted deliveries with attempts
// remaining and fails deliveries that exhausted their attempt budget.
func (tx *PlatformTx) ResetRunningReleaseUpdateHosts(ctx context.Context) error {
	return tx.resetReleaseUpdateHosts(ctx, time.Time{})
}

// RequeueExpiredReleaseUpdateHosts recovers a claim whose worker no longer
// owns its bounded attempt.
func (tx *PlatformTx) RequeueExpiredReleaseUpdateHosts(ctx context.Context, cutoff time.Time) error {
	if cutoff.IsZero() {
		return fmt.Errorf("%w: Node update claim cutoff is invalid", ErrInvalid)
	}
	return tx.resetReleaseUpdateHosts(ctx, cutoff)
}

func (tx *PlatformTx) resetReleaseUpdateHosts(ctx context.Context, cutoff time.Time) error {
	query := `UPDATE update_hosts SET
		state = CASE WHEN attempt_count < 3 THEN 'queued' ELSE 'failed' END,
		next_attempt_at = ?,
		finished_at = CASE WHEN attempt_count < 3 THEN NULL ELSE ?::timestamptz END,
		last_error = CASE WHEN attempt_count < 3 THEN last_error
			ELSE 'Node release delivery interrupted after final attempt' END WHERE `
	args := []any{databaseTime(tx.now), databaseTime(tx.now)}
	if !cutoff.IsZero() {
		query += expiredReleaseUpdateHosts
		args = append(args, databaseTime(cutoff))
	} else {
		query += `state = 'running'`
	}
	_, err := tx.rw.ExecContext(ctx, query, args...)
	return dbError(err)
}

// ClaimReleaseUpdateHost starts one due delivery and consumes one of its three attempts.
func (tx *PlatformTx) ClaimReleaseUpdateHost(ctx context.Context) (releasepkg.UpdateTransaction,
	releasepkg.UpdateHost, error) {
	var updateID string
	var hostID int64
	err := tx.rw.QueryRowContext(ctx, `SELECT host.update_id, host.host_id `+claimableReleaseUpdateHosts+`
		ORDER BY release_update.finished_at, host.host_id
		FOR UPDATE OF host SKIP LOCKED LIMIT 1`, databaseTime(tx.now)).Scan(&updateID, &hostID)
	if errorsIsNoRows(err) {
		return releasepkg.UpdateTransaction{}, releasepkg.UpdateHost{}, ErrNotFound
	}
	if err != nil {
		return releasepkg.UpdateTransaction{}, releasepkg.UpdateHost{}, err
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE update_hosts SET
		state = 'running', attempt_count = attempt_count + 1, last_attempt_at = ?, last_error = ''
		WHERE update_id = ? AND host_id = ? AND state = 'queued' AND attempt_count < 3`,
		databaseTime(tx.now), updateID, hostID)
	if err != nil {
		return releasepkg.UpdateTransaction{}, releasepkg.UpdateHost{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return releasepkg.UpdateTransaction{}, releasepkg.UpdateHost{}, ErrConflict
	}
	update, err := getReleaseUpdateHeader(ctx, tx.rw, updateID)
	if err != nil {
		return releasepkg.UpdateTransaction{}, releasepkg.UpdateHost{}, err
	}
	host, err := getReleaseUpdateHost(ctx, tx.rw, updateID, hostID)
	if err != nil {
		return releasepkg.UpdateTransaction{}, releasepkg.UpdateHost{}, err
	}
	return update, host, nil
}

// CompleteReleaseUpdateHost records a successful delivery or a Host removed while queued.
func (tx *PlatformTx) CompleteReleaseUpdateHost(ctx context.Context, updateID string, hostID int64,
	attempt int, skipped bool) (releasepkg.UpdateHost, error) {
	state := releasepkg.UpdateHostSucceeded
	if skipped {
		state = releasepkg.UpdateHostSkipped
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE update_hosts SET
		state = ?, finished_at = ?, next_attempt_at = ?, last_error = ''
		WHERE update_id = ? AND host_id = ? AND state = 'running' AND attempt_count = ?`,
		state, databaseTime(tx.now), databaseTime(tx.now), updateID, hostID, attempt)
	if err != nil {
		return releasepkg.UpdateHost{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return releasepkg.UpdateHost{}, ErrConflict
	}
	return getReleaseUpdateHost(ctx, tx.rw, updateID, hostID)
}

// FailReleaseUpdateHost requeues a failed delivery for up to three attempts.
func (tx *PlatformTx) FailReleaseUpdateHost(ctx context.Context, updateID string, hostID int64,
	attempt int, cause error, retryAt time.Time) (releasepkg.UpdateHost, bool, error) {
	if cause == nil || retryAt.IsZero() {
		return releasepkg.UpdateHost{}, false, fmt.Errorf("%w: Node update failure is invalid", ErrInvalid)
	}
	message := boundedUpdateError(cause)
	terminal := attempt >= 3
	state := releasepkg.UpdateHostQueued
	var finished any
	if terminal {
		state = releasepkg.UpdateHostFailed
		finished = databaseTime(tx.now)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE update_hosts SET
		state = ?, next_attempt_at = ?, finished_at = ?, last_error = ?
		WHERE update_id = ? AND host_id = ? AND state = 'running' AND attempt_count = ?`,
		state, databaseTime(retryAt), finished, message, updateID, hostID, attempt)
	if err != nil {
		return releasepkg.UpdateHost{}, false, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return releasepkg.UpdateHost{}, false, ErrConflict
	}
	host, err := getReleaseUpdateHost(ctx, tx.rw, updateID, hostID)
	return host, terminal, err
}

// RetryCurrentReleaseUpdateHost starts a new bounded attempt cycle for one
// failed Node delivery belonging to the installed Panel release.
func (tx *PlatformTx) RetryCurrentReleaseUpdateHost(ctx context.Context,
	hostID int64) (releasepkg.UpdateHost, error) {
	if hostID <= 0 {
		return releasepkg.UpdateHost{}, fmt.Errorf("%w: Host is invalid", ErrInvalid)
	}
	var updateID string
	err := tx.rw.QueryRowContext(ctx, `SELECT host.update_id
		FROM update_hosts host
		JOIN update_transactions release_update ON release_update.id = host.update_id
		JOIN platform_state platform ON platform.singleton = 1
		WHERE host.host_id = ? AND host.state = 'failed'
		  AND release_update.phase = 'complete' AND release_update.outcome = 'committed'
		  AND release_update.candidate_version = platform.release_version
		  AND release_update.candidate_digest = platform.release_digest
		FOR UPDATE OF host`, hostID).Scan(&updateID)
	if errorsIsNoRows(err) {
		return releasepkg.UpdateHost{}, ErrNotFound
	}
	if err != nil {
		return releasepkg.UpdateHost{}, err
	}
	now := databaseTime(tx.now)
	result, err := tx.rw.ExecContext(ctx, `UPDATE update_hosts SET
		state = 'queued', attempt_count = 0, next_attempt_at = ?, last_attempt_at = NULL,
		finished_at = NULL, last_error = ''
		WHERE update_id = ? AND host_id = ? AND state = 'failed'`, now, updateID, hostID)
	if err != nil {
		return releasepkg.UpdateHost{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return releasepkg.UpdateHost{}, ErrConflict
	}
	return getReleaseUpdateHost(ctx, tx.rw, updateID, hostID)
}

// GetActiveReleaseUpdate returns the sole non-complete Panel transaction.
func (s *Platform) GetActiveReleaseUpdate(ctx context.Context) (releasepkg.UpdateTransaction, error) {
	var id string
	if err := s.db.QueryRowContext(ctx, `SELECT id FROM update_transactions WHERE phase <> 'complete'`).Scan(&id); err != nil {
		if errorsIsNoRows(err) {
			return releasepkg.UpdateTransaction{}, ErrNotFound
		}
		return releasepkg.UpdateTransaction{}, err
	}
	return getReleaseUpdate(ctx, s.db, id)
}

// GetReleaseUpdate returns one durable Panel transaction and its Node delivery jobs.
func (s *Platform) GetReleaseUpdate(ctx context.Context, id string) (releasepkg.UpdateTransaction, error) {
	return getReleaseUpdate(ctx, s.db, id)
}

func getReleaseUpdate(ctx context.Context, queryer sqlReadWriter, id string) (releasepkg.UpdateTransaction, error) {
	update, err := getReleaseUpdateHeader(ctx, queryer, id)
	if err != nil {
		return releasepkg.UpdateTransaction{}, err
	}
	rows, err := queryer.QueryContext(ctx, `SELECT host_id, old_digest, state, attempt_count,
		next_attempt_at, last_attempt_at, finished_at, last_error FROM update_hosts
		WHERE update_id = ? ORDER BY host_id`, id)
	if err != nil {
		return releasepkg.UpdateTransaction{}, err
	}
	defer rows.Close()
	for rows.Next() {
		host, err := scanReleaseUpdateHost(rows)
		if err != nil {
			return releasepkg.UpdateTransaction{}, err
		}
		update.Hosts = append(update.Hosts, host)
	}
	return update, rows.Err()
}

func getReleaseUpdateHeader(ctx context.Context, queryer sqlReadWriter,
	id string) (releasepkg.UpdateTransaction, error) {
	var update releasepkg.UpdateTransaction
	var started, updated time.Time
	var finished sql.NullTime
	err := queryer.QueryRowContext(ctx, `SELECT id, candidate_version, candidate_digest,
		previous_version, phase, resume_phase, outcome, actor_kind, actor_id, actor_role,
		started_at, updated_at, finished_at
		FROM update_transactions WHERE id = ?`, id).Scan(
		&update.ID, &update.CandidateVersion, &update.CandidateDigest, &update.PreviousVersion,
		&update.Phase, &update.ResumePhase, &update.Outcome,
		&update.Actor.Kind, &update.Actor.ID, &update.Actor.Role, &started, &updated, &finished)
	if errorsIsNoRows(err) {
		return releasepkg.UpdateTransaction{}, ErrNotFound
	}
	if err != nil {
		return releasepkg.UpdateTransaction{}, err
	}
	update.StartedAt, err = readTime(started)
	if err != nil {
		return releasepkg.UpdateTransaction{}, err
	}
	update.UpdatedAt, err = readTime(updated)
	if err != nil {
		return releasepkg.UpdateTransaction{}, err
	}
	update.FinishedAt, err = timePtr(finished)
	if err != nil {
		return releasepkg.UpdateTransaction{}, err
	}
	return update, nil
}

func getReleaseUpdateHost(ctx context.Context, queryer sqlReadWriter, updateID string,
	hostID int64) (releasepkg.UpdateHost, error) {
	return scanReleaseUpdateHost(queryer.QueryRowContext(ctx, `SELECT host_id, old_digest, state, attempt_count,
		next_attempt_at, last_attempt_at, finished_at, last_error FROM update_hosts
		WHERE update_id = ? AND host_id = ?`, updateID, hostID))
}

func scanReleaseUpdateHost(row scanner) (releasepkg.UpdateHost, error) {
	var host releasepkg.UpdateHost
	var next time.Time
	var lastAttempt, finished sql.NullTime
	err := row.Scan(
		&host.HostID, &host.OldDigest, &host.State, &host.AttemptCount,
		&next, &lastAttempt, &finished, &host.LastError)
	if errorsIsNoRows(err) {
		return releasepkg.UpdateHost{}, ErrNotFound
	}
	if err != nil {
		return releasepkg.UpdateHost{}, err
	}
	host.NextAttemptAt, err = readTime(next)
	if err != nil {
		return releasepkg.UpdateHost{}, err
	}
	host.LastAttemptAt, err = timePtr(lastAttempt)
	if err != nil {
		return releasepkg.UpdateHost{}, err
	}
	host.FinishedAt, err = timePtr(finished)
	return host, err
}

func allowedUpdateTransition(current, next releasepkg.UpdatePhase) bool {
	return current == releasepkg.UpdatePreflight && next == releasepkg.UpdateDraining ||
		current == releasepkg.UpdateDraining && next == releasepkg.UpdatePanelStaging ||
		current == releasepkg.UpdatePanelStaging && next == releasepkg.UpdateSchemaMigration ||
		current == releasepkg.UpdateSchemaMigration && next == releasepkg.UpdateCommitting
}

func boundedUpdateError(cause error) string {
	message := strings.TrimSpace(strings.ToValidUTF8(cause.Error(), "�"))
	if message == "" {
		message = "Node update failed"
	}
	runes := []rune(message)
	if len(runes) > 1024 {
		message = string(runes[:1024])
	}
	return message
}
