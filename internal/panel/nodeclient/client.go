// Package nodeclient implements the Manager side of the fixed Node RPC over
// authenticated Node-initiated gRPC lanes.
package nodeclient

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodecontrol"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const hostInitializationTimeout = 30 * time.Minute

// Repository supplies pinned Host trust and the current single-controller
// identity. Lease bearer tokens are deliberately absent from this interface.
type Repository interface {
	GetHost(context.Context, domain.HostID) (domain.Host, error)
	RecordControllerLease(context.Context, domain.ControllerLease) error
	InstanceID() string
	ControllerEpoch() uint64
}

type Connections interface {
	Open(context.Context, domain.HostID, nodecontrol.Lane) (net.Conn, error)
	Wait(context.Context, domain.HostID, string) error
	WaitIdentity(context.Context, domain.HostID, string, string) error
	Disconnect(domain.HostID)
}

// RPCObserver receives one observation for each unary wire attempt. It must
// not retain request or response data.
type RPCObserver interface {
	ObserveNodeRPC(nodeproto.Method, time.Duration, error)
}

// Config sets bounded request behavior; connection ownership and mTLS policy
// remain fixed in nodecontrol.Registry.
type Config struct {
	CallTimeout    time.Duration
	StreamTimeout  time.Duration
	LeaseTTL       time.Duration
	RenewBefore    time.Duration
	OnLeaseFailure func(domain.HostID, error)
	Observer       RPCObserver
}

// RemoteError is a bounded Node protocol error safe for control-flow checks.
type RemoteError struct {
	Method    nodeproto.Method
	Code      string
	Message   string
	Retryable bool
	Details   map[string]string
}

func (err *RemoteError) Error() string {
	if err.Method != "" {
		return "Node RPC " + string(err.Method) + " " + err.Code + ": " + err.Message
	}
	return "Node RPC " + err.Code + ": " + err.Message
}

func newRemoteError(method nodeproto.Method, failure *nodeproto.Error) error {
	return &RemoteError{
		Method: method, Code: failure.Code, Message: failure.Message, Retryable: failure.Retryable,
		Details: maps.Clone(failure.Details),
	}
}

// FailureLayer identifies the failed control-channel boundary without
// exposing raw transport or remote diagnostics.
type FailureLayer string

const (
	FailureConnection FailureLayer = "connection"
	FailureIdentity   FailureLayer = "identity"
	FailureDaemon     FailureLayer = "daemon"
	FailureProtocol   FailureLayer = "protocol"
)

// TransportError is a stable, redacted Node connectivity classification.
type TransportError struct {
	Layer FailureLayer
	err   error
}

func (err *TransportError) Error() string { return "Node control " + string(err.Layer) + " failed" }
func (err *TransportError) Unwrap() error { return err.err }

// IsUnavailable reports ordinary connection/Daemon reachability failures.
// Identity and protocol failures require security or software-integrity work.
func IsUnavailable(err error) bool {
	var transport *TransportError
	if !errors.As(err, &transport) {
		return false
	}
	switch transport.Layer {
	case FailureConnection, FailureDaemon:
		return true
	default:
		return false
	}
}

// Client opens logical channels on current Node-created gRPC lanes.
type Client struct {
	repository Repository
	registry   Connections
	config     Config
	now        func() time.Time

	mu     sync.Mutex
	leases map[domain.HostID]*hostLease
}

type hostLease struct {
	mu sync.Mutex

	id         string
	token      string
	expiresAt  time.Time
	instanceID string
	epoch      uint64
}

// New constructs a client with explicit lease and deadline bounds.
func New(repository Repository, registry Connections, config Config) (*Client, error) {
	if repository == nil || repository.InstanceID() == "" || repository.ControllerEpoch() == 0 ||
		registry == nil ||
		config.CallTimeout < time.Second || config.CallTimeout > 5*time.Minute ||
		config.StreamTimeout < time.Minute || config.StreamTimeout > 30*time.Minute ||
		config.LeaseTTL < 30*time.Second || config.LeaseTTL > 5*time.Minute ||
		config.RenewBefore < 5*time.Second || config.RenewBefore >= config.LeaseTTL {
		return nil, fmt.Errorf("Node client configuration is invalid")
	}
	return &Client{repository: repository, registry: registry, config: config, now: time.Now, leases: make(map[domain.HostID]*hostLease)}, nil
}

// Call performs one registered unary RPC and strictly decodes its result.
func (client *Client) Call(ctx context.Context, hostID domain.HostID, protocol nodeproto.Protocol, method nodeproto.Method, operationID domain.OperationID, request any, response any) error {
	return client.call(ctx, hostID, protocol, method, operationID, request, response,
		client.config.CallTimeout)
}

// ActivateRelease uses the candidate probe deadline instead of the ordinary
// short unary deadline.
func (client *Client) ActivateRelease(ctx context.Context, hostID domain.HostID,
	operationID domain.OperationID, request nodeproto.ReleaseActivateRequest,
	timeout time.Duration) (nodeproto.ReleaseActionResponse, error) {
	var response nodeproto.ReleaseActionResponse
	if timeout < 10*time.Second || timeout > 5*time.Minute {
		return response, fmt.Errorf("Node release activation timeout is invalid")
	}
	err := client.call(ctx, hostID, nodeproto.ProtocolMaintenanceV1, nodeproto.MethodReleaseActivate,
		operationID, request, &response, timeout)
	return response, err
}

// RollbackRelease closes or restores one exact local release transaction.
func (client *Client) RollbackRelease(ctx context.Context, hostID domain.HostID,
	operationID domain.OperationID, request nodeproto.ReleaseRollbackRequest,
	timeout time.Duration) (nodeproto.ReleaseActionResponse, error) {
	var response nodeproto.ReleaseActionResponse
	if timeout < 10*time.Second || timeout > 5*time.Minute {
		return response, fmt.Errorf("Node release rollback timeout is invalid")
	}
	err := client.call(ctx, hostID, nodeproto.ProtocolMaintenanceV1, nodeproto.MethodReleaseRollback,
		operationID, request, &response, timeout)
	return response, err
}

// CallLiveMigration performs one long-running libvirt protocol phase. Only
// the fixed live-migration methods may use the session deadline; ordinary
// unary RPCs retain the short configured timeout.
func (client *Client) CallLiveMigration(ctx context.Context, hostID domain.HostID,
	method nodeproto.Method, operationID domain.OperationID, expiresAt time.Time,
	request, response any) error {
	switch method {
	case nodeproto.MethodLiveMigrationSourceBegin,
		nodeproto.MethodLiveMigrationDestinationPrepare,
		nodeproto.MethodLiveMigrationSourcePerform,
		nodeproto.MethodLiveMigrationDestinationFinish,
		nodeproto.MethodLiveMigrationSourceConfirm,
		nodeproto.MethodLiveMigrationDestinationResume:
	default:
		return fmt.Errorf("Node method is not a live migration phase")
	}
	remaining := time.Until(expiresAt)
	if remaining <= 0 || remaining > 6*time.Hour {
		return fmt.Errorf("Live migration session deadline is invalid")
	}
	return client.call(ctx, hostID, nodeproto.ProtocolBusinessV1, method,
		operationID, request, response, remaining)
}

func (client *Client) call(ctx context.Context, hostID domain.HostID,
	protocol nodeproto.Protocol, method nodeproto.Method, operationID domain.OperationID,
	request, response any, timeout time.Duration) error {
	spec, exists := nodeproto.LookupMethod(protocol, method)
	if !exists || spec.Stream != nodeproto.StreamNone {
		return fmt.Errorf("Node method is not a registered unary RPC")
	}
	host, err := client.repository.GetHost(ctx, hostID)
	if err != nil {
		return err
	}
	if err := usableHost(host, protocol, method); err != nil {
		return err
	}
	payload, err := json.Marshal(request)
	if err != nil || len(payload) > int(spec.MaximumPayload) {
		return fmt.Errorf("encode bounded Node request")
	}
	leaseID, leaseToken := "", ""
	if spec.Privileged {
		leaseID, leaseToken, err = client.ensureLease(ctx, host)
		if err != nil {
			return err
		}
	}
	result, err := client.callRawWithin(ctx, host, protocol, method, operationID,
		payload, leaseID, leaseToken, timeout)
	var remote *RemoteError
	if spec.Privileged && errors.As(err, &remote) && remote.Code == "controller_lease_invalid" {
		client.invalidateLease(host.ID, leaseID)
		leaseID, leaseToken, err = client.ensureLease(ctx, host)
		if err == nil {
			result, err = client.callRawWithin(ctx, host, protocol, method, operationID,
				payload, leaseID, leaseToken, timeout)
		}
	}
	if spec.Privileged && errors.As(err, &remote) && remote.Code == "controller_lease_invalid" && client.config.OnLeaseFailure != nil {
		client.config.OnLeaseFailure(host.ID, err)
	}
	if err != nil {
		return err
	}
	if response == nil {
		if len(result) != 0 && !bytes.Equal(result, []byte("null")) && !bytes.Equal(result, []byte("{}")) {
			return fmt.Errorf("Node returned an unexpected response body")
		}
		return nil
	}
	if err := strictDecode(result, response); err != nil {
		return &TransportError{Layer: FailureProtocol, err: err}
	}
	return nil
}

// VerifyHostIdentity waits for the exact installation to establish mTLS and
// then proves its durable Node identity through the control lane.
func (client *Client) VerifyHostIdentity(ctx context.Context, hostID domain.HostID,
	request nodeproto.HelloRequest) (nodeproto.HelloResponse, error) {
	var response nodeproto.HelloResponse
	if request.ExpectedInstallationID == "" ||
		request.ExpectedProfile.ProviderKind() == "" || request.BusinessProtocol != nodeproto.ProtocolBusinessV1 {
		return response, fmt.Errorf("Host control identity verification is invalid")
	}
	if err := client.registry.Wait(ctx, hostID, request.ExpectedInstallationID); err != nil {
		return response, &TransportError{Layer: FailureConnection, err: err}
	}
	host, err := client.repository.GetHost(ctx, hostID)
	if err != nil {
		return response, err
	}
	if err := usableHost(host, nodeproto.ProtocolMaintenanceV1, nodeproto.MethodHello); err != nil {
		return response, err
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return response, fmt.Errorf("encode Host identity verification")
	}
	result, err := client.callRaw(ctx, host, nodeproto.ProtocolMaintenanceV1,
		nodeproto.MethodHello, "", payload, "", "")
	if err != nil {
		return response, err
	}
	if err := strictDecode(result, &response); err != nil {
		return response, &TransportError{Layer: FailureProtocol, err: err}
	}
	if response.Validate() != nil || response.InstallationID != request.ExpectedInstallationID ||
		response.Profile != request.ExpectedProfile || response.BusinessProtocol != request.BusinessProtocol {
		return nodeproto.HelloResponse{}, &TransportError{Layer: FailureIdentity, err: errors.New("control certificate reached a different Node installation")}
	}
	return response, nil
}

// WaitHostControl waits for the exact installed Node to reconnect without
// opening an RPC. Release rollback uses it after the ordinary Panel has stopped.
func (client *Client) WaitHostControl(ctx context.Context, hostID domain.HostID, installationID string) error {
	if err := client.registry.Wait(ctx, hostID, installationID); err != nil {
		return &TransportError{Layer: FailureConnection, err: err}
	}
	return nil
}

// InitializeHost asks the authenticated Node to prepare its fixed local
// profile after the control channel is established.
func (client *Client) InitializeHost(ctx context.Context, hostID domain.HostID) error {
	var response nodeproto.HostInitializeResponse
	if err := client.call(ctx, hostID, nodeproto.ProtocolMaintenanceV1,
		nodeproto.MethodHostInitialize, "", nodeproto.EmptyRequest{}, &response,
		hostInitializationTimeout); err != nil {
		return err
	}
	return response.Validate()
}

// WaitIdentity proves that an exact pending certificate, not merely the same
// installation using its old active identity, established the control lane.
func (client *Client) WaitIdentity(ctx context.Context, hostID domain.HostID,
	installationID, fingerprint string) error {
	if err := client.registry.WaitIdentity(ctx, hostID, installationID, fingerprint); err != nil {
		return &TransportError{Layer: FailureConnection, err: err}
	}
	return nil
}

// Disconnect invalidates every live lane and cached controller lease for a
// Host. Enrollment uses it after replacing a pending client certificate.
func (client *Client) Disconnect(hostID domain.HostID) {
	client.registry.Disconnect(hostID)
	client.mu.Lock()
	delete(client.leases, hostID)
	client.mu.Unlock()
}

func (client *Client) invalidateLease(hostID domain.HostID, leaseID string) {
	lease := client.hostLease(hostID)
	lease.mu.Lock()
	defer lease.mu.Unlock()
	if lease.id == leaseID {
		lease.id, lease.token, lease.expiresAt = "", "", time.Time{}
	}
}

// EnsureControllerLease acquires or renews the exact Host lease and returns
// only its non-secret expiry. It is used by startup readiness before writes
// are enabled.
func (client *Client) EnsureControllerLease(ctx context.Context, hostID domain.HostID) (time.Time, error) {
	host, err := client.repository.GetHost(ctx, hostID)
	if err != nil {
		return time.Time{}, err
	}
	if err := usableHost(host, nodeproto.ProtocolBusinessV1, nodeproto.MethodLeaseAcquire); err != nil {
		return time.Time{}, err
	}
	_, _, err = client.updateLease(ctx, host, true)
	if err != nil {
		return time.Time{}, err
	}
	lease := client.hostLease(hostID)
	lease.mu.Lock()
	defer lease.mu.Unlock()
	return lease.expiresAt, nil
}

func usableHost(host domain.Host, protocol nodeproto.Protocol, method nodeproto.Method) error {
	if host.ID <= 0 || host.Profile.ProviderKind() == "" {
		return fmt.Errorf("Host control identity is incomplete")
	}
	if protocol == nodeproto.ProtocolBusinessV1 && method != nodeproto.MethodLeaseAcquire &&
		method != nodeproto.MethodLeaseRenew && method != nodeproto.MethodProviderProbe &&
		(host.Lifecycle != domain.HostLifecycleEnrolled || host.InstallationID == "") {
		return fmt.Errorf("Host is not enabled for business RPC")
	}
	return nil
}

func (client *Client) ensureLease(ctx context.Context, host domain.Host) (string, string, error) {
	id, token, err := client.updateLease(ctx, host, false)
	if err != nil && client.config.OnLeaseFailure != nil {
		client.config.OnLeaseFailure(host.ID, err)
	}
	return id, token, err
}

// updateLease uses the cache for ordinary calls. The monitor forces a renewal
// so one successful pass proves the exact Host is reachable now; a cached
// expiry is an authorization fact, not a connectivity fact.
func (client *Client) updateLease(ctx context.Context, host domain.Host, forceRenew bool) (string, string, error) {
	lease := client.hostLease(host.ID)
	lease.mu.Lock()
	defer lease.mu.Unlock()
	instanceID := client.repository.InstanceID()
	epoch := client.repository.ControllerEpoch()
	if lease.instanceID != instanceID || lease.epoch != epoch {
		lease.id, lease.token, lease.expiresAt = "", "", time.Time{}
		lease.instanceID, lease.epoch = instanceID, epoch
	}
	now := client.now().UTC()
	if !forceRenew && lease.id != "" && now.Add(client.config.RenewBefore).Before(lease.expiresAt) {
		return lease.id, lease.token, nil
	}
	var response nodeproto.LeaseResponse
	if lease.id == "" || !now.Before(lease.expiresAt) {
		err := client.callJSON(ctx, host, nodeproto.ProtocolBusinessV1, nodeproto.MethodLeaseAcquire, "",
			nodeproto.LeaseAcquireRequest{
				PanelInstanceID: instanceID, ControllerEpoch: epoch, RequestedTTL: client.config.LeaseTTL,
			}, &response)
		if err != nil {
			return "", "", err
		}
	} else {
		err := client.callJSON(ctx, host, nodeproto.ProtocolBusinessV1, nodeproto.MethodLeaseRenew, "",
			nodeproto.LeaseRenewRequest{
				LeaseID: lease.id, LeaseToken: lease.token, PanelInstanceID: instanceID,
				ControllerEpoch: epoch, RequestedTTL: client.config.LeaseTTL,
			}, &response)
		if err != nil {
			return "", "", err
		}
	}
	if response.LeaseID == "" || response.Token == "" || !response.ExpiresAt.After(now) {
		return "", "", fmt.Errorf("Node returned an invalid controller lease")
	}
	if err := client.repository.RecordControllerLease(ctx, domain.ControllerLease{
		HostID: host.ID, InstallationID: host.InstallationID,
		PanelInstanceID: instanceID, ControllerEpoch: epoch, LeaseID: response.LeaseID,
		IssuedAt: now, ExpiresAt: response.ExpiresAt.UTC(), LastVerifiedAt: now,
	}); err != nil {
		return "", "", fmt.Errorf("record controller lease: %w", err)
	}
	lease.id, lease.token, lease.expiresAt = response.LeaseID, response.Token, response.ExpiresAt.UTC()
	return lease.id, lease.token, nil
}

func (client *Client) hostLease(hostID domain.HostID) *hostLease {
	client.mu.Lock()
	defer client.mu.Unlock()
	lease := client.leases[hostID]
	if lease == nil {
		lease = &hostLease{}
		client.leases[hostID] = lease
	}
	return lease
}

func (client *Client) callJSON(ctx context.Context, host domain.Host, protocol nodeproto.Protocol, method nodeproto.Method, operationID domain.OperationID, request, response any) error {
	payload, err := json.Marshal(request)
	if err != nil {
		return fmt.Errorf("encode Node request")
	}
	result, err := client.callRaw(ctx, host, protocol, method, operationID, payload, "", "")
	if err != nil {
		return err
	}
	if err := strictDecode(result, response); err != nil {
		return fmt.Errorf("decode Node response: %w", err)
	}
	return nil
}

func (client *Client) callRaw(parent context.Context, host domain.Host, protocol nodeproto.Protocol, method nodeproto.Method, operationID domain.OperationID, payload []byte, leaseID, leaseToken string) ([]byte, error) {
	return client.callRawWithin(parent, host, protocol, method, operationID, payload,
		leaseID, leaseToken, client.config.CallTimeout)
}

func (client *Client) callRawWithin(parent context.Context, host domain.Host,
	protocol nodeproto.Protocol, method nodeproto.Method, operationID domain.OperationID,
	payload []byte, leaseID, leaseToken string, maximum time.Duration) (result []byte, returnErr error) {
	started := time.Now()
	if client.config.Observer != nil {
		defer func() {
			client.config.Observer.ObserveNodeRPC(method, time.Since(started), returnErr)
		}()
	}
	ctx, cancel := callContext(parent, maximum)
	defer cancel()
	deadline, _ := ctx.Deadline()
	requestID, err := randomRequestID()
	if err != nil {
		return nil, err
	}
	frame := nodeproto.Frame{Header: nodeproto.Header{
		Protocol: protocol, Kind: nodeproto.FrameUnaryRequest, RequestID: requestID,
		OperationID: string(operationID), Method: method, Deadline: deadline.UTC(),
		LeaseID: leaseID, LeaseToken: leaseToken,
	}, Payload: payload}
	if err := frame.Validate(); err != nil {
		return nil, fmt.Errorf("invalid Node request frame: %w", err)
	}
	response, err := client.exchange(ctx, host, frame)
	if err != nil {
		return nil, err
	}
	if !sameResponseIdentity(response, frame) {
		return nil, &TransportError{Layer: FailureProtocol, err: errors.New("response identity mismatch")}
	}
	if response.Header.Error != nil {
		return nil, newRemoteError(method, response.Header.Error)
	}
	return response.Payload, nil
}

func (client *Client) exchange(ctx context.Context, host domain.Host, request nodeproto.Frame) (nodeproto.Frame, error) {
	transport, err := client.openRPC(ctx, host, nodecontrol.LaneControl)
	if err != nil {
		return nodeproto.Frame{}, err
	}
	defer transport.Close()
	if err := nodeproto.WriteFrame(transport.connection, request); err != nil {
		return nodeproto.Frame{}, &TransportError{Layer: FailureDaemon, err: contextOr(ctx, err)}
	}
	response, err := nodeproto.ReadFrame(transport.connection)
	if err != nil {
		return nodeproto.Frame{}, &TransportError{Layer: FailureDaemon, err: contextOr(ctx, err)}
	}
	if err := transport.waitEOF(); err != nil {
		return nodeproto.Frame{}, &TransportError{Layer: FailureConnection, err: contextOr(ctx, err)}
	}
	return response, nil
}

type rpcTransport struct {
	connection net.Conn
	done       chan struct{}
	once       sync.Once
}

func (transport *rpcTransport) Close() {
	transport.once.Do(func() {
		close(transport.done)
		_ = transport.connection.Close()
	})
}

func (transport *rpcTransport) waitEOF() error {
	var trailing [1]byte
	_, err := transport.connection.Read(trailing[:])
	if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
		return nil
	}
	if err == nil {
		return fmt.Errorf("Node logical channel returned trailing bytes")
	}
	return err
}

func (client *Client) openRPC(ctx context.Context, host domain.Host, lane nodecontrol.Lane) (*rpcTransport, error) {
	connection, err := client.registry.Open(ctx, host.ID, lane)
	if err != nil {
		return nil, &TransportError{Layer: FailureConnection, err: err}
	}
	_ = connection.SetDeadline(deadlineOf(ctx))
	transport := &rpcTransport{
		connection: connection, done: make(chan struct{}),
	}
	go func() {
		select {
		case <-ctx.Done():
			transport.Close()
		case <-transport.done:
		}
	}()
	return transport, nil
}

func sameResponseIdentity(response, request nodeproto.Frame) bool {
	return response.Header.Kind == nodeproto.FrameUnaryResponse &&
		response.Header.Protocol == request.Header.Protocol && response.Header.Method == request.Header.Method &&
		response.Header.RequestID == request.Header.RequestID &&
		response.Header.OperationID == request.Header.OperationID && response.Header.Deadline.Equal(request.Header.Deadline)
}

func sameStreamIdentity(response, request nodeproto.Frame) bool {
	return response.Header.Protocol == request.Header.Protocol && response.Header.Method == request.Header.Method &&
		response.Header.RequestID == request.Header.RequestID && response.Header.OperationID == request.Header.OperationID &&
		response.Header.StreamID == request.Header.StreamID && response.Header.Deadline.Equal(request.Header.Deadline)
}

func callContext(parent context.Context, maximum time.Duration) (context.Context, context.CancelFunc) {
	if deadline, ok := parent.Deadline(); ok && time.Until(deadline) <= maximum {
		return context.WithCancel(parent)
	}
	return context.WithTimeout(parent, maximum)
}

func deadlineOf(ctx context.Context) time.Time {
	deadline, _ := ctx.Deadline()
	return deadline
}

func contextOr(ctx context.Context, err error) error {
	if contextErr := ctx.Err(); contextErr != nil {
		return contextErr
	}
	return err
}

func randomRequestID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", fmt.Errorf("generate Node request ID: %w", err)
	}
	return "request_" + hex.EncodeToString(value[:]), nil
}

func strictDecode(payload []byte, output any) error {
	if output == nil {
		return errors.New("response output is nil")
	}
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(output); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return fmt.Errorf("response contains trailing JSON")
	}
	return nil
}
