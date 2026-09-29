package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// Each Host owns a private source. Its generated name is also its storage key.
func (tx *PlatformTx) createHostSource(ctx context.Context, profile domain.ProviderProfile) (domain.ProviderID, error) {
	kind := profile.ProviderKind()
	if kind == "" {
		return "", fmt.Errorf("%w: provider profile is invalid", ErrInvalid)
	}
	id, err := newID("source")
	if err != nil {
		return "", err
	}
	now := databaseTime(tx.now)
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO providers (
		id, kind, profile, name, state, created_at, updated_at
	) VALUES (?, ?, ?, ?, 'disabled', ?, ?)`, id, kind, profile, id, now, now); err != nil {
		return "", dbError(err)
	}
	return domain.ProviderID(id), nil
}

// GetProvider reads one Provider by platform ID.
func (s *Platform) GetProvider(ctx context.Context, id domain.ProviderID) (domain.Provider, error) {
	return getPlatformProvider(ctx, s.db, id)
}

// GetProvider reads one Provider inside a write transaction.
func (tx *PlatformTx) GetProvider(ctx context.Context, id domain.ProviderID) (domain.Provider, error) {
	return getPlatformProvider(ctx, tx.rw, id)
}

func getPlatformProvider(ctx context.Context, queryer sqlQueryer, id domain.ProviderID) (domain.Provider, error) {
	if id == "" {
		return domain.Provider{}, fmt.Errorf("%w: provider id is required", ErrInvalid)
	}
	row := queryer.QueryRowContext(ctx, `SELECT
		id, kind, profile, name, state, capabilities, created_at, updated_at, last_synced_at
		FROM providers WHERE id = ?`, id)
	provider, err := scanPlatformProvider(row)
	if errorsIsNoRows(err) {
		return domain.Provider{}, ErrNotFound
	}
	if err != nil {
		return domain.Provider{}, fmt.Errorf("read provider: %w", err)
	}
	return provider, nil
}

// ActivateProvider enables placement only after at least one enrolled Host has
// supplied a capability snapshot.
func (tx *PlatformTx) ActivateProvider(ctx context.Context, id domain.ProviderID) (domain.Provider, error) {
	result, err := tx.rw.ExecContext(ctx, `UPDATE providers SET state = 'active', updated_at = ?
		WHERE id = ? AND state = 'disabled'
		  AND EXISTS (SELECT 1 FROM hosts WHERE provider_id = providers.id
		    AND lifecycle = 'enrolled' AND maintenance = FALSE AND installation_id <> '')`, databaseTime(tx.now), id)
	if err != nil {
		return domain.Provider{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Provider{}, fmt.Errorf("%w: Provider has no writable enrolled Host", ErrConflict)
	}
	return tx.GetProvider(ctx, id)
}

// BeginProviderDrain blocks new work before resource evacuation and removal.
func (tx *PlatformTx) BeginProviderDrain(ctx context.Context, id domain.ProviderID) (domain.Provider, error) {
	return tx.changeProviderState(ctx, id, domain.ProviderStateDraining, "active", "disabled", "conflict")
}

// MarkProviderConflict freezes writes until topology ownership is resolved.
func (tx *PlatformTx) MarkProviderConflict(ctx context.Context, id domain.ProviderID) (domain.Provider, error) {
	return tx.changeProviderState(ctx, id, domain.ProviderStateConflict, "active", "disabled", "draining", "conflict")
}

// RemoveProvider retires the removed Host's control domain and networks.
func (tx *PlatformTx) RemoveProvider(ctx context.Context, id domain.ProviderID) (domain.Provider, error) {
	if _, err := tx.rw.ExecContext(ctx, `UPDATE networks AS network SET lifecycle = 'retired', updated_at = ?
		WHERE provider_id = ? AND lifecycle <> 'retired'`, databaseTime(tx.now), id); err != nil {
		return domain.Provider{}, dbError(err)
	}
	return tx.changeProviderState(ctx, id, domain.ProviderStateRemoved, "disabled", "draining")
}

func (tx *PlatformTx) changeProviderState(ctx context.Context, id domain.ProviderID, state domain.ProviderState, from ...domain.ProviderState) (domain.Provider, error) {
	if len(from) == 0 {
		return domain.Provider{}, fmt.Errorf("%w: Provider transition source is required", ErrInvalid)
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(from)), ",")
	arguments := []any{state, databaseTime(tx.now), id}
	for _, source := range from {
		arguments = append(arguments, source)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE providers SET state = ?, updated_at = ?
		WHERE id = ? AND state IN (`+placeholders+`)`, arguments...)
	if err != nil {
		return domain.Provider{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Provider{}, fmt.Errorf("%w: Provider state transition is unavailable", ErrConflict)
	}
	return tx.GetProvider(ctx, id)
}

func scanPlatformProvider(scanner scanner) (domain.Provider, error) {
	var provider domain.Provider
	var createdAt time.Time
	var updatedAt time.Time
	var syncedAt sql.NullTime
	if err := scanner.Scan(
		&provider.ID,
		&provider.Kind,
		&provider.Profile,
		&provider.Name,
		&provider.State,
		scanTextArray(&provider.Capabilities),
		&createdAt,
		&updatedAt,
		&syncedAt,
	); err != nil {
		return domain.Provider{}, err
	}
	if err := provider.Capabilities.Validate(); err != nil {
		return domain.Provider{}, fmt.Errorf("validate provider capabilities: %w", err)
	}
	if provider.Profile.ProviderKind() != provider.Kind {
		return domain.Provider{}, fmt.Errorf("stored Provider profile is invalid")
	}
	var err error
	provider.CreatedAt, err = readTime(createdAt)
	if err != nil {
		return domain.Provider{}, err
	}
	provider.UpdatedAt, err = readTime(updatedAt)
	if err != nil {
		return domain.Provider{}, err
	}
	provider.LastSyncedAt, err = timePtr(syncedAt)
	return provider, err
}

func validateDisplayName(value string, field string) error {
	if value == "" || strings.TrimSpace(value) != value || len(value) > 128 {
		return fmt.Errorf("%w: %s is required, must not have surrounding whitespace, and must be at most 128 bytes", ErrInvalid, field)
	}
	return nil
}

func requireChanged(result execResult) error {
	changed, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read affected rows: %w", err)
	}
	if changed == 0 {
		return ErrNotFound
	}
	return nil
}
