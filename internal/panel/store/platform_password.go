package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// CreatePasswordResetIntent atomically stores the non-secret Operation,
// encrypted transient input, Server lock, and secret-free Node dispatch.
func (s *Platform) CreatePasswordResetIntent(ctx context.Context, input domain.OperationCreate,
	username string, crypted bool, password []byte, generated bool, expiresAt time.Time) (domain.Operation, bool, error) {
	var operation domain.Operation
	var reused bool
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		operation, reused, err = tx.createPasswordResetIntent(ctx, input, username, crypted, password, generated, expiresAt)
		return err
	})
	return operation, reused, err
}

func (tx *PlatformTx) createPasswordResetIntent(ctx context.Context, input domain.OperationCreate,
	username string, crypted bool, password []byte, generated bool, expiresAt time.Time) (domain.Operation, bool, error) {
	if input.Type != domain.OperationTypeServerPasswordReset || len(username) == 0 || len(username) > 128 ||
		len(password) < 5 || len(password) > 1024 || !utf8.Valid(password) || !expiresAt.After(tx.now) {
		return domain.Operation{}, false, fmt.Errorf("%w: password reset intent is invalid", ErrInvalid)
	}
	for _, character := range username {
		if character < 0x21 || character == 0x7f {
			return domain.Operation{}, false, fmt.Errorf("%w: password reset username is invalid", ErrInvalid)
		}
	}
	serverID, err := singleServerResource(input.Resources)
	if err != nil {
		return domain.Operation{}, false, err
	}
	server, err := tx.GetServer(ctx, serverID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if server.Lifecycle != domain.ServerLifecycleActive || server.AdministrativeState != domain.AdministrativeStateEnabled || server.Suspended {
		return domain.Operation{}, false, fmt.Errorf("%w: Server cannot reset a guest password", ErrConflict)
	}
	if server.Kind == domain.ServerKindPVELXC &&
		(!domain.ValidLinuxUsername(username) || strings.ContainsAny(string(password), "\r\n") || crypted) {
		return domain.Operation{}, false, fmt.Errorf("%w: LXC password reset requires a portable username and plaintext line-safe password", ErrInvalid)
	}
	binding, err := tx.CurrentBinding(ctx, serverID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if binding.Generation != input.BindingGeneration {
		return domain.Operation{}, false, fmt.Errorf("%w: password reset Binding changed", ErrConflict)
	}
	host, err := tx.GetHost(ctx, binding.HostID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	provider, err := tx.GetProvider(ctx, binding.ProviderID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if host.ProviderID != binding.ProviderID || host.Lifecycle != domain.HostLifecycleEnrolled || host.Maintenance ||
		host.InstallationID == "" || provider.State != domain.ProviderStateActive ||
		!host.Capabilities.Has(domain.CapabilityServerPasswordReset) ||
		!provider.Capabilities.Has(domain.CapabilityServerPasswordReset) {
		return domain.Operation{}, false, fmt.Errorf("%w: password reset capability is unavailable", ErrConflict)
	}
	var power domain.PowerState
	var observedGeneration uint64
	var stale bool
	if err := tx.rw.QueryRowContext(ctx, `SELECT power_state, binding_generation, stale
		FROM observed_servers WHERE server_id = ?`, serverID).Scan(&power, &observedGeneration, &stale); err != nil {
		return domain.Operation{}, false, err
	}
	if stale || power != domain.PowerStateRunning && power != domain.PowerStateStopped || observedGeneration != binding.Generation {
		return domain.Operation{}, false, fmt.Errorf("%w: password reset requires a fresh running or stopped Server", ErrConflict)
	}
	intent := domain.PasswordResetIntent{ServerID: serverID, Username: username, Crypted: crypted, Generated: generated}
	input.Input, err = json.Marshal(intent)
	if err != nil {
		return domain.Operation{}, false, err
	}
	operation, reused, err := tx.CreateOperation(ctx, input)
	if err != nil || reused {
		return operation, reused, err
	}
	if _, err := tx.CreateOperationSecret(ctx, operation.ID, domain.SecretDirectionInput,
		domain.OperationSecretPasswordReset, password, expiresAt); err != nil {
		return domain.Operation{}, false, err
	}
	target := nodeproto.ServerTarget{ServerID: serverID, IncarnationID: binding.IncarnationID,
		PVE: binding.PVE, Native: binding.Native}
	request := nodeproto.PasswordResetRequest{
		Operation: nodeproto.OperationMeta{OperationID: operation.ID, BindingGeneration: binding.Generation,
			InputDigest: "sha256:" + strings.Repeat("0", 64)},
		Target: target, Username: username, Crypted: crypted,
	}
	if binding.Native != nil {
		request.NativeSeed, err = tx.passwordResetSeed(ctx, binding)
		if err != nil {
			return domain.Operation{}, false, err
		}
	}
	digest, err := nodeproto.PasswordResetInputDigest(request)
	if err != nil {
		return domain.Operation{}, false, fmt.Errorf("build password reset digest: %w", err)
	}
	request.Operation.InputDigest = digest
	payload, err := json.Marshal(request)
	if err != nil || len(payload) > 64<<10 {
		return domain.Operation{}, false, fmt.Errorf("encode password reset dispatch")
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO operation_dispatches (
		operation_id, host_id, installation_id, protocol, method, payload_json,
		input_digest, state, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, 'prepared', ?)`, operation.ID, binding.HostID,
		host.InstallationID, nodeproto.ProtocolBusinessV1, nodeproto.MethodServerPasswordReset,
		string(payload), digest, databaseTime(tx.now))
	if err != nil {
		return domain.Operation{}, false, dbError(err)
	}
	return operation, false, nil
}

func (tx *PlatformTx) passwordResetSeed(ctx context.Context, binding domain.ServerBinding) (*nodeproto.NativeManagedVolumeTarget, error) {
	state, err := tx.nativeConfigState(ctx, binding.ServerID)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !nativeSeedManageable(state.Committed.Config) {
		return nil, nil
	}
	for _, disk := range state.Committed.Config.Disks {
		if disk.Role != "cloud_init" {
			continue
		}
		volume, err := tx.getVolume(ctx, disk.VolumeID)
		if err != nil {
			return nil, err
		}
		if volume.ServerID != binding.ServerID || volume.BindingGeneration != binding.Generation ||
			volume.Lifecycle != domain.VolumeLifecycleActive || volume.Role != "cloud_init" {
			return nil, fmt.Errorf("%w: password initialization Volume changed", ErrConflict)
		}
		_, location, err := tx.nodeStorageTarget(ctx, binding, volume.Storage)
		if err != nil {
			return nil, err
		}
		if location == nil {
			return nil, fmt.Errorf("%w: password initialization storage is unavailable", ErrConflict)
		}
		target := &nodeproto.NativeManagedVolumeTarget{VolumeID: volume.ID,
			OwnershipToken: volume.OwnershipMarker, Role: volume.Role, DeviceIndex: volume.DeviceIndex,
			Location: *location, ObjectPath: volume.ObjectPath, Format: volume.Format}
		if target.Validate() != nil {
			return nil, fmt.Errorf("%w: password initialization Volume is invalid", ErrConflict)
		}
		return target, nil
	}
	return nil, nil
}
