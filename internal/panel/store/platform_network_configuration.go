package store

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// HostNetworkConfiguration separates observed files from a pending host draft.
type HostNetworkConfiguration struct {
	Configuration domain.NetworkConfiguration        `json:"configuration"`
	Pending       *domain.NetworkConfigurationChange `json:"pending,omitzero"`
	Revision      uint64                             `json:"revision"`
	OperationID   domain.OperationID                 `json:"operation_id,omitempty"`
	Applying      bool                               `json:"applying"`
}

// NetworkConfigurationEdit replaces one interface in the current draft.
type NetworkConfigurationEdit struct {
	ExpectedRevision uint64                 `json:"expected_revision"`
	BaseRevision     string                 `json:"base_revision"`
	Change           domain.InterfaceChange `json:"change"`
}

// RecordNetworkConfiguration records an observation without changing the draft.
func (tx *PlatformTx) RecordNetworkConfiguration(ctx context.Context, hostID domain.HostID, configuration domain.NetworkConfiguration, at time.Time) error {
	if err := configuration.Validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(configuration)
	if err != nil {
		return err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO host_network_configurations(host_id, observed_json, observed_at)
		VALUES (?, ?, ?) ON CONFLICT(host_id) DO UPDATE SET observed_json = excluded.observed_json,
		observed_at = excluded.observed_at WHERE host_network_configurations.observed_at <= excluded.observed_at`, hostID, string(raw), databaseTime(at))
	return dbError(err)
}

// GetHostNetworkConfiguration returns the last observation and its draft.
func (s *Platform) GetHostNetworkConfiguration(ctx context.Context, hostID domain.HostID) (HostNetworkConfiguration, error) {
	return readNetworkConfiguration(s.db.QueryRowContext(ctx, networkConfigurationSelect, hostID))
}

const networkConfigurationSelect = `SELECT c.observed_json, c.draft_json, c.revision, c.operation_id,
 COALESCE(o.state NOT IN ('succeeded', 'failed', 'cancelled'), FALSE)
 FROM host_network_configurations c LEFT JOIN operations o ON o.id = c.operation_id WHERE c.host_id = ?`

func readNetworkConfiguration(row scanner) (HostNetworkConfiguration, error) {
	var result HostNetworkConfiguration
	var observed, pending []byte
	var operation sql.NullString
	err := row.Scan(&observed, &pending, &result.Revision, &operation, &result.Applying)
	if errors.Is(err, sql.ErrNoRows) {
		return result, ErrNotFound
	}
	if err != nil {
		return result, err
	}
	result.OperationID = domain.OperationID(operation.String)
	if err = json.Unmarshal(observed, &result.Configuration); err != nil {
		return result, err
	}
	if len(pending) != 0 {
		err = json.Unmarshal(pending, &result.Pending)
	}
	return result, err
}

func (tx *PlatformTx) lockedNetworkConfiguration(ctx context.Context, hostID domain.HostID, expected uint64) (HostNetworkConfiguration, error) {
	host, err := tx.GetHost(ctx, hostID)
	if err != nil {
		return HostNetworkConfiguration{}, err
	}
	if host.Lifecycle != domain.HostLifecycleEnrolled || host.Maintenance || !host.Capabilities.Has(domain.CapabilityNetworkWrite) {
		return HostNetworkConfiguration{}, fmt.Errorf("%w: Host network is not writable", ErrConflict)
	}
	result, err := readNetworkConfiguration(tx.rw.QueryRowContext(ctx, networkConfigurationSelect+` FOR UPDATE OF c`, hostID))
	if err != nil {
		return result, err
	}
	if result.Revision != expected || result.Applying {
		return result, fmt.Errorf("%w: network draft changed or is applying", ErrConflict)
	}
	return result, nil
}

// SaveNetworkConfiguration changes only Panel state. No operation is dispatched.
func (tx *PlatformTx) SaveNetworkConfiguration(ctx context.Context, hostID domain.HostID, edit NetworkConfigurationEdit) (HostNetworkConfiguration, error) {
	current, err := tx.lockedNetworkConfiguration(ctx, hostID, edit.ExpectedRevision)
	if err != nil {
		return current, err
	}
	change := domain.NetworkConfigurationChange{BaseRevision: edit.BaseRevision, Changes: []domain.InterfaceChange{edit.Change}}
	if err := change.Validate(); err != nil {
		return current, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if current.Configuration.Revision != edit.BaseRevision || current.Pending != nil && current.Pending.BaseRevision != edit.BaseRevision {
		return current, fmt.Errorf("%w: Host network configuration changed; discard the draft before editing", ErrConflict)
	}
	// Physical interfaces cannot be created or removed by editing ifupdown files.
	index := slices.IndexFunc(current.Configuration.Interfaces, func(spec domain.InterfaceConfiguration) bool { return spec.Name == edit.Change.Name })
	created := current.Pending != nil && slices.ContainsFunc(current.Pending.Changes, func(item domain.InterfaceChange) bool { return item.Name == edit.Change.Name && item.Spec != nil })
	if index < 0 && (edit.Change.Spec == nil && !created || edit.Change.Spec != nil && edit.Change.Spec.Kind == "eth") || index >= 0 &&
		(edit.Change.Spec == nil && current.Configuration.Interfaces[index].Kind == "eth" || edit.Change.Spec != nil && edit.Change.Spec.Kind != current.Configuration.Interfaces[index].Kind) {
		return current, fmt.Errorf("%w: interface identity is invalid", ErrInvalid)
	}
	if spec := edit.Change.Spec; spec != nil && spec.Kind == "bridge" && (index < 0 && spec.MTU != 0 || index >= 0 && spec.MTU != current.Configuration.Interfaces[index].MTU) {
		return current, fmt.Errorf("%w: bridge MTU is inherited from its member interfaces", ErrInvalid)
	}
	if err := tx.requireSafeHostInterfaceChange(ctx, hostID, current.Configuration.Interfaces, edit.Change); err != nil {
		return current, err
	}
	if current.Pending != nil {
		change.Changes = slices.Clone(current.Pending.Changes)
	} else {
		change.Changes = nil
	}
	change.Changes = slices.DeleteFunc(change.Changes, func(item domain.InterfaceChange) bool { return item.Name == edit.Change.Name })
	if index < 0 && edit.Change.Spec != nil || index >= 0 && (edit.Change.Spec == nil || !domain.InterfaceConfigurationEqual(current.Configuration.Interfaces[index], *edit.Change.Spec)) {
		change.Changes = append(change.Changes, edit.Change)
	}
	if len(change.Changes) > 128 {
		return current, fmt.Errorf("%w: too many pending interface changes", ErrInvalid)
	}
	var raw any
	if len(change.Changes) != 0 {
		if err := change.Validate(); err != nil {
			return current, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		encoded, err := json.Marshal(change)
		if err != nil {
			return current, err
		}
		raw = string(encoded)
	}
	_, err = tx.rw.ExecContext(ctx, `UPDATE host_network_configurations SET draft_json = ?, revision = revision + 1, operation_id = NULL WHERE host_id = ?`, raw, hostID)
	if err != nil {
		return current, dbError(err)
	}
	return readNetworkConfiguration(tx.rw.QueryRowContext(ctx, networkConfigurationSelect, hostID))
}

// DiscardNetworkConfiguration drops only the pending Panel draft.
func (tx *PlatformTx) DiscardNetworkConfiguration(ctx context.Context, hostID domain.HostID, expected uint64) (HostNetworkConfiguration, error) {
	current, err := tx.lockedNetworkConfiguration(ctx, hostID, expected)
	if err != nil {
		return current, err
	}
	_, err = tx.rw.ExecContext(ctx, `UPDATE host_network_configurations SET draft_json = NULL, revision = revision + 1, operation_id = NULL WHERE host_id = ?`, hostID)
	if err != nil {
		return current, err
	}
	return readNetworkConfiguration(tx.rw.QueryRowContext(ctx, networkConfigurationSelect, hostID))
}

// ApplyNetworkConfiguration locks the entire host draft into one operation.
func (tx *PlatformTx) ApplyNetworkConfiguration(ctx context.Context, hostID domain.HostID, expected uint64, actor domain.PrincipalRef, requestID string, idempotency domain.OperationIdempotency) (domain.Operation, error) {
	current, err := tx.lockedNetworkConfiguration(ctx, hostID, expected)
	if err != nil {
		return domain.Operation{}, err
	}
	if current.Pending == nil || !current.Configuration.CanApply || current.Pending.BaseRevision != current.Configuration.Revision {
		return domain.Operation{}, fmt.Errorf("%w: no applicable network draft", ErrConflict)
	}
	for _, edit := range current.Pending.Changes {
		if err := tx.requireSafeHostInterfaceChange(ctx, hostID, current.Configuration.Interfaces, edit); err != nil {
			return domain.Operation{}, err
		}
	}
	componentID := domain.HostNetworkID(fmt.Sprintf("host-network-config-%d", hostID))
	intent := domain.HostNetworkChangeIntent{ComponentID: componentID, HostID: hostID, ExpectedRevision: expected, Configuration: *current.Pending}
	raw, err := json.Marshal(intent)
	if err != nil {
		return domain.Operation{}, err
	}
	host, err := tx.GetHost(ctx, hostID)
	if err != nil {
		return domain.Operation{}, err
	}
	resources := []domain.ResourceRef{{Kind: domain.ResourceKindHost, ID: fmt.Sprint(hostID)}, {Kind: domain.ResourceKindHostNetwork, ID: string(componentID)}, {Kind: domain.ResourceKindProvider, ID: string(host.ProviderID)}}
	operation, _, err := tx.CreateOperation(ctx, domain.OperationCreate{Type: domain.OperationTypeHostNetworkApply, Actor: actor,
		Input: raw, BindingGeneration: expected + 1, Resources: resources, Idempotency: idempotency,
		Locks: []domain.OperationLock{{Resource: resources[0]}, {Resource: resources[1], Generation: expected + 1}}, RequestID: requestID})
	if err != nil {
		return operation, err
	}
	_, err = tx.rw.ExecContext(ctx, `UPDATE host_network_configurations SET operation_id = ? WHERE host_id = ?`, operation.ID, hostID)
	return operation, err
}
