package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

const claimableReverseDNSRevocations = `FROM reverse_dns_revocations revocation
	JOIN reverse_dns_requests request ON request.id = revocation.source_request_id
	WHERE (revocation.state IN ('pending', 'failed') AND revocation.next_attempt_at <= ?)
	   OR (revocation.state = 'applying' AND revocation.attempted_at <= ?)`

// ClaimReverseDNSRevocation leases one due PTR deletion. Execution must verify
// the current attempt under the shared assignment lock before deleting a PTR.
func (s *Platform) ClaimReverseDNSRevocation(ctx context.Context,
	lease time.Duration) (domain.ReverseDNSRevocation, bool, error) {
	if lease < 5*time.Second || lease > 5*time.Minute {
		return domain.ReverseDNSRevocation{}, false,
			fmt.Errorf("%w: reverse DNS revocation lease is invalid", ErrInvalid)
	}
	now := databaseTime(time.Now())
	due, err := s.hasDueWork(ctx, "SELECT 1 "+claimableReverseDNSRevocations, now, now.Add(-lease))
	if err != nil || !due {
		return domain.ReverseDNSRevocation{}, false, err
	}
	var claimed domain.ReverseDNSRevocation
	found := false
	err = s.Write(ctx, func(tx *PlatformTx) error {
		current, err := tx.claimableReverseDNSRevocation(ctx, tx.now.Add(-lease))
		if errorsIsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE reverse_dns_revocations SET
			state = 'applying', attempt_count = attempt_count + 1,
			attempted_at = ?, updated_at = ?, error_code = ''
			WHERE assignment_id = ? AND state = ? AND attempt_count = ?`,
			databaseTime(tx.now), databaseTime(tx.now), current.AssignmentID,
			current.State, current.AttemptCount)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: reverse DNS revocation lease changed", ErrConflict)
		}
		claimed, err = tx.getReverseDNSRevocation(ctx, current.AssignmentID)
		found = err == nil
		return err
	})
	return claimed, found, err
}

func (tx *PlatformTx) claimableReverseDNSRevocation(ctx context.Context,
	staleBefore time.Time) (domain.ReverseDNSRevocation, error) {
	return scanReverseDNSRevocation(tx.rw.QueryRowContext(ctx, `SELECT
		revocation.assignment_id, revocation.source_request_id, request.server_id,
		revocation.provider_id, revocation.address, revocation.state,
		revocation.attempt_count, revocation.next_attempt_at, revocation.attempted_at,
		revocation.applied_at, revocation.error_code, revocation.created_at, revocation.updated_at `+
		claimableReverseDNSRevocations+`
		ORDER BY revocation.next_attempt_at, revocation.assignment_id
		LIMIT 1 FOR UPDATE OF revocation SKIP LOCKED`, databaseTime(tx.now), databaseTime(staleBefore)))
}

// CompleteReverseDNSRevocation commits only the currently leased attempt.
// Failed deletions remain durable and keep the released address quarantined.
func (s *Platform) CompleteReverseDNSRevocation(ctx context.Context, assignmentID string,
	attempt uint64, applied bool, errorCode string, retryAfter time.Duration) (domain.ReverseDNSRevocation, error) {
	if assignmentID == "" || attempt == 0 {
		return domain.ReverseDNSRevocation{}, fmt.Errorf("%w: reverse DNS revocation identity is invalid", ErrInvalid)
	}
	if applied {
		errorCode = ""
	} else if errorCode == "" || len(errorCode) > 80 || retryAfter < 10*time.Second || retryAfter > 24*time.Hour {
		return domain.ReverseDNSRevocation{}, fmt.Errorf("%w: reverse DNS revocation failure is invalid", ErrInvalid)
	}
	var completed domain.ReverseDNSRevocation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		before, err := tx.getReverseDNSRevocation(ctx, assignmentID)
		if err != nil {
			return err
		}
		if before.State != domain.ReverseDNSApplying || before.AttemptCount != attempt {
			return fmt.Errorf("%w: reverse DNS revocation lease changed", ErrConflict)
		}
		state := domain.ReverseDNSFailed
		nextAttempt := databaseTime(tx.now.Add(retryAfter))
		var appliedAt any
		if applied {
			state = domain.ReverseDNSApplied
			nextAttempt = databaseTime(tx.now)
			appliedAt = databaseTime(tx.now)
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE reverse_dns_revocations SET
			state = ?, next_attempt_at = ?, applied_at = ?, error_code = ?, updated_at = ?
			WHERE assignment_id = ? AND state = 'applying' AND attempt_count = ?`, state,
			nextAttempt, appliedAt, errorCode, databaseTime(tx.now), assignmentID, attempt)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: reverse DNS revocation lease changed", ErrConflict)
		}
		completed, err = tx.getReverseDNSRevocation(ctx, assignmentID)
		if err != nil {
			return err
		}
		beforeJSON, err := json.Marshal(before)
		if err != nil {
			return err
		}
		afterJSON, err := json.Marshal(completed)
		if err != nil {
			return err
		}
		resultKind := domain.AuditFailed
		if applied {
			resultKind = domain.AuditSucceeded
		}
		_, err = tx.AppendAudit(ctx, AuditCreate{
			RequestID: fmt.Sprintf("reverse-dns-revoke/%s/%d", assignmentID, attempt),
			Actor: domain.PrincipalRef{Kind: domain.PrincipalKindSystem,
				ID: "reverse-dns", Role: domain.RoleAdministrator},
			Action: "reverse_dns.revoke",
			Resource: domain.ResourceRef{Kind: domain.ResourceKindReverseDNSRecord,
				ID: before.SourceRequestID},
			ServerID: before.ServerID, Before: beforeJSON, After: afterJSON, Result: resultKind,
		})
		return err
	})
	return completed, err
}

// GetReverseDNSRevocation reads the attempt that currently owns PTR cleanup.
func (s *Platform) GetReverseDNSRevocation(ctx context.Context, assignmentID string) (domain.ReverseDNSRevocation, error) {
	return getReverseDNSRevocation(ctx, s.db, assignmentID)
}

func (tx *PlatformTx) getReverseDNSRevocation(ctx context.Context,
	assignmentID string) (domain.ReverseDNSRevocation, error) {
	return getReverseDNSRevocation(ctx, tx.rw, assignmentID)
}

func getReverseDNSRevocation(ctx context.Context, queryer sqlReadWriter,
	assignmentID string) (domain.ReverseDNSRevocation, error) {
	item, err := scanReverseDNSRevocation(queryer.QueryRowContext(ctx, `SELECT
		revocation.assignment_id, revocation.source_request_id, request.server_id,
		revocation.provider_id, revocation.address, revocation.state,
		revocation.attempt_count, revocation.next_attempt_at, revocation.attempted_at,
		revocation.applied_at, revocation.error_code, revocation.created_at, revocation.updated_at
		FROM reverse_dns_revocations revocation
		JOIN reverse_dns_requests request ON request.id = revocation.source_request_id
		WHERE revocation.assignment_id = ?`, assignmentID))
	if errorsIsNoRows(err) {
		return domain.ReverseDNSRevocation{}, ErrNotFound
	}
	return item, err
}

func scanReverseDNSRevocation(row scanner) (domain.ReverseDNSRevocation, error) {
	var item domain.ReverseDNSRevocation
	var address []byte
	var nextAttempt, createdAt, updatedAt time.Time
	var attemptedAt, appliedAt sql.NullTime
	if err := row.Scan(&item.AssignmentID, &item.SourceRequestID, &item.ServerID,
		&item.ProviderID, &address, &item.State, &item.AttemptCount, &nextAttempt,
		&attemptedAt, &appliedAt, &item.ErrorCode, &createdAt, &updatedAt); err != nil {
		return domain.ReverseDNSRevocation{}, err
	}
	parsed, valid := parseDBAddress(address)
	if !valid {
		return domain.ReverseDNSRevocation{}, fmt.Errorf("stored reverse DNS revocation address is invalid")
	}
	item.Address = parsed.Unmap()
	var err error
	item.NextAttemptAt, err = readTime(nextAttempt)
	if err == nil {
		item.AttemptedAt, err = timePtr(attemptedAt)
	}
	if err == nil {
		item.AppliedAt, err = timePtr(appliedAt)
	}
	if err == nil {
		item.CreatedAt, err = readTime(createdAt)
	}
	if err == nil {
		item.UpdatedAt, err = readTime(updatedAt)
	}
	return item, err
}
