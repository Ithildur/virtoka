package dataplane

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/transferfile"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

type endpointState struct {
	Format              uint32                         `json:"format"`
	Identity            nodeproto.DataTransferIdentity `json:"identity"`
	Role                nodeproto.DataTransferRole     `json:"role"`
	Object              nodeproto.DataTransferObject   `json:"object"`
	Fingerprint         string                         `json:"fingerprint,omitempty"`
	PeerFingerprint     string                         `json:"peer_fingerprint,omitempty"`
	AuthorizationDigest string                         `json:"authorization_digest,omitempty"`
	PeerAddress         string                         `json:"peer_address,omitempty"`
	ListenerPort        uint16                         `json:"listener_port,omitempty"`
	CommittedOffset     domain.Bytes                   `json:"committed_offset"`
	State               domain.DataTransferState       `json:"state"`
	ErrorCode           string                         `json:"error_code,omitempty"`
	CertificatePEM      []byte                         `json:"certificate_pem,omitempty"`
	PrivateKeyPEM       []byte                         `json:"private_key_pem,omitempty"`
	CreatedAt           time.Time                      `json:"created_at"`
	UpdatedAt           time.Time                      `json:"updated_at"`
}

// Prepare creates one endpoint key pair and validates its exact local object.
// Repeating the same request returns the original key and durable offset.
func (service *Service) Prepare(ctx context.Context,
	request nodeproto.DataTransferPrepareRequest) (nodeproto.DataTransferPrepareResponse, error) {
	if request.Validate() != nil || !request.Identity.ExpiresAt.After(service.now().UTC()) ||
		request.Identity.ExpiresAt.Sub(service.now().UTC()) > 24*time.Hour {
		return nodeproto.DataTransferPrepareResponse{}, fmt.Errorf("invalid DataTransfer prepare request")
	}
	service.mu.Lock()
	defer service.mu.Unlock()
	if existing := service.states[request.Identity.TransferID]; existing != nil {
		if !samePrepare(existing, request) {
			return nodeproto.DataTransferPrepareResponse{}, ErrConflict
		}
		if err := service.expireIfNeededLocked(existing); err != nil {
			return nodeproto.DataTransferPrepareResponse{}, err
		}
		if request.Role == nodeproto.DataTransferDestination && service.ctx != nil &&
			destinationCanListen(existing.State) && service.listeners[existing.Identity.TransferID] == nil {
			if err := service.listenLocked(existing.Identity.TransferID, existing); err != nil {
				return nodeproto.DataTransferPrepareResponse{}, err
			}
		}
		if request.Role == nodeproto.DataTransferDestination && existing.State == domain.DataTransferStatePending &&
			service.reserved[existing.Identity.TransferID] == nil {
			previousPort := existing.ListenerPort
			if err := service.reserveListenerLocked(existing.Identity.TransferID, existing); err != nil {
				return nodeproto.DataTransferPrepareResponse{}, err
			}
			if err := service.saveLocked(existing); err != nil {
				service.closeListenerLocked(existing.Identity.TransferID)
				existing.ListenerPort = previousPort
				return nodeproto.DataTransferPrepareResponse{}, err
			}
		}
		return prepareResponse(existing), nil
	}
	certificate, privateKey, fingerprint, err := ephemeralCertificate(request.Identity.TransferID,
		request.Identity.ExpiresAt, service.now().UTC())
	if err != nil {
		return nodeproto.DataTransferPrepareResponse{}, err
	}
	state := &endpointState{Format: 1, Identity: canonicalIdentity(request.Identity), Role: request.Role,
		Object: request.Object(), Fingerprint: fingerprint, CertificatePEM: certificate,
		PrivateKeyPEM: privateKey, State: domain.DataTransferStatePending,
		CreatedAt: service.now().UTC(), UpdatedAt: service.now().UTC()}
	if request.Role == nodeproto.DataTransferSource {
		file, err := service.resolver.OpenDataTransferSource(ctx, request.Object())
		if err != nil {
			return nodeproto.DataTransferPrepareResponse{}, err
		}
		valid, verifyErr := verifyFile(ctx, file, request.Identity.Manifest)
		closeErr := file.Close()
		if verifyErr != nil || !valid || closeErr != nil {
			return nodeproto.DataTransferPrepareResponse{}, errors.Join(
				fmt.Errorf("source object does not match DataTransfer manifest"), verifyErr, closeErr)
		}
	} else {
		file, err := service.resolver.OpenDataTransferDestination(ctx, request.Object())
		if err != nil {
			return nodeproto.DataTransferPrepareResponse{}, err
		}
		if err := file.Truncate(int64(request.Identity.Manifest.SizeBytes)); err != nil {
			_ = file.Close()
			return nodeproto.DataTransferPrepareResponse{}, fmt.Errorf("size destination object: %w", err)
		}
		if err := file.Sync(); err != nil {
			_ = file.Close()
			return nodeproto.DataTransferPrepareResponse{}, fmt.Errorf("persist destination object: %w", err)
		}
		if err := file.Close(); err != nil {
			return nodeproto.DataTransferPrepareResponse{}, err
		}
		if err := service.reserveListenerLocked(state.Identity.TransferID, state); err != nil {
			return nodeproto.DataTransferPrepareResponse{}, err
		}
	}
	service.states[state.Identity.TransferID] = state
	if err := service.saveLocked(state); err != nil {
		service.closeListenerLocked(state.Identity.TransferID)
		delete(service.states, state.Identity.TransferID)
		return nodeproto.DataTransferPrepareResponse{}, err
	}
	return prepareResponse(state), nil
}

// Authorize pins the peer key and shared contract. A destination listener is
// opened only after this succeeds.
func (service *Service) Authorize(request nodeproto.DataTransferAuthorizeRequest) (nodeproto.DataTransferStatus, error) {
	if request.Validate() != nil {
		return nodeproto.DataTransferStatus{}, fmt.Errorf("invalid DataTransfer authorization")
	}
	service.mu.Lock()
	defer service.mu.Unlock()
	state := service.states[request.Identity.TransferID]
	if state == nil || state.Role != request.Role || !sameIdentity(state.Identity, request.Identity) {
		return nodeproto.DataTransferStatus{}, ErrConflict
	}
	if err := service.expireIfNeededLocked(state); err != nil {
		return statusOf(state), err
	}
	sourceFingerprint, destinationFingerprint := state.Fingerprint, request.PeerFingerprint
	if state.Role == nodeproto.DataTransferDestination {
		sourceFingerprint, destinationFingerprint = request.PeerFingerprint, state.Fingerprint
	}
	expected, err := nodeproto.DataTransferAuthorizationDigest(state.Identity,
		sourceFingerprint, destinationFingerprint)
	if err != nil || expected != request.AuthorizationDigest {
		return nodeproto.DataTransferStatus{}, ErrConflict
	}
	if state.State != domain.DataTransferStatePending && state.State != domain.DataTransferStateAuthorized &&
		state.State != domain.DataTransferStateTransferring && state.State != domain.DataTransferStateUncertain {
		return nodeproto.DataTransferStatus{}, ErrConflict
	}
	if state.PeerFingerprint != "" && state.PeerFingerprint != request.PeerFingerprint ||
		state.AuthorizationDigest != "" && state.AuthorizationDigest != request.AuthorizationDigest {
		return nodeproto.DataTransferStatus{}, ErrConflict
	}
	updated := cloneState(state)
	updated.PeerFingerprint = request.PeerFingerprint
	updated.AuthorizationDigest = request.AuthorizationDigest
	updated.PeerAddress = request.PeerAddress
	if updated.State == domain.DataTransferStatePending || updated.State == domain.DataTransferStateUncertain {
		updated.State = domain.DataTransferStateAuthorized
	}
	updated.ErrorCode = ""
	updated.UpdatedAt = service.now().UTC()
	if err := service.saveLocked(updated); err != nil {
		return nodeproto.DataTransferStatus{}, err
	}
	*state = *updated
	if state.Role == nodeproto.DataTransferDestination && service.ctx != nil && service.listeners[state.Identity.TransferID] == nil {
		if err := service.listenLocked(state.Identity.TransferID, state); err != nil {
			persistErr := service.transitionLocked(state, domain.DataTransferStateUncertain, "listener_unavailable")
			return statusOf(state), errors.Join(err, persistErr)
		}
	}
	return statusOf(state), nil
}

// Status returns one durable, secret-free endpoint fact.
func (service *Service) Status(reference nodeproto.DataTransferRef) (nodeproto.DataTransferStatus, error) {
	if reference.Validate() != nil {
		return nodeproto.DataTransferStatus{}, ErrConflict
	}
	id := reference.TransferID
	service.mu.Lock()
	defer service.mu.Unlock()
	state := service.states[id]
	if state == nil || state.Identity.OperationID != reference.OperationID {
		return nodeproto.DataTransferStatus{}, os.ErrNotExist
	}
	if err := service.expireIfNeededLocked(state); err != nil {
		return statusOf(state), err
	}
	return statusOf(state), nil
}

// Destroy removes only a terminal endpoint journal. Keys are already erased
// by terminal transition; nonterminal cleanup requires explicit resolution.
func (service *Service) Destroy(reference nodeproto.DataTransferRef) error {
	if reference.Validate() != nil {
		return ErrConflict
	}
	id := reference.TransferID
	service.mu.Lock()
	defer service.mu.Unlock()
	state := service.states[id]
	if state == nil || state.Identity.OperationID != reference.OperationID {
		return os.ErrNotExist
	}
	if err := service.expireIfNeededLocked(state); err != nil {
		return err
	}
	if !transferTerminal(state.State) || service.running[id] {
		return ErrConflict
	}
	return service.destroyTerminalLocked(id)
}

func (service *Service) destroyTerminalLocked(id domain.DataTransferID) error {
	service.closeListenerLocked(id)
	state := service.states[id]
	if state == nil || service.resolver.ReleaseDataTransferObject(state.Object) != nil {
		service.journalFailures[id] = struct{}{}
		return fmt.Errorf("release DataTransfer object")
	}
	if err := os.Remove(service.path(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		service.journalFailures[id] = struct{}{}
		return err
	}
	if err := syncDirectory(service.config.Root); err != nil {
		service.journalFailures[id] = struct{}{}
		return err
	}
	delete(service.states, id)
	delete(service.journalFailures, id)
	return nil
}

func (service *Service) commitOffset(id domain.DataTransferID, offset domain.Bytes) error {
	service.mu.Lock()
	defer service.mu.Unlock()
	state := service.states[id]
	if state == nil || transferTerminal(state.State) || offset < state.CommittedOffset ||
		offset > state.Identity.Manifest.SizeBytes {
		return ErrConflict
	}
	if offset == state.CommittedOffset {
		return nil
	}
	updated := cloneState(state)
	updated.CommittedOffset = offset
	updated.State = domain.DataTransferStateTransferring
	updated.ErrorCode = ""
	updated.UpdatedAt = service.now().UTC()
	if err := service.saveLocked(updated); err != nil {
		return err
	}
	*state = *updated
	return nil
}

func (service *Service) finishLocked(state *endpointState, next domain.DataTransferState, code string) error {
	updated := cloneState(state)
	updated.State, updated.ErrorCode, updated.UpdatedAt = next, code, service.now().UTC()
	clear(updated.PrivateKeyPEM)
	clear(updated.CertificatePEM)
	updated.PrivateKeyPEM, updated.CertificatePEM = nil, nil
	updated.PeerFingerprint, updated.AuthorizationDigest, updated.PeerAddress = "", "", ""
	if err := service.saveLocked(updated); err != nil {
		return err
	}
	service.closeListenerLocked(state.Identity.TransferID)
	*state = *updated
	return nil
}

func (service *Service) transitionLocked(state *endpointState, next domain.DataTransferState, code string) error {
	updated := cloneState(state)
	updated.State = next
	updated.ErrorCode = code
	updated.UpdatedAt = service.now().UTC()
	if err := service.saveLocked(updated); err != nil {
		return err
	}
	*state = *updated
	return nil
}

func (service *Service) closeListenerLocked(id domain.DataTransferID) {
	if listener := service.listeners[id]; listener != nil {
		_ = listener.Close()
		delete(service.listeners, id)
	}
	if listener := service.reserved[id]; listener != nil {
		_ = listener.Close()
		delete(service.reserved, id)
	}
}

func (service *Service) expireIfNeededLocked(state *endpointState) error {
	if state.Identity.ExpiresAt.After(service.now().UTC()) || transferTerminal(state.State) {
		return nil
	}
	return errors.Join(fmt.Errorf("DataTransfer authorization expired"), service.expireLocked(state))
}

func (service *Service) expireLocked(state *endpointState) error {
	return service.finishLocked(state, domain.DataTransferStateExpired, "authorization_expired")
}

func prepareResponse(state *endpointState) nodeproto.DataTransferPrepareResponse {
	return nodeproto.DataTransferPrepareResponse{TransferID: state.Identity.TransferID,
		Role: state.Role, Fingerprint: state.Fingerprint, ListenerPort: state.ListenerPort,
		CommittedOffset: state.CommittedOffset, State: state.State}
}

func statusOf(state *endpointState) nodeproto.DataTransferStatus {
	return nodeproto.DataTransferStatus{TransferID: state.Identity.TransferID, Role: state.Role,
		State: state.State, CommittedOffset: state.CommittedOffset,
		ErrorCode: state.ErrorCode, UpdatedAt: state.UpdatedAt}
}

func samePrepare(state *endpointState, request nodeproto.DataTransferPrepareRequest) bool {
	return state.Role == request.Role && reflect.DeepEqual(state.Object, request.Object()) &&
		sameIdentity(state.Identity, request.Identity)
}

func sameIdentity(left, right nodeproto.DataTransferIdentity) bool {
	return reflect.DeepEqual(canonicalIdentity(left), canonicalIdentity(right))
}

func canonicalIdentity(identity nodeproto.DataTransferIdentity) nodeproto.DataTransferIdentity {
	identity.ExpiresAt = identity.ExpiresAt.UTC()
	return identity
}

func cloneState(state *endpointState) *endpointState {
	clone := *state
	clone.CertificatePEM = bytes.Clone(state.CertificatePEM)
	clone.PrivateKeyPEM = bytes.Clone(state.PrivateKeyPEM)
	return &clone
}

func validateState(state *endpointState) error {
	if state == nil || state.Format != 1 || state.Identity.Validate() != nil ||
		state.Object.Validate() != nil || state.Fingerprint == "" ||
		state.CreatedAt.IsZero() || state.UpdatedAt.IsZero() ||
		state.CommittedOffset > state.Identity.Manifest.SizeBytes ||
		(state.Role != nodeproto.DataTransferSource && state.Role != nodeproto.DataTransferDestination) {
		return fmt.Errorf("DataTransfer journal state is invalid")
	}
	if statusOf(state).Validate() != nil {
		return fmt.Errorf("DataTransfer journal status is invalid")
	}
	terminal := transferTerminal(state.State)
	if terminal != (len(state.CertificatePEM) == 0 && len(state.PrivateKeyPEM) == 0) {
		return fmt.Errorf("DataTransfer key lifecycle is invalid")
	}
	if !terminal && (!strings.HasPrefix(string(state.CertificatePEM), "-----BEGIN CERTIFICATE-----") ||
		!strings.HasPrefix(string(state.PrivateKeyPEM), "-----BEGIN PRIVATE KEY-----")) {
		return fmt.Errorf("DataTransfer key material is invalid")
	}
	return nil
}

func transferTerminal(state domain.DataTransferState) bool {
	switch state {
	case domain.DataTransferStateSucceeded, domain.DataTransferStateFailed, domain.DataTransferStateExpired:
		return true
	default:
		return false
	}
}

func verifyFile(ctx context.Context, file *os.File, manifest domain.ObjectManifest) (bool, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return false, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(manifest.SizeBytes) {
		return false, err
	}
	actual, err := transferfile.Digest(ctx, file)
	if err != nil {
		return false, err
	}
	return actual == manifest.Digest, nil
}
