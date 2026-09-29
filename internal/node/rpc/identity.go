package rpc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	nodestate "github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"golang.org/x/crypto/ssh"
)

const maximumAuthorizedKeysBytes = 8 << 10

func (server *Server) stageHostIdentity(payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.HostIdentityChange](payload, 64<<10)
	if err != nil || request.Validate() != nil || request.InstallationID != server.state.Identity().InstallationID {
		return nil, invalidPayload()
	}
	previous, err := canonicalManagerPublicKey(request.PreviousPublicKey)
	if err != nil {
		return nil, invalidPayload()
	}
	candidate, err := canonicalManagerPublicKey(request.CandidatePublicKey)
	if err != nil {
		return nil, invalidPayload()
	}
	keys, err := server.readManagerKeys()
	if err != nil {
		return nil, internalFailure()
	}
	if !sameKeys(keys, []string{previous}) && !sameKeys(keys, []string{previous, candidate}) {
		return nil, &nodeproto.Error{Code: "identity_conflict", Message: "Node Manager key set differs from the rotation intent"}
	}
	if len(keys) == 1 {
		if err := server.writeManagerKeys([]string{previous, candidate}); err != nil {
			return nil, internalFailure()
		}
	}
	return server.hostIdentityKeys([]string{previous, candidate}), nil
}

func (server *Server) commitHostIdentity(payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.HostIdentityChange](payload, 64<<10)
	if err != nil || request.Validate() != nil || request.InstallationID != server.state.Identity().InstallationID {
		return nil, invalidPayload()
	}
	previous, err := canonicalManagerPublicKey(request.PreviousPublicKey)
	if err != nil {
		return nil, invalidPayload()
	}
	candidate, err := canonicalManagerPublicKey(request.CandidatePublicKey)
	if err != nil {
		return nil, invalidPayload()
	}
	keys, err := server.readManagerKeys()
	if err != nil {
		return nil, internalFailure()
	}
	if !sameKeys(keys, []string{previous, candidate}) && !sameKeys(keys, []string{candidate}) {
		return nil, &nodeproto.Error{Code: "identity_conflict", Message: "Node Manager key set differs from the rotation intent"}
	}
	if len(keys) == 2 {
		if err := server.writeManagerKeys([]string{candidate}); err != nil {
			return nil, internalFailure()
		}
	}
	return server.hostIdentityKeys([]string{candidate}), nil
}

func (server *Server) revokeHostIdentity(payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.HostIdentityRevoke](payload, 64<<10)
	if err != nil || request.Validate() != nil || request.InstallationID != server.state.Identity().InstallationID {
		return nil, invalidPayload()
	}
	key, err := canonicalManagerPublicKey(request.PublicKey)
	if err != nil {
		return nil, invalidPayload()
	}
	keys, err := server.readManagerKeys()
	if err != nil {
		return nil, internalFailure()
	}
	if !sameKeys(keys, []string{key}) && len(keys) != 0 {
		return nil, &nodeproto.Error{Code: "identity_conflict", Message: "Node Manager key set differs from the revoke intent"}
	}
	if len(keys) == 1 {
		if err := server.writeManagerKeys(nil); err != nil {
			return nil, internalFailure()
		}
	}
	return server.hostIdentityKeys(nil), nil
}

func (server *Server) prepareHostRemoval(frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.HostRemovalRequest](frame.Payload, 64<<10)
	if err != nil || request.Validate() != nil || frame.Header.OperationID == "" ||
		request.InstallationID != server.state.Identity().InstallationID {
		return nil, invalidPayload()
	}
	expected, err := removalManagerKeys(request.PublicKey)
	if err != nil {
		return nil, invalidPayload()
	}
	keys, err := server.readManagerKeys()
	if err != nil {
		return nil, internalFailure()
	}
	if !sameKeys(keys, expected) {
		return nil, &nodeproto.Error{Code: "identity_conflict", Message: "Node Manager key set differs from the removal intent"}
	}
	removal, err := server.state.PrepareRemoval(frame.Header.OperationID)
	if err != nil {
		if errors.Is(err, nodestate.ErrConflict) {
			return nil, &nodeproto.Error{Code: "operation_conflict", Message: "Node removal intent conflicts with durable state"}
		}
		return nil, internalFailure()
	}
	return nodeproto.HostRemovalResponse{
		InstallationID: removal.InstallationID, OperationID: removal.OperationID, Phase: "prepared",
	}, nil
}

func (server *Server) commitHostRemoval(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	server.removalMu.Lock()
	defer server.removalMu.Unlock()
	request, err := nodeproto.DecodePayload[nodeproto.HostRemovalRequest](frame.Payload, 64<<10)
	if err != nil || request.Validate() != nil || frame.Header.OperationID == "" ||
		request.InstallationID != server.state.Identity().InstallationID || server.config.Remove == nil {
		return nil, invalidPayload()
	}
	expected, err := removalManagerKeys(request.PublicKey)
	if err != nil {
		return nil, invalidPayload()
	}
	keys, err := server.readManagerKeys()
	if err != nil {
		return nil, internalFailure()
	}
	if !sameKeys(keys, expected) {
		return nil, &nodeproto.Error{Code: "identity_conflict", Message: "Node Manager key set differs from the removal intent"}
	}
	removal, exists := server.state.Removal()
	if !exists || removal.OperationID != frame.Header.OperationID ||
		(removal.Phase != nodestate.RemovalPrepared && removal.Phase != nodestate.RemovalCommitted) {
		return nil, &nodeproto.Error{Code: "operation_conflict", Message: "Node removal was not prepared by this Operation"}
	}
	if removal.Phase == nodestate.RemovalPrepared {
		removal, err = server.state.CommitRemoval(frame.Header.OperationID)
		if err != nil {
			return nil, internalFailure()
		}
	}
	server.runtimeMu.RLock()
	stopBusiness := server.stopBusiness
	server.runtimeMu.RUnlock()
	if stopBusiness != nil {
		stopBusiness()
	}
	if err := server.config.Remove(ctx, removal.OperationID, removal.InstallationID); err != nil {
		return nil, &nodeproto.Error{Code: "host_removal_incomplete", Message: "Node cleanup did not complete", Retryable: true}
	}
	return nodeproto.HostRemovalResponse{
		InstallationID: removal.InstallationID, OperationID: removal.OperationID, Phase: "removed",
	}, nil
}

func (server *Server) hostIdentityKeys(keys []string) nodeproto.HostIdentityKeys {
	return nodeproto.HostIdentityKeys{
		InstallationID: server.state.Identity().InstallationID,
		PublicKeys:     append([]string(nil), keys...),
	}
}

func (server *Server) readManagerKeys() ([]string, error) {
	file, err := os.OpenFile(server.config.MaintenanceKeysPath, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if _, statErr := os.Lstat(server.config.MaintenanceKeysPath); errors.Is(statErr, os.ErrNotExist) {
				return nil, nil
			}
		}
		return nil, fmt.Errorf("open Manager authorized keys: %w", err)
	}
	defer file.Close()
	if err := validateAuthorizedKeysFile(file, server.config.MaintenanceUID, uint32(server.config.MaintenanceGID)); err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(file, maximumAuthorizedKeysBytes+1))
	if err != nil || len(raw) > maximumAuthorizedKeysBytes {
		return nil, fmt.Errorf("read bounded Manager authorized keys")
	}
	if len(raw) == 0 {
		return nil, nil
	}
	if !bytes.HasSuffix(raw, []byte("\n")) {
		return nil, fmt.Errorf("Manager authorized keys is not canonical")
	}
	prefix := server.maintenanceAuthorizedKeyPrefix()
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	keys := make([]string, 0, len(lines))
	for _, line := range lines {
		if !strings.HasPrefix(line, prefix) {
			return nil, fmt.Errorf("Manager authorized key forced command differs")
		}
		key, err := canonicalManagerPublicKey(strings.TrimPrefix(line, prefix))
		if err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	if len(keys) > 2 || len(keys) == 2 && keys[0] == keys[1] {
		return nil, fmt.Errorf("Manager authorized key set is invalid")
	}
	return keys, nil
}

func removalManagerKeys(raw string) ([]string, error) {
	if raw == "" {
		return nil, nil
	}
	key, err := canonicalManagerPublicKey(raw)
	if err != nil {
		return nil, err
	}
	return []string{key}, nil
}

func (server *Server) writeManagerKeys(keys []string) error {
	directory := filepath.Dir(server.config.MaintenanceKeysPath)
	if err := validateAuthorizedKeysDirectory(directory, server.config.MaintenanceUID, uint32(server.config.MaintenanceGID)); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(directory, ".authorized-keys-")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	failed := true
	defer func() {
		if failed {
			_ = temporary.Close()
		}
	}()
	if err := temporary.Chown(int(server.config.MaintenanceUID), server.config.MaintenanceGID); err != nil {
		return err
	}
	if err := temporary.Chmod(0o600); err != nil {
		return err
	}
	prefix := server.maintenanceAuthorizedKeyPrefix()
	for _, key := range keys {
		canonical, err := canonicalManagerPublicKey(key)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(temporary, "%s%s\n", prefix, canonical); err != nil {
			return err
		}
	}
	if err := temporary.Sync(); err != nil {
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporaryPath, server.config.MaintenanceKeysPath); err != nil {
		return err
	}
	directoryFile, err := os.Open(directory)
	if err != nil {
		return err
	}
	defer directoryFile.Close()
	if err := directoryFile.Sync(); err != nil {
		return err
	}
	failed = false
	return nil
}

func (server *Server) maintenanceAuthorizedKeyPrefix() string {
	const command = "/usr/bin/sudo -n /opt/virtoka-node/current/virtoka-node-cli maintenance"
	return "restrict,no-agent-forwarding,no-port-forwarding,no-pty,no-user-rc,no-X11-forwarding,command=\"" + command + "\" "
}

func validateAuthorizedKeysFile(file *os.File, uid, gid uint32) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || stat.Uid != uid || stat.Gid != gid || info.Mode().Perm() != 0o600 {
		return fmt.Errorf("Manager authorized keys ownership or permissions are unsafe")
	}
	return nil
}

func validateAuthorizedKeysDirectory(path string, uid, gid uint32) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || stat.Uid != uid || stat.Gid != gid || info.Mode().Perm() != 0o700 {
		return fmt.Errorf("Manager SSH directory ownership or permissions are unsafe")
	}
	return nil
}

func canonicalManagerPublicKey(raw string) (string, error) {
	if strings.TrimSpace(raw) != raw || strings.ContainsAny(raw, "\x00\r\n\t") || len(strings.Fields(raw)) != 2 {
		return "", fmt.Errorf("Manager public key is not canonical")
	}
	key, _, _, trailing, err := ssh.ParseAuthorizedKey([]byte(raw))
	if err != nil || key.Type() != ssh.KeyAlgoED25519 || len(strings.TrimSpace(string(trailing))) != 0 {
		return "", fmt.Errorf("Manager public key must be Ed25519")
	}
	canonical := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
	if raw != canonical {
		return "", fmt.Errorf("Manager public key is not canonical")
	}
	return canonical, nil
}

func sameKeys(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func (server *Server) prepareControlIdentity(payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.ControlIdentityPrepareRequest](payload, 64<<10)
	identity := server.state.Identity()
	if err != nil || request.Validate() != nil || request.InstallationID != identity.InstallationID {
		return nil, invalidPayload()
	}
	prepared, err := server.controlIdentity.Prepare()
	if err != nil {
		return nil, &nodeproto.Error{Code: "control_identity_unavailable", Message: "Node control identity could not be prepared"}
	}
	response := nodeproto.ControlIdentityPrepareResponse{
		InstallationID:     identity.InstallationID,
		CurrentFingerprint: prepared.CurrentFingerprint, CurrentExpiresAt: prepared.CurrentExpiresAt,
		CandidateKeyFingerprint: prepared.CandidateKeyFingerprint, CSR: prepared.CSR,
	}
	if response.Validate() != nil {
		return nil, internalFailure()
	}
	return response, nil
}

func (server *Server) installControlIdentity(payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.ControlIdentityInstallRequest](payload, 64<<10)
	identity := server.state.Identity()
	if err != nil || request.Validate() != nil || request.InstallationID != identity.InstallationID {
		return nil, invalidPayload()
	}
	installed, err := server.controlIdentity.Install(request.Certificate,
		request.CertificateFingerprint, request.CandidateKeyFingerprint)
	if err != nil {
		return nil, &nodeproto.Error{Code: "control_identity_conflict", Message: "renewed Node control identity does not match the prepared key"}
	}
	response := nodeproto.ControlIdentityInstallResponse{
		InstallationID: identity.InstallationID, Fingerprint: installed.Fingerprint,
		ExpiresAt: installed.ExpiresAt, Restarting: true,
	}
	server.scheduleRestart()
	return response, nil
}

func (server *Server) acquireLease(payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.LeaseAcquireRequest](payload, 64<<10)
	if err != nil {
		return nil, invalidPayload()
	}
	response, err := server.state.AcquireLease(request.PanelInstanceID, request.ControllerEpoch, request.RequestedTTL)
	if err != nil {
		if errors.Is(err, nodestate.ErrLeaseHeld) {
			return nil, &nodeproto.Error{Code: "controller_lease_held", Message: "another Panel owns the active controller lease", Retryable: true}
		}
		return nil, internalFailure()
	}
	return response, nil
}

func (server *Server) renewLease(payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.LeaseRenewRequest](payload, 64<<10)
	if err != nil {
		return nil, invalidPayload()
	}
	response, err := server.state.RenewLease(request)
	if err != nil {
		if errors.Is(err, nodestate.ErrLeaseInvalid) {
			return nil, &nodeproto.Error{Code: "controller_lease_invalid", Message: "controller lease could not be renewed"}
		}
		return nil, internalFailure()
	}
	return response, nil
}
