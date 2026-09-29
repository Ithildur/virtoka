package dataplane

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

var (
	errSourceUnreadable = errors.New("DataTransfer source object is unreadable")
	errSourceTruncated  = errors.New("DataTransfer source object is shorter than its manifest")
)

// Begin starts a source stream under the Daemon lifetime and returns after the
// durable running transition. Long volume copies never occupy a control RPC.
func (service *Service) Begin(reference nodeproto.DataTransferRef) (nodeproto.DataTransferStatus, error) {
	service.mu.Lock()
	runtimeContext := service.ctx
	service.mu.Unlock()
	if runtimeContext == nil || runtimeContext.Err() != nil {
		return nodeproto.DataTransferStatus{}, ErrCapabilityMissing
	}
	state, start, err := service.beginSource(reference)
	if err != nil {
		return nodeproto.DataTransferStatus{}, err
	}
	if !start {
		return statusOf(state), nil
	}
	workerContext, stop := context.WithCancel(runtimeContext)
	service.mu.Lock()
	service.sourceStop[reference.TransferID] = stop
	service.mu.Unlock()
	if !service.launch(func() { service.runSourceWorker(workerContext, reference.TransferID) }) {
		stop()
		service.mu.Lock()
		delete(service.sourceStop, reference.TransferID)
		delete(service.running, reference.TransferID)
		service.mu.Unlock()
		service.interruptSource(reference.TransferID, "daemon_stopping")
		return nodeproto.DataTransferStatus{}, ErrCapabilityMissing
	}
	return statusOf(state), nil
}

func (service *Service) beginSource(reference nodeproto.DataTransferRef) (*endpointState, bool, error) {
	if reference.Validate() != nil {
		return nil, false, ErrConflict
	}
	id := reference.TransferID
	service.mu.Lock()
	defer service.mu.Unlock()
	state := service.states[id]
	if state == nil || state.Identity.OperationID != reference.OperationID || state.Role != nodeproto.DataTransferSource ||
		state.State != domain.DataTransferStateAuthorized && state.State != domain.DataTransferStateTransferring &&
			state.State != domain.DataTransferStateUncertain {
		return nil, false, ErrConflict
	}
	if err := service.expireIfNeededLocked(state); err != nil {
		return nil, false, err
	}
	// Start recovery may restore a durable transferring source before the
	// Manager retries Begin. The running worker already owns the stream; the
	// repeated command observes that fact instead of creating a second worker
	// or turning an at-least-once control delivery into a conflict.
	if service.running[id] {
		return cloneState(state), false, nil
	}
	service.running[id] = true
	if err := service.transitionLocked(state, domain.DataTransferStateTransferring, ""); err != nil {
		delete(service.running, id)
		return nil, false, err
	}
	return cloneState(state), true, nil
}

func (service *Service) runSourceWorker(ctx context.Context, id domain.DataTransferID) {
	defer func() {
		service.mu.Lock()
		if stop := service.sourceStop[id]; stop != nil {
			stop()
		}
		delete(service.running, id)
		delete(service.sourceStop, id)
		service.mu.Unlock()
	}()
	delay := service.retryMinimum
	attempt := uint32(0)
	for {
		state, ok := service.sourceAttempt(id)
		if !ok {
			return
		}
		outcome, code := sourceAttemptOutcome(service.runSource(ctx, state))
		if outcome != "" {
			if !service.finishSourceAttempt(id, outcome, code) {
				service.interruptSource(id, "journal_unavailable")
			}
			return
		}
		if !service.interruptSource(id, "transfer_interrupted") || ctx.Err() != nil {
			return
		}
		timer := time.NewTimer(jitteredRetry(delay, id, attempt))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if delay < service.retryMaximum {
			delay = min(delay*2, service.retryMaximum)
		}
		attempt++
	}
}

func jitteredRetry(delay time.Duration, id domain.DataTransferID, attempt uint32) time.Duration {
	digest := sha256.Sum256(fmt.Appendf(nil, "%s:%d", id, attempt))
	sample := uint16(digest[0])<<8 | uint16(digest[1])
	return delay/2 + time.Duration(uint64(delay/2)*uint64(sample)/uint64(^uint16(0)))
}

func (service *Service) sourceAttempt(id domain.DataTransferID) (*endpointState, bool) {
	service.mu.Lock()
	defer service.mu.Unlock()
	state := service.states[id]
	if state == nil || state.Role != nodeproto.DataTransferSource || transferTerminal(state.State) ||
		(state.State != domain.DataTransferStateTransferring && state.State != domain.DataTransferStateUncertain) {
		return nil, false
	}
	if service.expireIfNeededLocked(state) != nil {
		return nil, false
	}
	if err := service.transitionLocked(state, domain.DataTransferStateTransferring, ""); err != nil {
		return nil, false
	}
	return cloneState(state), true
}

func (service *Service) interruptSource(id domain.DataTransferID, code string) bool {
	service.mu.Lock()
	defer service.mu.Unlock()
	state := service.states[id]
	if state == nil || transferTerminal(state.State) {
		return false
	}
	return service.transitionLocked(state, domain.DataTransferStateUncertain, code) == nil
}

func sourceAttemptOutcome(err error) (domain.DataTransferState, string) {
	switch {
	case err == nil:
		return domain.DataTransferStateSucceeded, ""
	case errors.Is(err, errPeerAuthentication):
		return domain.DataTransferStateFailed, "peer_authentication_failed"
	case errors.Is(err, errPeerProtocol):
		return domain.DataTransferStateFailed, "peer_protocol_invalid"
	case errors.Is(err, errSourceUnreadable):
		return domain.DataTransferStateFailed, nodeproto.DataTransferSourceUnreadable
	case errors.Is(err, errSourceTruncated):
		return domain.DataTransferStateFailed, nodeproto.DataTransferSourceTruncated
	default:
		return "", ""
	}
}

func (service *Service) finishSourceAttempt(id domain.DataTransferID, outcome domain.DataTransferState, code string) bool {
	service.mu.Lock()
	defer service.mu.Unlock()
	state := service.states[id]
	if state == nil || transferTerminal(state.State) {
		return true
	}
	return service.finishLocked(state, outcome, code) == nil
}

// CompleteSource resolves the only ambiguous terminal boundary: the Manager
// may call it after the pinned destination reports durable success. A full
// source offset proves every chunk was acknowledged; destination verification
// remains the authoritative completion fact when the final ACK was lost.
func (service *Service) CompleteSource(reference nodeproto.DataTransferRef) (nodeproto.DataTransferStatus, error) {
	if reference.Validate() != nil {
		return nodeproto.DataTransferStatus{}, ErrConflict
	}
	service.mu.Lock()
	state := service.states[reference.TransferID]
	if state == nil || state.Identity.OperationID != reference.OperationID ||
		state.Role != nodeproto.DataTransferSource {
		service.mu.Unlock()
		return nodeproto.DataTransferStatus{}, ErrConflict
	}
	if state.State == domain.DataTransferStateSucceeded {
		status := statusOf(state)
		service.mu.Unlock()
		return status, nil
	}
	if state.CommittedOffset != state.Identity.Manifest.SizeBytes ||
		(state.State != domain.DataTransferStateTransferring &&
			state.State != domain.DataTransferStateUncertain &&
			state.State != domain.DataTransferStateVerifying &&
			state.State != domain.DataTransferStateFailed &&
			state.State != domain.DataTransferStateExpired) {
		service.mu.Unlock()
		return nodeproto.DataTransferStatus{}, ErrConflict
	}
	if err := service.finishLocked(state, domain.DataTransferStateSucceeded, ""); err != nil {
		service.mu.Unlock()
		return nodeproto.DataTransferStatus{}, err
	}
	status := statusOf(state)
	stop := service.sourceStop[reference.TransferID]
	service.mu.Unlock()
	if stop != nil {
		stop()
	}
	return status, nil
}

func (service *Service) runSource(parent context.Context, state *endpointState) error {
	deadline := service.now().Add(service.config.StreamTimeout)
	if state.Identity.ExpiresAt.Before(deadline) {
		deadline = state.Identity.ExpiresAt
	}
	ctx, cancel := context.WithDeadline(parent, deadline)
	defer cancel()
	certificate, err := tls.X509KeyPair(state.CertificatePEM, state.PrivateKeyPEM)
	if err != nil {
		return err
	}
	connection, err := service.dial(ctx, state.PeerAddress)
	if err != nil {
		return fmt.Errorf("connect DataTransfer peer: %w", err)
	}
	defer connection.Close()
	stopCancellation := context.AfterFunc(ctx, func() {
		_ = connection.SetDeadline(time.Now())
	})
	defer stopCancellation()
	tlsConnection := tls.Client(connection, &tls.Config{
		MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13,
		Certificates: []tls.Certificate{certificate}, ServerName: string(state.Identity.TransferID),
		InsecureSkipVerify: true, // Exact SPKI pinning below replaces PKI hostname validation.
		VerifyConnection: func(connection tls.ConnectionState) error {
			return verifyPeerFingerprint(connection.PeerCertificates, state.PeerFingerprint)
		},
	})
	if err := service.refreshPeerDeadline(tlsConnection, deadline); err != nil {
		return fmt.Errorf("bound DataTransfer connection: %w", err)
	}
	handshakeContext, cancelHandshake := context.WithTimeout(ctx, service.config.DialTimeout)
	if err := tlsConnection.HandshakeContext(handshakeContext); err != nil {
		cancelHandshake()
		return fmt.Errorf("handshake with DataTransfer peer: %w", err)
	}
	cancelHandshake()
	hello := transferHello{Protocol: transferProtocol, Identity: state.Identity,
		AuthorizationDigest: state.AuthorizationDigest}
	if err := service.refreshPeerDeadline(tlsConnection, deadline); err != nil {
		return err
	}
	if err := writeJSONFrame(tlsConnection, hello); err != nil {
		return err
	}
	var accepted transferAccept
	if err := service.refreshPeerDeadline(tlsConnection, deadline); err != nil {
		return err
	}
	if err := readJSONFrame(tlsConnection, &accepted); err != nil {
		return fmt.Errorf("read DataTransfer acceptance: %w", err)
	}
	if accepted.Protocol != transferProtocol ||
		accepted.TransferID != state.Identity.TransferID || accepted.Offset > state.Identity.Manifest.SizeBytes ||
		accepted.Offset < state.CommittedOffset ||
		uint64(accepted.Offset)%uint64(state.Identity.Manifest.ChunkSize) != 0 && accepted.Offset != state.Identity.Manifest.SizeBytes {
		return fmt.Errorf("%w: destination returned an invalid durable offset", errPeerProtocol)
	}
	file, err := service.resolver.OpenDataTransferSource(ctx, state.Object)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) ||
			errors.Is(err, provider.ErrInvalidTarget) || errors.Is(err, provider.ErrOwnershipConflict) {
			return errors.Join(errSourceUnreadable, err)
		}
		return err
	}
	defer file.Close()
	if _, err := file.Seek(int64(accepted.Offset), io.SeekStart); err != nil {
		return errors.Join(errSourceUnreadable, err)
	}
	buffer := make([]byte, state.Identity.Manifest.ChunkSize)
	offset := accepted.Offset
	sequence := uint64(offset) / uint64(state.Identity.Manifest.ChunkSize)
	for offset < state.Identity.Manifest.SizeBytes {
		remaining := uint64(state.Identity.Manifest.SizeBytes - offset)
		length := len(buffer)
		if uint64(length) > remaining {
			length = int(remaining)
		}
		if _, err := io.ReadFull(file, buffer[:length]); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return errors.Join(errSourceTruncated, err)
			}
			return errors.Join(errSourceUnreadable, err)
		}
		if err := service.refreshPeerDeadline(tlsConnection, deadline); err != nil {
			return err
		}
		if err := writeChunk(tlsConnection, sequence, offset, buffer[:length]); err != nil {
			return err
		}
		if err := service.refreshPeerDeadline(tlsConnection, deadline); err != nil {
			return err
		}
		next, err := readAck(tlsConnection)
		if err != nil {
			return fmt.Errorf("read DataTransfer chunk acknowledgement: %w", err)
		}
		if next != offset+domain.Bytes(length) {
			return fmt.Errorf("%w: destination acknowledged a different chunk offset", errPeerProtocol)
		}
		offset = next
		sequence++
		if err := service.commitOffset(state.Identity.TransferID, offset); err != nil {
			return err
		}
	}
	if err := service.refreshPeerDeadline(tlsConnection, deadline); err != nil {
		return err
	}
	if err := writeFinal(tlsConnection, sequence, offset, state.Identity.Manifest.Digest); err != nil {
		return err
	}
	if err := service.refreshPeerDeadline(tlsConnection, deadline); err != nil {
		return err
	}
	next, err := readAck(tlsConnection)
	if err != nil {
		return fmt.Errorf("read DataTransfer final acknowledgement: %w", err)
	}
	if next != state.Identity.Manifest.SizeBytes {
		return fmt.Errorf("%w: destination acknowledged a different final offset", errPeerProtocol)
	}
	return service.commitOffset(state.Identity.TransferID, next)
}
