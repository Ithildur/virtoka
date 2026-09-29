package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// commitInitialNativeConfig creates the immutable revision and its mutable head
// in the same transaction that activates a newly provisioned Server.
func (tx *PlatformTx) commitInitialNativeConfig(ctx context.Context, operation domain.Operation,
	serverID domain.ServerID, generation uint64, source string,
	sourceExpression domain.NativeSourceExpressionObservation, config domain.NativeConfig,
	providerDigest string) (domain.NativeConfigRevision, error) {
	if operation.ID == "" || serverID == "" || generation == 0 || operation.Actor.ID == "" ||
		(source != "provision" && source != "adopt" && source != "migration") ||
		!sourceExpression.ValidForRevision(source) ||
		config.Validate() != nil || !validDigest(providerDigest) {
		return domain.NativeConfigRevision{}, fmt.Errorf("%w: initial NativeConfigRevision is invalid", ErrInvalid)
	}
	digest, err := config.Digest()
	if err != nil {
		return domain.NativeConfigRevision{}, err
	}
	if state, err := tx.nativeConfigState(ctx, serverID); err == nil {
		current := state.Committed
		if current.Number != 1 || current.BindingGeneration != generation || current.Source != source ||
			current.SourceExpression != sourceExpression || current.Digest != digest ||
			state.CommittedProviderRev != providerDigest {
			return domain.NativeConfigRevision{}, fmt.Errorf("%w: initial Native configuration differs", ErrConflict)
		}
		return current, nil
	} else if !errors.Is(err, ErrNotFound) {
		return domain.NativeConfigRevision{}, err
	}
	id, err := newID("native_config")
	if err != nil {
		return domain.NativeConfigRevision{}, err
	}
	raw, err := json.Marshal(config)
	if err != nil {
		return domain.NativeConfigRevision{}, err
	}
	if len(raw) > 1<<20 {
		return domain.NativeConfigRevision{}, fmt.Errorf("%w: Native configuration exceeds storage limit", ErrInvalid)
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO native_config_revisions (
		id, server_id, revision, binding_generation, source, source_expression_state,
		source_expression_evidence_digest, config_json, digest, host_default_revision_id,
		created_at, created_by
	) VALUES (?, ?, 1, ?, ?, ?, ?, ?, ?, NULL, ?, ?)`, id, serverID, generation, source,
		sourceExpression.State, sourceExpression.EvidenceDigest, string(raw), digest,
		databaseTime(tx.now), operation.Actor.ID); err != nil {
		return domain.NativeConfigRevision{}, dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO native_config_heads (
		server_id, committed_revision_id, committed_provider_digest, tracking_policy, updated_at
	) VALUES (?, ?, ?, 'pinned', ?)`, serverID, id, providerDigest, databaseTime(tx.now)); err != nil {
		return domain.NativeConfigRevision{}, dbError(err)
	}
	return domain.NativeConfigRevision{ID: domain.NativeConfigRevisionID(id), ServerID: serverID,
		Number: 1, BindingGeneration: generation, Source: source, SourceExpression: sourceExpression, Config: config,
		Digest: digest, CreatedAt: tx.now, CreatedBy: operation.Actor.ID}, nil
}

func (tx *PlatformTx) nativeConfigState(ctx context.Context, serverID domain.ServerID) (domain.NativeConfigState, error) {
	return readNativeConfigState(ctx, tx.rw, serverID)
}

// NativeConfigState returns the transaction-consistent administrative state.
func (tx *PlatformTx) NativeConfigState(ctx context.Context, serverID domain.ServerID) (domain.NativeConfigState, error) {
	return tx.nativeConfigState(ctx, serverID)
}

func (tx *PlatformTx) appendNativeConfig(ctx context.Context, operation domain.Operation,
	serverID domain.ServerID, generation uint64, source string, hostDefault domain.HostDefaultRevisionID, config domain.NativeConfig,
	providerDigest string) (domain.NativeConfigRevision, error) {
	if operation.ID == "" || operation.Actor.ID == "" || serverID == "" || generation == 0 ||
		config.Validate() != nil || !validDigest(providerDigest) {
		return domain.NativeConfigRevision{}, fmt.Errorf("%w: NativeConfigRevision is invalid", ErrInvalid)
	}
	switch source {
	case "adopt", "configure", "host_default", "normalization", "runtime_resource",
		"reinstall", "restore", "migration":
	default:
		return domain.NativeConfigRevision{}, fmt.Errorf("%w: Native configuration source is invalid", ErrInvalid)
	}
	if (source == "host_default") != (hostDefault != "") {
		return domain.NativeConfigRevision{}, fmt.Errorf("%w: Native configuration source reference is invalid", ErrInvalid)
	}
	sourceExpression := domain.NativeSourceExpressionObservation{
		State: domain.NativeSourceExpressionPlatformExplicit,
	}
	state, err := tx.nativeConfigState(ctx, serverID)
	if err != nil {
		return domain.NativeConfigRevision{}, err
	}
	current := state.Committed
	if current.Number == ^uint64(0) {
		return domain.NativeConfigRevision{}, fmt.Errorf("Native configuration revision overflow")
	}
	digest, err := config.Digest()
	if err != nil {
		return domain.NativeConfigRevision{}, err
	}
	id, err := newID("native_config")
	if err != nil {
		return domain.NativeConfigRevision{}, err
	}
	raw, err := json.Marshal(config)
	if err != nil || len(raw) > 1<<20 {
		return domain.NativeConfigRevision{}, fmt.Errorf("%w: Native configuration exceeds storage limit", ErrInvalid)
	}
	number := current.Number + 1
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO native_config_revisions (
		id, server_id, revision, binding_generation, source, source_expression_state,
		source_expression_evidence_digest, config_json, digest, host_default_revision_id,
		created_at, created_by
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, serverID, number, generation, source,
		sourceExpression.State, sourceExpression.EvidenceDigest, string(raw), digest,
		nullHostDefaultRevisionID(hostDefault), databaseTime(tx.now), operation.Actor.ID); err != nil {
		return domain.NativeConfigRevision{}, dbError(err)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE native_config_heads SET
		committed_revision_id = ?, committed_provider_digest = ?, pending_revision_id = NULL,
		pending_base_revision_id = NULL, pending_base_provider_digest = NULL, updated_at = ?
		WHERE server_id = ? AND committed_revision_id = ?`, id, providerDigest,
		databaseTime(tx.now), serverID, current.ID)
	if err != nil {
		return domain.NativeConfigRevision{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.NativeConfigRevision{}, fmt.Errorf("%w: Native configuration head changed", ErrConflict)
	}
	return domain.NativeConfigRevision{ID: domain.NativeConfigRevisionID(id), ServerID: serverID,
		Number: number, BindingGeneration: generation, Source: source, SourceExpression: sourceExpression, Config: config,
		Digest: digest, HostDefault: hostDefault, CreatedAt: tx.now, CreatedBy: operation.Actor.ID}, nil
}

// NativeConfigState returns the committed desired state, current Provider
// observation, tracking policy, and optional pending selection.
func (s *Platform) NativeConfigState(ctx context.Context, serverID domain.ServerID) (domain.NativeConfigState, error) {
	return readNativeConfigState(ctx, s.db, serverID)
}

func readNativeConfigState(ctx context.Context, queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, serverID domain.ServerID) (domain.NativeConfigState, error) {
	if serverID == "" {
		return domain.NativeConfigState{}, fmt.Errorf("%w: Server ID is required", ErrInvalid)
	}
	var state domain.NativeConfigState
	var committedID domain.NativeConfigRevisionID
	var pendingID sql.NullString
	var pendingBaseID sql.NullString
	var pendingBaseProvider sql.NullString
	var updated time.Time
	err := queryer.QueryRowContext(ctx, `SELECT committed_revision_id, committed_provider_digest,
		pending_revision_id, pending_base_revision_id, pending_base_provider_digest,
		tracking_policy, updated_at FROM native_config_heads WHERE server_id = ?`, serverID).
		Scan(&committedID, &state.CommittedProviderRev, &pendingID, &pendingBaseID,
			&pendingBaseProvider, &state.Tracking, &updated)
	if err != nil {
		if errorsIsNoRows(err) {
			return domain.NativeConfigState{}, ErrNotFound
		}
		return domain.NativeConfigState{}, fmt.Errorf("read Native configuration head: %w", err)
	}
	state.UpdatedAt, err = readTime(updated)
	if err != nil || !validDigest(state.CommittedProviderRev) ||
		state.Tracking != domain.NativeConfigPinned && state.Tracking != domain.NativeConfigFollowHostSafe {
		return domain.NativeConfigState{}, fmt.Errorf("stored Native configuration head is invalid")
	}
	state.Committed, err = readNativeConfigRevision(ctx, queryer, serverID, committedID)
	if err != nil {
		return domain.NativeConfigState{}, err
	}
	state.ConfigurationAuthority = domain.NativeConfigurationProvider
	if state.Committed.Config.CanReplaceDefinition() {
		state.ConfigurationAuthority = domain.NativeConfigurationPanel
	}
	if pendingID.Valid != pendingBaseID.Valid || pendingID.Valid != pendingBaseProvider.Valid {
		return domain.NativeConfigState{}, fmt.Errorf("stored Native pending configuration is incomplete")
	}
	if pendingID.Valid {
		pending, readErr := readNativeConfigRevision(ctx, queryer, serverID,
			domain.NativeConfigRevisionID(pendingID.String))
		if readErr != nil {
			return domain.NativeConfigState{}, readErr
		}
		if !validDigest(pendingBaseProvider.String) {
			return domain.NativeConfigState{}, fmt.Errorf("stored Native pending configuration is invalid")
		}
		state.Pending = &pending
		state.PendingBaseRevision = domain.NativeConfigRevisionID(pendingBaseID.String)
		state.PendingBaseProvider = pendingBaseProvider.String
	}
	state.Drift = domain.NativeConfigDriftUnobserved
	var observedDigest string
	var observedAt time.Time
	var observedGeneration uint64
	var observedStale bool
	err = queryer.QueryRowContext(ctx, `SELECT binding_generation, stale, provider_revision, observed_at
		FROM observed_servers WHERE server_id = ?`, serverID).
		Scan(&observedGeneration, &observedStale, &observedDigest, &observedAt)
	if err != nil && !errorsIsNoRows(err) {
		return domain.NativeConfigState{}, fmt.Errorf("read Native configuration observation: %w", err)
	}
	if err == nil {
		stamp, parseErr := readTime(observedAt)
		if parseErr != nil || observedDigest != "" && !validDigest(observedDigest) {
			return domain.NativeConfigState{}, fmt.Errorf("stored Native configuration observation is invalid")
		}
		state.ObservedAt = &stamp
		state.ObservedProviderRev = observedDigest
		switch {
		case observedStale || observedGeneration != state.Committed.BindingGeneration:
			state.Drift = domain.NativeConfigDriftStale
		case observedDigest == state.CommittedProviderRev:
			state.Drift = domain.NativeConfigDriftInSync
		default:
			state.Drift = domain.NativeConfigDriftDetected
		}
	}
	return state, nil
}

func readNativeConfigRevision(ctx context.Context, queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, serverID domain.ServerID, revisionID domain.NativeConfigRevisionID) (domain.NativeConfigRevision, error) {
	var revision domain.NativeConfigRevision
	var raw string
	var created time.Time
	var hostDefault sql.NullString
	err := queryer.QueryRowContext(ctx, `SELECT id, server_id, revision, binding_generation,
		source, source_expression_state, source_expression_evidence_digest, config_json,
		digest, host_default_revision_id, created_at, created_by
		FROM native_config_revisions WHERE server_id = ? AND id = ?`, serverID, revisionID).
		Scan(&revision.ID, &revision.ServerID, &revision.Number, &revision.BindingGeneration,
			&revision.Source, &revision.SourceExpression.State, &revision.SourceExpression.EvidenceDigest,
			&raw, &revision.Digest, &hostDefault, &created, &revision.CreatedBy)
	if err != nil {
		if errorsIsNoRows(err) {
			return domain.NativeConfigRevision{}, ErrNotFound
		}
		return domain.NativeConfigRevision{}, fmt.Errorf("read NativeConfigRevision: %w", err)
	}
	revision.CreatedAt, err = readTime(created)
	if err != nil || json.Unmarshal([]byte(raw), &revision.Config) != nil || revision.Config.Validate() != nil ||
		revision.Number == 0 || revision.BindingGeneration == 0 || !validDigest(revision.Digest) ||
		!revision.SourceExpression.ValidForRevision(revision.Source) ||
		(revision.Source == "host_default") != hostDefault.Valid {
		return domain.NativeConfigRevision{}, fmt.Errorf("stored NativeConfigRevision is invalid")
	}
	if hostDefault.Valid {
		revision.HostDefault = domain.HostDefaultRevisionID(hostDefault.String)
	}
	digest, err := revision.Config.Digest()
	if err != nil || digest != revision.Digest {
		return domain.NativeConfigRevision{}, fmt.Errorf("stored NativeConfigRevision digest differs")
	}
	return revision, nil
}

func nullHostDefaultRevisionID(id domain.HostDefaultRevisionID) any {
	if id == "" {
		return nil
	}
	return id
}

func validDigest(value string) bool {
	if len(value) != 71 || value[:7] != "sha256:" {
		return false
	}
	for _, character := range value[7:] {
		if character < '0' || character > '9' && character < 'a' || character > 'f' {
			return false
		}
	}
	return true
}
