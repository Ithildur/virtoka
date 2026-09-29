package store

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// ObservedResources is a complete compute snapshot from the Provider. DiskBytes
// is optional backend capacity; managed storage allocation comes from Volumes.
type ObservedResources struct {
	Name        string        `json:"name"`
	VCPUs       uint32        `json:"vcpus"`
	MemoryBytes domain.Bytes  `json:"memory_bytes"`
	DiskBytes   *domain.Bytes `json:"disk_bytes,omitempty"`
}

// RecordObservedServer updates inventory for an exact Binding and preserves a
// newer power observation of that Binding.
func (tx *PlatformTx) RecordObservedServer(ctx context.Context, observed domain.ObservedServer, resources ObservedResources) error {
	row, err := observationRow(observed, resources)
	if err != nil {
		return err
	}
	var currentGeneration uint64
	if err := tx.rw.QueryRowContext(ctx, `SELECT generation FROM server_bindings
		WHERE server_id = ? AND unbound_at IS NULL`, observed.ServerID).Scan(&currentGeneration); err != nil {
		if errorsIsNoRows(err) {
			return fmt.Errorf("%w: Server has no current Binding", ErrConflict)
		}
		return err
	}
	if currentGeneration != observed.BindingGeneration {
		return fmt.Errorf("%w: observed Binding generation is stale", ErrConflict)
	}
	return tx.upsertObservations(ctx, []any{row})
}

func observationRow(observed domain.ObservedServer, resources ObservedResources) ([]any, error) {
	if observed.ServerID == "" || observed.BindingGeneration == 0 || observed.ObservedAt.IsZero() ||
		(observed.Power != domain.PowerStateRunning && observed.Power != domain.PowerStateStopped &&
			observed.Power != domain.PowerStatePaused && observed.Power != domain.PowerStateUnknown) {
		return nil, fmt.Errorf("%w: observed Server fact is invalid", ErrInvalid)
	}
	if resources.VCPUs == 0 || resources.MemoryBytes == 0 {
		return nil, fmt.Errorf("%w: observed Server resources are incomplete", ErrInvalid)
	}
	raw, err := json.Marshal(resources)
	if err != nil {
		return nil, fmt.Errorf("%w: observed Provider data: %v", ErrInvalid, err)
	}
	if len(raw) > 64*1024 {
		return nil, fmt.Errorf("%w: observed Provider data exceeds 65536 bytes", ErrInvalid)
	}
	at := databaseTime(observed.ObservedAt)
	return []any{observed.ServerID, observed.BindingGeneration, observed.Power, observed.Stale,
		observed.ProviderRevision, string(raw), at, at}, nil
}

// Callers verify the current Binding in this transaction before writing.
func (tx *PlatformTx) upsertObservations(ctx context.Context, batch []any) error {
	changed, err := execRows(ctx, tx.rw, `INSERT INTO observed_servers (
		server_id, binding_generation, power_state, stale,
		provider_revision, observed_json, observed_at, inventory_observed_at
	) VALUES `+rowPlaceholders(batch)+`
	ON CONFLICT(server_id) DO UPDATE SET
		binding_generation = excluded.binding_generation,
		power_state = CASE WHEN observed_servers.binding_generation = excluded.binding_generation
			AND observed_servers.observed_at > excluded.observed_at
			THEN observed_servers.power_state ELSE excluded.power_state END,
		stale = excluded.stale,
		provider_revision = CASE WHEN observed_servers.binding_generation = excluded.binding_generation
			AND excluded.provider_revision = ''
			THEN observed_servers.provider_revision ELSE excluded.provider_revision END,
		observed_json = excluded.observed_json,
		observed_at = CASE WHEN observed_servers.binding_generation = excluded.binding_generation
			THEN GREATEST(observed_servers.observed_at, excluded.observed_at) ELSE excluded.observed_at END,
		inventory_observed_at = excluded.inventory_observed_at
	WHERE observed_servers.binding_generation <> excluded.binding_generation
	   OR observed_servers.inventory_observed_at IS NULL
	   OR observed_servers.inventory_observed_at <= excluded.inventory_observed_at`, batch...)
	if err != nil {
		return dbError(err)
	}
	if changed != int64(len(batch)) {
		return fmt.Errorf("%w: observed Server inventory is older than the stored inventory", ErrConflict)
	}
	return nil
}

func (tx *PlatformTx) recordInventoryObservation(ctx context.Context, binding domain.ServerBinding,
	raw, configRevision string, observedAt time.Time) error {
	if binding.PVE != nil {
		var observed domain.PVEBackendObservation
		if err := json.Unmarshal([]byte(raw), &observed); err != nil ||
			validatePVEObservations([]domain.PVEBackendObservation{observed}, false) != nil ||
			observed.Type != binding.PVE.GuestType || observed.VMID != binding.PVE.VMID ||
			configRevision != "" && observed.ConfigurationDigest != configRevision {
			return fmt.Errorf("stored PVE inventory observation is invalid")
		}
		return tx.RecordObservedServer(ctx, domain.ObservedServer{ServerID: binding.ServerID,
			BindingGeneration: binding.Generation, Power: observed.Power,
			ProviderRevision: configRevision, ObservedAt: observedAt}, ObservedResources{
			Name: observed.Name, VCPUs: observed.CPUs,
			MemoryBytes: observed.MemoryBytes,
			DiskBytes:   new(observed.DiskBytes),
		})
	}
	var observed domain.NativeBackendObservation
	if err := json.Unmarshal([]byte(raw), &observed); err != nil || observed.Marker == nil ||
		observed.Marker.ServerID != binding.ServerID || observed.Marker.Generation != binding.Generation ||
		observed.Marker.IncarnationID != binding.IncarnationID || observed.ConfigurationDigest != configRevision {
		return fmt.Errorf("stored Native inventory observation is invalid")
	}
	return tx.RecordObservedServer(ctx, domain.ObservedServer{ServerID: binding.ServerID,
		BindingGeneration: binding.Generation, Power: observed.Power,
		ProviderRevision: configRevision, ObservedAt: observedAt}, ObservedResources{
		Name: observed.Name, VCPUs: observed.VCPUs,
		MemoryBytes: observed.MemoryBytes,
	})
}
