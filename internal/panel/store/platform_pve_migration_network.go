package store

import (
	"context"
	"encoding/json/v2"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

func (tx *PlatformTx) stagePVEMigrationNICChanges(ctx context.Context, current domain.ServerBinding,
	intent domain.BindingIntent, nics []migrationNICPlan) error {
	var requests []nodeproto.ServerNICChangeRequest
	for _, nic := range nics {
		if nic.IPv4PrefixID == "" && nic.IPv6PrefixID == "" {
			continue
		}
		before, after, err := tx.nicChangeRuntimeStates(ctx, domain.ChangeNICIntent{
			NICID: nic.NICID, NetworkID: nic.DestinationNetwork, Change: domain.NICReaddress,
		}, current.Generation, intent.OperationID)
		if err != nil {
			return err
		}
		if !after.Firewall {
			return ErrPVEMigrationIPChangeUnsupported
		}
		id, err := newID("migration-nic")
		if err != nil {
			return err
		}
		request := nodeproto.ServerNICChangeRequest{
			Operation: nodeproto.OperationMeta{OperationID: domain.OperationID(id), BindingGeneration: intent.Generation},
			Target:    nodeproto.ServerTarget{ServerID: current.ServerID, IncarnationID: current.IncarnationID, PVE: current.PVE},
			Change:    domain.NICReaddress, Before: before, After: after,
		}
		request.Operation.InputDigest, err = nodeproto.ServerNICChangeInputDigest(request)
		if err != nil {
			return err
		}
		requests = append(requests, request)
	}
	if len(requests) == 0 {
		return nil
	}
	raw, err := json.Marshal(requests)
	if err != nil {
		return err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO pve_migration_network_changes (operation_id, requests_json)
		VALUES (?, ?)`, intent.OperationID, string(raw))
	return dbError(err)
}

func pveMigrationNICChanges(ctx context.Context, reader sqlQueryer, operationID domain.OperationID) ([]nodeproto.ServerNICChangeRequest, error) {
	var raw []byte
	if err := reader.QueryRowContext(ctx, `SELECT requests_json FROM pve_migration_network_changes WHERE operation_id = ?`, operationID).Scan(&raw); err != nil {
		return nil, err
	}
	var requests []nodeproto.ServerNICChangeRequest
	if err := json.Unmarshal(raw, &requests); err != nil {
		return nil, err
	}
	if len(requests) == 0 {
		return nil, fmt.Errorf("stored PVE migration address changes are empty")
	}
	return requests, nil
}

// PreparePVEMigrationNICChanges returns the fixed NIC intents after PVE has moved the stopped Guest.
func (s *Platform) PreparePVEMigrationNICChanges(ctx context.Context, operationID domain.OperationID) (domain.HostID, []nodeproto.ServerNICChangeRequest, error) {
	dispatch, err := s.GetOperationDispatch(ctx, operationID)
	if err != nil {
		return 0, nil, err
	}
	if dispatch.Method != nodeproto.MethodServerMigrate || dispatch.State != OperationDispatchAcknowledged || dispatch.NodeState != domain.OperationStateSucceeded {
		return 0, nil, ErrConflict
	}
	intent, err := getBindingIntent(ctx, s.db, operationID)
	if err != nil {
		return 0, nil, err
	}
	requests, err := pveMigrationNICChanges(ctx, s.db, operationID)
	return intent.HostID, requests, err
}

// PVEMigrationNetworkReadback proves the requested NIC changes and the final Guest configuration.
type PVEMigrationNetworkReadback struct {
	Statuses   []nodeproto.OperationStatus
	Inspection nodeproto.PVEBackendInspection
}

// MarkPVEMigrationNetworkUncertain retains resources after a destination NIC change fails.
func (s *Platform) MarkPVEMigrationNetworkUncertain(ctx context.Context, operationID domain.OperationID) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		operation, err := tx.GetOperation(ctx, operationID)
		if err != nil || operation.State == domain.OperationStateUncertain {
			return err
		}
		if operation.Type != domain.OperationTypeServerMigrate || operation.State != domain.OperationStateRunning {
			return ErrConflict
		}
		if err := tx.markBindingIntentUncertain(ctx, operationID); err != nil {
			return err
		}
		_, err = tx.FinishOperation(ctx, operationID, operation.State, OperationFinish{
			State: domain.OperationStateUncertain, ProviderTaskRef: operation.ProviderTaskRef,
			Phase: "migration_finalize_uncertain", ErrorCode: "operation_uncertain",
		})
		return err
	})
}

func (tx *PlatformTx) verifyPVEMigrationNICChanges(ctx context.Context, operationID domain.OperationID,
	change *PVEMigrationNetworkReadback, original nodeproto.PVEBackendInspection) error {
	requests, err := pveMigrationNICChanges(ctx, tx.rw, operationID)
	if err != nil {
		return err
	}
	if change == nil || len(requests) != len(change.Statuses) ||
		change.Inspection.Validate() != nil || change.Inspection.Request != original.Request ||
		change.Inspection.NodeName != original.NodeName || change.Inspection.Power != domain.PowerStateStopped {
		return fmt.Errorf("%w: PVE network changes are unconfirmed", ErrConflict)
	}
	for i, request := range requests {
		status := change.Statuses[i]
		result, err := nodeproto.DecodePayload[nodeproto.ServerNICChangeResult](status.Result, 1<<20)
		if err != nil || result.Validate() != nil || result.NICID != request.After.NICID || result.Change != domain.NICReaddress ||
			status.OperationID != request.Operation.OperationID || status.InputDigest != request.Operation.InputDigest || status.State != domain.OperationStateSucceeded ||
			i == len(requests)-1 && result.ConfigurationDigest != change.Inspection.ConfigurationDigest {
			return fmt.Errorf("%w: PVE network change receipt differs", ErrConflict)
		}
	}
	return nil
}
