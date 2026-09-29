package store

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
)

// HostSettingsChange contains independently versioned changes saved together.
type HostSettingsChange struct {
	Capacity       *HostCapacityChange       `json:"capacity,omitempty"`
	Virtualization *HostVirtualizationChange `json:"virtualization,omitempty"`
	KSM            *HostKSMChange            `json:"ksm,omitempty"`
	Timezone       *HostTimezoneChange       `json:"timezone,omitempty"`
}

type HostCapacityChange struct {
	ExpectedRevision uint64                    `json:"expected_revision"`
	Limits           domain.HostCapacityLimits `json:"limits"`
}
type HostVirtualizationChange struct {
	ExpectedRevision uint64                             `json:"expected_revision"`
	Overrides        domain.HostVirtualizationOverrides `json:"overrides"`
}
type HostKSMChange struct {
	ExpectedRevision uint64 `json:"expected_revision"`
	Override         *bool  `json:"override,omitzero"`
}
type HostTimezoneChange struct {
	Expected string `json:"expected"`
	Value    string `json:"value"`
}

// UpdateHostSettings validates and commits the submitted Host settings atomically.
func (s *Platform) UpdateHostSettings(ctx context.Context, id domain.HostID, change HostSettingsChange, actor domain.PrincipalRef, requestID string) (domain.Host, error) {
	var host domain.Host
	err := s.Write(ctx, func(tx *PlatformTx) error {
		if id <= 0 || requestID == "" || actor.ID == "" || (actor.Role != domain.RoleAdministrator && actor.Role != domain.RoleOperator) || (change.Capacity == nil && change.Virtualization == nil && change.KSM == nil && change.Timezone == nil) {
			return fmt.Errorf("%w: Host settings request is invalid", ErrInvalid)
		}
		var locked int64
		if err := tx.rw.QueryRowContext(ctx, `SELECT id FROM hosts WHERE id = ? FOR UPDATE`, id).Scan(&locked); err != nil {
			return dbError(err)
		}
		before, err := tx.GetHost(ctx, id)
		if err != nil {
			return err
		}
		if before.Lifecycle != domain.HostLifecycleEnrolled {
			return fmt.Errorf("%w: Host is not enrolled", ErrConflict)
		}
		if c := change.Capacity; c != nil {
			if c.ExpectedRevision != before.CapacityPolicyRevision {
				return fmt.Errorf("%w: Host capacity policy changed", ErrConflict)
			}
			if err := c.Limits.Validate(); err != nil {
				return fmt.Errorf("%w: Host capacity limits are invalid", ErrInvalid)
			}
			if _, err := tx.rw.ExecContext(ctx, `UPDATE hosts SET vcpu_limit = ?, memory_limit_bytes = ?, storage_limit_bytes = ?, capacity_policy_revision = capacity_policy_revision + 1 WHERE id = ?`, c.Limits.VCPUs, dbBytes(c.Limits.MemoryBytes), dbBytes(c.Limits.StorageBytes), id); err != nil {
				return dbError(err)
			}
		}
		if c := change.Virtualization; c != nil {
			if c.ExpectedRevision != before.VirtualizationDefaultsRevision {
				return fmt.Errorf("%w: Host virtualization defaults changed", ErrConflict)
			}
			if err := c.Overrides.Validate(); err != nil {
				return fmt.Errorf("%w: Host virtualization overrides are invalid", ErrInvalid)
			}
			global, revision, err := tx.GlobalVirtualizationDefaults(ctx)
			if err != nil {
				return err
			}
			defaults := c.Overrides.Resolve(global)
			if err := defaults.Validate(); err != nil {
				return fmt.Errorf("%w: resolved Host virtualization defaults are invalid", ErrInvalid)
			}
			if err := validateHostVirtualizationDefaults(ctx, tx.rw, before, defaults); err != nil {
				return err
			}
			raw, err := json.Marshal(defaults)
			if err != nil {
				return err
			}
			overrides, err := json.Marshal(c.Overrides)
			if err != nil {
				return err
			}
			if _, err := tx.rw.ExecContext(ctx, `UPDATE hosts SET virtualization_defaults_json = ?, virtualization_overrides_json = ?, virtualization_defaults_source_revision = ?, virtualization_defaults_revision = virtualization_defaults_revision + 1 WHERE id = ?`, string(raw), string(overrides), revision, id); err != nil {
				return dbError(err)
			}
		}
		if c := change.KSM; c != nil {
			if c.ExpectedRevision != before.KSM.Revision {
				return fmt.Errorf("%w: Host KSM policy changed", ErrConflict)
			}
			global, revision, err := tx.GlobalKSMEnabled(ctx)
			if err != nil {
				return err
			}
			effective := global
			if c.Override != nil {
				effective = *c.Override
			}
			if _, err := tx.rw.ExecContext(ctx, `UPDATE hosts SET ksm_enabled = ?, ksm_override = ?, ksm_source_revision = ?, ksm_revision = ksm_revision + 1 WHERE id = ?`, effective, c.Override, revision, id); err != nil {
				return dbError(err)
			}
		}
		if c := change.Timezone; c != nil {
			if c.Expected != before.GuestTimezone {
				return fmt.Errorf("%w: Host guest timezone changed", ErrConflict)
			}
			if !domain.ValidGuestTimezone(c.Value) {
				return fmt.Errorf("%w: Host guest timezone is invalid", ErrInvalid)
			}
			if _, err := tx.rw.ExecContext(ctx, `UPDATE hosts SET guest_timezone = ? WHERE id = ?`, c.Value, id); err != nil {
				return dbError(err)
			}
		}
		if _, err := tx.rw.ExecContext(ctx, `UPDATE hosts SET updated_at = ? WHERE id = ?`, databaseTime(tx.now), id); err != nil {
			return dbError(err)
		}
		host, err = tx.GetHost(ctx, id)
		if err != nil {
			return err
		}
		oldJSON, err := json.Marshal(before)
		if err != nil {
			return err
		}
		newJSON, err := json.Marshal(host)
		if err != nil {
			return err
		}
		_, err = tx.AppendAudit(ctx, AuditCreate{RequestID: requestID, Actor: actor, Action: "host.settings.changed", Resource: domain.ResourceRef{Kind: domain.ResourceKindHost, ID: fmt.Sprint(id)}, ProviderID: host.ProviderID, HostID: id, Before: oldJSON, After: newJSON, Result: domain.AuditSucceeded})
		return err
	})
	return host, err
}
