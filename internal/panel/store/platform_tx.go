package store

import (
	"context"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/credential"
)

// PlatformTx is the only write boundary for redesigned platform facts.
type PlatformTx struct {
	rw                sqlReadWriter
	keyring           *credential.Keyring
	now               time.Time
	appearanceChanged bool
}

// Write commits all supplied business facts or none of them.
func (s *Platform) Write(ctx context.Context, run func(*PlatformTx) error) error {
	if run == nil {
		return fmt.Errorf("platform write callback is required")
	}
	if err := s.acquireWrite(ctx); err != nil {
		return err
	}
	defer s.releaseWrite()
	tx, err := s.db.begin(ctx)
	if err != nil {
		return fmt.Errorf("begin platform transaction: %w", err)
	}
	defer rollback(tx)

	platformTx := &PlatformTx{rw: tx, keyring: s.keyring, now: databaseTime(time.Now())}
	if err := run(platformTx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit platform transaction: %w", err)
	}
	if platformTx.appearanceChanged {
		s.appearance.Store(nil)
	}
	return nil
}

// WriteTelemetry admits one bulk writer to the business queue. Host polls
// must not put a whole polling pass ahead of an interactive operation.
func (s *Platform) WriteTelemetry(ctx context.Context, run func(*PlatformTx) error) error {
	select {
	case s.telemetryGate <- struct{}{}:
		defer func() { <-s.telemetryGate }()
		return s.Write(ctx, run)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// acquireWrite serializes business transactions and key rotation while
// allowing cancelled callers to leave the queue before opening a transaction.
func (s *Platform) acquireWrite(ctx context.Context) error {
	select {
	case s.writeGate <- struct{}{}:
		if err := ctx.Err(); err != nil {
			s.releaseWrite()
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Platform) releaseWrite() { <-s.writeGate }

// hasDueWork checks eligibility before taking the business write gate. The
// writer rechecks the same predicate when it leases or updates rows.
func (s *Platform) hasDueWork(ctx context.Context, query string, args ...any) (bool, error) {
	var due bool
	err := s.db.QueryRowContext(ctx, "SELECT EXISTS ("+query+")", args...).Scan(&due)
	return due, err
}
