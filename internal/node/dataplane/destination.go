package dataplane

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"syscall"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

func (service *Service) listenLocked(id domain.DataTransferID, state *endpointState) error {
	if service.listeners[id] != nil || state.Role != nodeproto.DataTransferDestination ||
		state.PeerFingerprint == "" || state.AuthorizationDigest == "" {
		return nil
	}
	certificate, err := tls.X509KeyPair(state.CertificatePEM, state.PrivateKeyPEM)
	if err != nil {
		return err
	}
	listener := service.reserved[id]
	if listener == nil {
		if err := service.reserveListenerLocked(id, state); err != nil {
			return err
		}
		listener = service.reserved[id]
	}
	delete(service.reserved, id)
	peerFingerprint := state.PeerFingerprint
	tlsListener := tls.NewListener(listener, &tls.Config{
		MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13,
		Certificates: []tls.Certificate{certificate}, ClientAuth: tls.RequireAnyClientCert,
		VerifyConnection: func(connection tls.ConnectionState) error {
			return verifyPeerFingerprint(connection.PeerCertificates, peerFingerprint)
		},
	})
	state.UpdatedAt = service.now().UTC()
	if err := service.saveLocked(state); err != nil {
		_ = tlsListener.Close()
		return err
	}
	service.listeners[id] = tlsListener
	if !service.launch(func() { service.acceptDestination(id, tlsListener) }) {
		delete(service.listeners, id)
		_ = tlsListener.Close()
		return ErrCapabilityMissing
	}
	return nil
}

func (service *Service) reserveListenerLocked(id domain.DataTransferID, state *endpointState) error {
	if service.reserved[id] != nil || service.listeners[id] != nil {
		return nil
	}
	listen := func(port uint16) (net.Listener, error) {
		return net.Listen("tcp", net.JoinHostPort(service.config.ListenHost, fmt.Sprint(port)))
	}
	if state.ListenerPort != 0 {
		listener, err := listen(state.ListenerPort)
		if err != nil {
			return fmt.Errorf("restore DataTransfer listener port %d: %w", state.ListenerPort, err)
		}
		service.reserved[id] = listener
		return nil
	}
	for candidate := uint32(service.config.FirstPort); candidate <= uint32(service.config.LastPort); candidate++ {
		listener, err := listen(uint16(candidate))
		if err != nil {
			if errors.Is(err, syscall.EADDRINUSE) {
				continue
			}
			return fmt.Errorf("listen DataTransfer port %d: %w", candidate, err)
		}
		state.ListenerPort = uint16(candidate)
		state.UpdatedAt = service.now().UTC()
		service.reserved[id] = listener
		return nil
	}
	return fmt.Errorf("DataTransfer listener range is exhausted")
}

func (service *Service) acceptDestination(id domain.DataTransferID, listener net.Listener) {
	var acceptDelay time.Duration
	for {
		connection, err := listener.Accept()
		if err != nil {
			service.mu.Lock()
			runtimeContext := service.ctx
			active := service.listeners[id] == listener && runtimeContext != nil && runtimeContext.Err() == nil
			service.mu.Unlock()
			if active && retryableAcceptError(err) {
				if acceptDelay == 0 {
					acceptDelay = acceptRetryMinimum
				} else {
					acceptDelay = min(acceptDelay*2, acceptRetryMaximum)
				}
				timer := time.NewTimer(acceptDelay)
				select {
				case <-runtimeContext.Done():
					timer.Stop()
				case <-timer.C:
					continue
				}
			}
			service.destinationListenerStopped(id, listener)
			return
		}
		acceptDelay = 0
		service.mu.Lock()
		if service.running[id] {
			service.mu.Unlock()
			_ = connection.Close()
			continue
		}
		service.running[id] = true
		service.mu.Unlock()
		if service.launch(func() {
			service.handleDestination(id, connection)
			service.mu.Lock()
			delete(service.running, id)
			service.mu.Unlock()
		}) {
			continue
		}
		service.mu.Lock()
		delete(service.running, id)
		service.mu.Unlock()
		_ = connection.Close()
		return
	}
}

func retryableAcceptError(err error) bool {
	for _, target := range []error{
		syscall.EINTR, syscall.EAGAIN, syscall.ECONNABORTED,
		syscall.EMFILE, syscall.ENFILE, syscall.ENOBUFS, syscall.ENOMEM,
		syscall.ENETDOWN, syscall.EPROTO, syscall.ENOPROTOOPT, syscall.EHOSTDOWN,
		syscall.ENONET, syscall.EHOSTUNREACH, syscall.EOPNOTSUPP, syscall.ENETUNREACH,
	} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

func (service *Service) destinationListenerStopped(id domain.DataTransferID, listener net.Listener) {
	service.mu.Lock()
	defer service.mu.Unlock()
	if service.listeners[id] != listener {
		return
	}
	delete(service.listeners, id)
	_ = listener.Close()
	state := service.states[id]
	if state == nil || transferTerminal(state.State) || service.ctx == nil || service.ctx.Err() != nil {
		return
	}
	_ = service.transitionLocked(state, domain.DataTransferStateUncertain, "listener_unavailable")
}

func (service *Service) handleDestination(id domain.DataTransferID, connection net.Conn) {
	defer connection.Close()
	service.mu.Lock()
	state := service.states[id]
	runtimeContext := service.ctx
	if state == nil || runtimeContext == nil || transferTerminal(state.State) ||
		!state.Identity.ExpiresAt.After(service.now().UTC()) {
		service.mu.Unlock()
		return
	}
	copyState := cloneState(state)
	service.mu.Unlock()
	deadline := service.now().Add(service.config.StreamTimeout)
	if copyState.Identity.ExpiresAt.Before(deadline) {
		deadline = copyState.Identity.ExpiresAt
	}
	ctx, cancel := context.WithDeadline(runtimeContext, deadline)
	defer cancel()
	if err := service.refreshPeerDeadline(connection, deadline); err != nil {
		return
	}
	stopCancellation := context.AfterFunc(ctx, func() {
		_ = connection.SetDeadline(time.Now())
	})
	defer stopCancellation()
	if tlsConnection, ok := connection.(*tls.Conn); ok {
		handshakeContext, cancelHandshake := context.WithTimeout(ctx, service.config.DialTimeout)
		if err := service.refreshPeerDeadline(tlsConnection, deadline); err != nil {
			cancelHandshake()
			return
		}
		if err := tlsConnection.HandshakeContext(handshakeContext); err != nil {
			cancelHandshake()
			return
		}
		cancelHandshake()
	}
	var hello transferHello
	if err := service.refreshPeerDeadline(connection, deadline); err != nil {
		return
	}
	if err := readJSONFrame(connection, &hello); err != nil || hello.Protocol != transferProtocol ||
		!sameIdentity(hello.Identity, copyState.Identity) ||
		hello.AuthorizationDigest != copyState.AuthorizationDigest {
		return
	}
	service.mu.Lock()
	state = service.states[id]
	if state == nil || transferTerminal(state.State) ||
		!sameIdentity(state.Identity, copyState.Identity) ||
		state.AuthorizationDigest != copyState.AuthorizationDigest {
		service.mu.Unlock()
		return
	}
	if err := service.transitionLocked(state, domain.DataTransferStateTransferring, ""); err != nil {
		service.mu.Unlock()
		return
	}
	copyState = cloneState(state)
	service.mu.Unlock()
	defer service.interruptDestination(id)
	if err := service.refreshPeerDeadline(connection, deadline); err != nil {
		return
	}
	if err := writeJSONFrame(connection, transferAccept{Protocol: transferProtocol,
		TransferID: id, Offset: copyState.CommittedOffset}); err != nil {
		return
	}
	file, err := service.resolver.OpenDataTransferDestination(ctx, copyState.Object)
	if err != nil {
		return
	}
	defer file.Close()
	expectedSequence := uint64(copyState.CommittedOffset) / uint64(copyState.Identity.Manifest.ChunkSize)
	for {
		if err := service.refreshPeerDeadline(connection, deadline); err != nil {
			return
		}
		chunk, final, err := readChunk(connection, copyState.Identity.Manifest.ChunkSize)
		if err != nil {
			return
		}
		service.mu.Lock()
		current := service.states[id]
		if current == nil || transferTerminal(current.State) {
			service.mu.Unlock()
			return
		}
		offset := current.CommittedOffset
		service.mu.Unlock()
		if chunk.Sequence != expectedSequence {
			service.failDestination(id, "chunk_sequence_invalid")
			return
		}
		if final != "" {
			if chunk.Offset != copyState.Identity.Manifest.SizeBytes || offset != chunk.Offset ||
				final != copyState.Identity.Manifest.Digest {
				service.failDestination(id, "manifest_mismatch")
				return
			}
			if err := service.setVerifying(id); err != nil {
				return
			}
			if err := file.Sync(); err != nil {
				service.failDestination(id, "destination_sync_failed")
				return
			}
			valid, verifyErr := verifyFile(ctx, file, copyState.Identity.Manifest)
			if verifyErr != nil || !valid {
				if verifyErr == nil || ctx.Err() == nil {
					service.failDestination(id, "digest_mismatch")
				}
				return
			}
			if err := service.resolver.FinalizeDataTransferDestination(ctx, copyState.Object,
				copyState.Identity.Manifest); err != nil {
				if ctx.Err() == nil {
					service.failDestination(id, "digest_mismatch")
				}
				return
			}
			service.mu.Lock()
			if current := service.states[id]; current != nil {
				if err := service.finishLocked(current, domain.DataTransferStateSucceeded, ""); err != nil {
					service.mu.Unlock()
					return
				}
			}
			service.mu.Unlock()
			if err := service.refreshPeerDeadline(connection, deadline); err != nil {
				return
			}
			_ = writeAck(connection, chunk.Offset)
			return
		}
		if chunk.Offset != offset || len(chunk.Payload) == 0 ||
			chunk.Offset+domain.Bytes(len(chunk.Payload)) > copyState.Identity.Manifest.SizeBytes {
			service.failDestination(id, "chunk_sequence_invalid")
			return
		}
		if _, err := file.WriteAt(chunk.Payload, int64(chunk.Offset)); err != nil || file.Sync() != nil {
			service.failDestination(id, "destination_write_failed")
			return
		}
		next := chunk.Offset + domain.Bytes(len(chunk.Payload))
		if err := service.commitOffset(id, next); err != nil {
			return
		}
		if err := service.refreshPeerDeadline(connection, deadline); err != nil || writeAck(connection, next) != nil {
			return
		}
		expectedSequence++
	}
}

func (service *Service) interruptDestination(id domain.DataTransferID) {
	service.mu.Lock()
	defer service.mu.Unlock()
	state := service.states[id]
	if state == nil || transferTerminal(state.State) {
		return
	}
	_ = service.transitionLocked(state, domain.DataTransferStateUncertain, "transfer_interrupted")
}

func (service *Service) setVerifying(id domain.DataTransferID) error {
	service.mu.Lock()
	defer service.mu.Unlock()
	if state := service.states[id]; state != nil && !transferTerminal(state.State) {
		return service.transitionLocked(state, domain.DataTransferStateVerifying, "")
	}
	return ErrConflict
}

func (service *Service) failDestination(id domain.DataTransferID, code string) {
	service.mu.Lock()
	defer service.mu.Unlock()
	if state := service.states[id]; state != nil && !transferTerminal(state.State) {
		_ = service.finishLocked(state, domain.DataTransferStateFailed, code)
	}
}

func destinationCanListen(state domain.DataTransferState) bool {
	switch state {
	case domain.DataTransferStateAuthorized, domain.DataTransferStateTransferring,
		domain.DataTransferStateUncertain, domain.DataTransferStateVerifying:
		return true
	default:
		return false
	}
}
