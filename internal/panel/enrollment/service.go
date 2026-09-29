// Package enrollment owns SSH bootstrap and the outbound-only manual fallback.
package enrollment

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/controltls"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/nodeclient"
	"github.com/Ithildur/virtoka/internal/panel/store"
	releasepkg "github.com/Ithildur/virtoka/internal/release"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

const (
	bootstrapUser   = "root"
	maintenanceUser = "virtoka-node"
	stagingRoot     = "/var/lib/virtoka-node/bootstrap"

	sensitiveDiagnosticName = `(?:password|passwd|passphrase|token|secret(?:[_-]?(?:access[_-]?)?key)?|api[_-]?key|access[_-]?key|client[_-]?secret|private[_-]?key|authorization|cookie|credential)`
)

var (
	errHostKeyCaptured = errors.New("SSH host key captured for confirmation")

	privateKeyDiagnostic    = regexp.MustCompile(`(?s)-----BEGIN [^-\r\n]*PRIVATE KEY-----.*?(?:-----END [^-\r\n]*PRIVATE KEY-----|\z)`)
	headerDiagnostic        = regexp.MustCompile(`(?i)(\b(?:authorization|cookie|set-cookie)\s*:\s*)[^\r\n]*`)
	bearerDiagnostic        = regexp.MustCompile(`(?i)(\bBearer\s+)[A-Za-z0-9._~+/=-]+`)
	flagDiagnostic          = regexp.MustCompile(`(?im)(--` + sensitiveDiagnosticName + `(?:=|\s+))(?:"[^"\r\n]*(?:"|$)|'[^'\r\n]*(?:'|$)|[^\s,;]+)`)
	fieldDiagnostic         = regexp.MustCompile(`(?im)(["']?` + sensitiveDiagnosticName + `["']?\s*[:=]\s*)(?:"[^"\r\n]*(?:"|$)|'[^'\r\n]*(?:'|$)|[^\s,;]+)`)
	urlCredentialDiagnostic = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)[^/\s@]+@`)
)

var (
	// ErrExperimentalSupportRequired means the detected target is supported only
	// after the administrator explicitly accepts the experimental contract.
	ErrExperimentalSupportRequired = errors.New("experimental ARM64 Native support requires explicit consent")
	// ErrNodeReenrollmentRequired means the target is already anchored to a
	// different Node release authority and cannot be silently taken over.
	ErrNodeReenrollmentRequired = errors.New("existing Node installation requires removal before enrollment")
	// ErrNodeStartFailed means the verified installer reached the service
	// activation boundary, but the installed Node did not become active.
	ErrNodeStartFailed = errors.New("installed Node service failed to start")
	// ErrNodeStateIncompatible means durable state from an existing installation
	// cannot be opened by the signed Node selected for enrollment.
	ErrNodeStateIncompatible = errors.New("existing durable Node state is incompatible")
	// ErrNodeReleaseIncompatible means the selected signed Node release reports
	// live Provider capabilities outside its own immutable capability contract.
	ErrNodeReleaseIncompatible = errors.New("Node release capability contract is incompatible")
	// ErrNodeInitializationFailed means the Node control channel is live, but
	// fixed local profile preparation did not complete.
	ErrNodeInitializationFailed = errors.New("Node Host initialization failed")
	// ErrSSHAuthenticationFailed means the target accepted its pinned Host key,
	// but rejected the one-call root credential used for bootstrap.
	ErrSSHAuthenticationFailed = errors.New("SSH authentication failed")
	// ErrSSHEndpointUnreachable means the configured SSH address and port did
	// not accept a TCP connection.
	ErrSSHEndpointUnreachable = errors.New("SSH endpoint is unreachable")
	// ErrSSHProtocolInvalid means the configured TCP endpoint did not complete
	// the SSH handshake required by the enrollment security contract.
	ErrSSHProtocolInvalid = errors.New("SSH protocol is unavailable")
	// ErrUnsupportedTarget means the profile and detected architecture are not a
	// product-supported enrollment target.
	ErrUnsupportedTarget = errors.New("Node profile is unsupported on the detected architecture")
)

type supportTier string

const (
	supportStable            supportTier = "stable"
	supportExperimentalARM64 supportTier = "experimental_arm64"
)

// BootstrapCredential is a one-call secret. Exactly one field is required.
// The Service copies and clears the selected bytes before returning.
type BootstrapCredential struct {
	Password   []byte
	PrivateKey []byte
}

// EnrollOptions contains non-secret administrator choices for one enrollment.
type EnrollOptions struct {
	AllowExperimentalARM64 bool
}

// AuditContext identifies the authenticated administrator responsible for one
// enrollment transition without carrying browser or SSH credential material.
type AuditContext struct {
	RequestID string
	Actor     domain.PrincipalRef
}

// Config fixes the trusted release root, network bounds and initial Host sync.
type Config struct {
	BundleRoot           string
	HTTPOrigin           string
	ProbeTimeout         time.Duration
	InstallTimeout       time.Duration
	ControlAuthority     *controltls.Authority
	ControlEndpoint      string
	ControlServerName    string
	ControlCACertificate []byte
	Logger               *slog.Logger
	RefreshHost          func(context.Context, domain.HostID, bool) error
}

// NodeClient is the exact authenticated Node surface required by enrollment
// and Host identity lifecycle orchestration.
type NodeClient interface {
	Call(context.Context, domain.HostID, nodeproto.Protocol, nodeproto.Method,
		domain.OperationID, any, any) error
	VerifyHostIdentity(context.Context, domain.HostID, nodeproto.HelloRequest) (nodeproto.HelloResponse, error)
	InitializeHost(context.Context, domain.HostID) error
	WaitIdentity(context.Context, domain.HostID, string, string) error
	Disconnect(domain.HostID)
}

// Service owns Host enrollment serialization for one Panel process.
type Service struct {
	store  *store.Platform
	config Config
	node   NodeClient
	logger *slog.Logger

	mu      sync.Mutex
	locks   map[domain.HostID]*sync.Mutex
	pairMu  sync.Mutex
	pairing *pairingSession
}

// New constructs the enrollment service without loading any bootstrap secret.
func New(platform *store.Platform, node NodeClient, config Config) (*Service, error) {
	if platform == nil || node == nil || config.RefreshHost == nil || !filepath.IsAbs(config.BundleRoot) ||
		config.ProbeTimeout < time.Second || config.ProbeTimeout > time.Minute ||
		config.InstallTimeout < time.Minute || config.InstallTimeout > 30*time.Minute ||
		config.ControlAuthority == nil || !safePanelOrigin(config.HTTPOrigin) || !safeControlEndpoint(config.ControlEndpoint) ||
		!safeControlName(config.ControlServerName) || len(config.ControlCACertificate) == 0 ||
		len(config.ControlCACertificate) > 1<<20 {
		return nil, fmt.Errorf("Host enrollment configuration is invalid")
	}
	if config.Logger == nil {
		config.Logger = slog.Default()
	}
	config.ControlCACertificate = bytes.Clone(config.ControlCACertificate)
	return &Service{store: platform, config: config, node: node, logger: config.Logger,
		locks: make(map[domain.HostID]*sync.Mutex)}, nil
}

// ProbeHostKey performs only the SSH key exchange and records the key for an
// administrator to compare out of band. No credential is accepted here.
func (service *Service) ProbeHostKey(ctx context.Context, hostID domain.HostID, audit AuditContext) (domain.Host, error) {
	if err := validateAudit(audit); err != nil {
		return domain.Host{}, err
	}
	lock := service.hostLock(hostID)
	lock.Lock()
	defer lock.Unlock()
	if service.pairingOpenFor(hostID) {
		return domain.Host{}, fmt.Errorf("%w: manual pairing is active for this Host", store.ErrConflict)
	}
	host, err := service.store.GetHost(ctx, hostID)
	if err != nil {
		return domain.Host{}, err
	}
	if host.Lifecycle != domain.HostLifecyclePending || host.InstallationID != "" ||
		(host.HostKeyState != domain.HostKeyUnprobed && host.HostKeyState != domain.HostKeyPendingConfirmation) {
		return domain.Host{}, fmt.Errorf("%w: Host is not awaiting its initial SSH key", store.ErrConflict)
	}
	if host.SSHAddress == "" || host.SSHPort == 0 {
		return domain.Host{}, fmt.Errorf("%w: Host has no SSH endpoint", store.ErrConflict)
	}
	probeContext, cancel := context.WithTimeout(ctx, service.config.ProbeTimeout)
	defer cancel()
	key, err := probeKey(probeContext, host.SSHAddress, host.SSHPort)
	if err != nil {
		return domain.Host{}, err
	}
	authorizedKey := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
	var recorded domain.Host
	err = service.store.Write(ctx, func(tx *store.PlatformTx) error {
		recorded, err = tx.RecordInitialHostKey(ctx, hostID, authorizedKey)
		if err != nil {
			return err
		}
		return appendAudit(ctx, tx, audit, "host.enrollment.host_key.probed", recorded)
	})
	return recorded, err
}

// ConfirmHostKey pins only the fingerprint that was displayed by ProbeHostKey.
func (service *Service) ConfirmHostKey(ctx context.Context, hostID domain.HostID, fingerprint string, audit AuditContext) (domain.Host, error) {
	if err := validateAudit(audit); err != nil {
		return domain.Host{}, err
	}
	lock := service.hostLock(hostID)
	lock.Lock()
	defer lock.Unlock()
	if service.pairingOpenFor(hostID) {
		return domain.Host{}, fmt.Errorf("%w: manual pairing is active for this Host", store.ErrConflict)
	}
	var confirmed domain.Host
	err := service.store.Write(ctx, func(tx *store.PlatformTx) error {
		var err error
		confirmed, err = tx.ConfirmInitialHostKey(ctx, hostID, fingerprint)
		if err != nil {
			return err
		}
		return appendAudit(ctx, tx, audit, "host.enrollment.host_key.confirmed", confirmed)
	})
	return confirmed, err
}

// ChangeHostEndpoint updates the SSH management target without changing Host
// identity. Pending enrollment resets its bootstrap trust; an enrolled Host
// must present the pinned key before the new target becomes active.
func (service *Service) ChangeHostEndpoint(ctx context.Context, hostID domain.HostID,
	endpoint domain.SSHAddress, audit AuditContext) (domain.Host, error) {
	if err := validateAudit(audit); err != nil {
		return domain.Host{}, err
	}
	endpoint.Host = strings.TrimSpace(endpoint.Host)
	if endpoint.Host == "" || endpoint.Port == 0 {
		return domain.Host{}, fmt.Errorf("%w: SSH address and port are required", store.ErrInvalid)
	}
	lock := service.hostLock(hostID)
	lock.Lock()
	defer lock.Unlock()
	host, err := service.store.GetHost(ctx, hostID)
	if err != nil {
		return domain.Host{}, err
	}
	if host.Lifecycle == domain.HostLifecyclePending && service.pairingOpenFor(hostID) {
		return domain.Host{}, fmt.Errorf("%w: manual pairing is active for this Host", store.ErrConflict)
	}

	var changed domain.Host
	switch host.Lifecycle {
	case domain.HostLifecyclePending:
		err = service.store.Write(ctx, func(tx *store.PlatformTx) error {
			changed, err = tx.ChangePendingHostEndpoint(ctx, hostID, endpoint.Host, endpoint.Port)
			if err != nil {
				return err
			}
			if changed.SSHAddress == host.SSHAddress && changed.SSHPort == host.SSHPort {
				return nil
			}
			return appendAudit(ctx, tx, audit, "host.management_endpoint.changed", changed)
		})
		if err == nil && (changed.SSHAddress != host.SSHAddress || changed.SSHPort != host.SSHPort) {
			service.node.Disconnect(hostID)
		}
		return changed, err
	case domain.HostLifecycleEnrolled:
		if host.SSHAddress == endpoint.Host && host.SSHPort == endpoint.Port {
			return host, nil
		}
		probeContext, cancel := context.WithTimeout(ctx, service.config.ProbeTimeout)
		defer cancel()
		key, err := probeKey(probeContext, endpoint.Host, endpoint.Port)
		if err != nil {
			return domain.Host{}, err
		}
		authorizedKey := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
		err = service.store.Write(ctx, func(tx *store.PlatformTx) error {
			changed, err = tx.ChangeEnrolledHostEndpoint(ctx, hostID, endpoint.Host, endpoint.Port, authorizedKey)
			if err != nil {
				return err
			}
			return appendAudit(ctx, tx, audit, "host.management_endpoint.changed", changed)
		})
		return changed, err
	default:
		return domain.Host{}, fmt.Errorf("%w: Host cannot be changed", store.ErrConflict)
	}
}

// ChangeHostEnrollment edits an uninstalled Host while excluding SSH installation
// and manual pairing. Any changed target invalidates the previous trust.
func (service *Service) ChangeHostEnrollment(ctx context.Context, hostID domain.HostID,
	profile domain.ProviderProfile, endpoint domain.SSHAddress, audit AuditContext) (domain.Host, error) {
	if err := validateAudit(audit); err != nil {
		return domain.Host{}, err
	}
	lock := service.hostLock(hostID)
	lock.Lock()
	defer lock.Unlock()
	if service.pairingOpenFor(hostID) {
		return domain.Host{}, ErrPairingActive
	}
	var changed domain.Host
	err := service.store.Write(ctx, func(tx *store.PlatformTx) error {
		var err error
		changed, err = tx.ChangePendingHostEnrollment(ctx, hostID, profile, endpoint.Host, endpoint.Port)
		if err != nil {
			return err
		}
		return appendAudit(ctx, tx, audit, "host.enrollment.changed", changed)
	})
	if err == nil {
		service.node.Disconnect(hostID)
	}
	return changed, err
}

// Enroll uploads and executes one verified release with an in-memory root
// credential, then switches to the dedicated Host identity before enrollment
// becomes durable.
func (service *Service) Enroll(ctx context.Context, hostID domain.HostID, releaseVersion string,
	credential BootstrapCredential, options EnrollOptions, audit AuditContext) (hostResult domain.Host, resultErr error) {
	if err := validateAudit(audit); err != nil {
		return domain.Host{}, err
	}
	lock := service.hostLock(hostID)
	lock.Lock()
	defer lock.Unlock()
	if service.pairingOpenFor(hostID) {
		return domain.Host{}, ErrPairingActive
	}
	// Once the administrator submits the one-time credential, Panel owns the
	// bounded installation. Closing the HTTP connection must not abandon a
	// package transaction or replace an identity that is still being installed.
	installContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), service.config.InstallTimeout)
	defer cancel()
	enrollmentStarted := time.Now()

	secret, auth, err := bootstrapAuth(credential)
	if err != nil {
		return domain.Host{}, err
	}
	defer clear(secret)
	host, err := service.store.GetHost(installContext, hostID)
	if err != nil {
		return domain.Host{}, err
	}
	if err := ValidateSSHEnrollment(host); err != nil {
		return domain.Host{}, err
	}
	imported, err := service.store.GetRelease(installContext, releaseVersion)
	if err != nil {
		return domain.Host{}, err
	}
	trust, err := service.store.GetReleaseTrust(installContext, imported.SigningKeySequence)
	if err != nil {
		return domain.Host{}, err
	}
	if err := releasepkg.VerifyBundle(service.config.BundleRoot, imported.Manifest); err != nil {
		return domain.Host{}, err
	}
	pinnedKey, err := parsePinnedKey(host.SSHHostKey)
	if err != nil {
		return domain.Host{}, err
	}
	bootstrap, err := dialBootstrap(installContext, host, pinnedKey, auth)
	if err != nil {
		return domain.Host{}, err
	}
	defer bootstrap.Close()
	osName, architecture, err := remoteTarget(installContext, bootstrap)
	if err != nil {
		return domain.Host{}, err
	}
	tier, err := targetSupport(host.Profile, architecture, options)
	if err != nil {
		return domain.Host{}, err
	}
	nodeArtifact, err := imported.Manifest.ArtifactFor(osName, architecture, host.Profile)
	if err != nil {
		return domain.Host{}, err
	}
	installerArtifact, err := imported.Manifest.InstallerFor(osName, architecture)
	if err != nil {
		return domain.Host{}, err
	}
	controlCertificate, err := service.config.ControlAuthority.IssueHost(int64(hostID))
	if err != nil {
		return domain.Host{}, err
	}
	defer clear(controlCertificate.PrivateKey)
	controlIdentity, err := service.store.CreatePendingHostControlIdentity(installContext, hostID,
		controlCertificate.Fingerprint, controlCertificate.KeyFingerprint, controlCertificate.Serial,
		controlCertificate.ExpiresAt, controlCertificate.Certificate)
	if err != nil {
		return domain.Host{}, err
	}
	// A previous failed installer may still have live lanes authenticated by the
	// now-revoked pending certificate. Close them after the durable replacement.
	service.node.Disconnect(hostID)
	identity, privateKey, err := service.enrollmentIdentity(installContext, hostID)
	if err != nil {
		return domain.Host{}, err
	}
	defer clear(privateKey)

	// Enrollment writes only to disposable staging and verifies the complete
	// artifact remotely, so bounded pipelining is safe and avoids one RTT per
	// 32 KiB packet on high-latency links.
	client, err := sftp.NewClient(bootstrap,
		sftp.MaxPacket(32<<10),
		sftp.MaxConcurrentRequestsPerFile(16),
		sftp.UseConcurrentWrites(true),
	)
	if err != nil {
		return domain.Host{}, fmt.Errorf("open fixed enrollment SFTP channel")
	}
	defer client.Close()
	staging, err := openRemoteStaging(client)
	if err != nil {
		return domain.Host{}, err
	}
	defer func() {
		resultErr = errors.Join(resultErr, staging.Close())
	}()
	trustPEM, err := releaseTrustPEM(trust.PublicKey)
	if err != nil {
		return domain.Host{}, err
	}
	controlBundle := append(bytes.Clone(controlCertificate.Certificate), controlCertificate.PrivateKey...)
	defer clear(controlBundle)
	uploadStarted := time.Now()
	uploads := []struct {
		name string
		mode os.FileMode
		raw  []byte
	}{
		{"manifest.json", 0o600, imported.Canonical},
		{"manifest.sig", 0o600, imported.Signature},
		{"release-trust.pem", 0o600, trustPEM},
		{"manager-key.pub", 0o600, []byte(identity.PublicKey + "\n")},
		{"control-ca.pem", 0o600, service.config.ControlCACertificate},
		{"control-client.pem", 0o600, controlBundle},
	}
	for _, upload := range uploads {
		if err := uploadBytes(client, filepath.Join(staging.Path(), upload.name), upload.raw, upload.mode); err != nil {
			return domain.Host{}, err
		}
	}
	if err := uploadFile(client, service.artifactPath(installerArtifact), filepath.Join(staging.Path(), installerArtifact.File), 0o700); err != nil {
		return domain.Host{}, err
	}
	if err := uploadFile(client, service.artifactPath(nodeArtifact), filepath.Join(staging.Path(), nodeArtifact.File), 0o700); err != nil {
		return domain.Host{}, err
	}
	service.logger.Info("Node enrollment artifacts uploaded",
		"host_id", hostID,
		"node_bytes", nodeArtifact.Size,
		"duration", time.Since(uploadStarted),
	)
	command := installCommand(staging.Path(), imported, installerArtifact, nodeArtifact, host.Profile, tier, trust.Sequence,
		hostID, service.config.ControlEndpoint, service.config.ControlServerName)
	output, err := runFixed(installContext, bootstrap, command, 64<<10)
	if err != nil {
		return domain.Host{}, nodeInstallerError(err)
	}
	result, err := parseInstallResult(output, imported, host.Profile)
	if err != nil {
		return domain.Host{}, err
	}
	hello, err := service.node.VerifyHostIdentity(installContext, hostID, nodeproto.HelloRequest{
		ExpectedInstallationID: result.InstallationID, ExpectedProfile: host.Profile,
		BusinessProtocol: nodeproto.ProtocolBusinessV1,
	})
	if err != nil {
		return domain.Host{}, err
	}
	if err := validateHello(hello, result, osName, architecture); err != nil {
		return domain.Host{}, err
	}
	if err := service.node.InitializeHost(installContext, hostID); err != nil {
		return domain.Host{}, nodeHostInitializationError(err)
	}
	if identity.State == domain.HostIdentityPending {
		if err := service.store.Write(installContext, func(tx *store.PlatformTx) error {
			if err := tx.ActivateHostIdentity(installContext, hostID, identity.ID); err != nil {
				return err
			}
			return appendAudit(installContext, tx, audit, "host.identity.activated", host)
		}); err != nil {
			return domain.Host{}, err
		}
	}
	var probe nodeproto.ProviderProbeResponse
	if err := service.node.Call(installContext, hostID, nodeproto.ProtocolBusinessV1, nodeproto.MethodProviderProbe, "",
		nodeproto.EmptyRequest{}, &probe); err != nil {
		return domain.Host{}, nodeProviderProbeError(err)
	}
	if probe.ValidateFor(hello.Profile, hello.Capabilities) != nil || hello.Profile != host.Profile {
		return domain.Host{}, fmt.Errorf("Node Provider probe does not match enrollment")
	}
	var health nodeproto.HealthResponse
	if err := service.node.Call(installContext, hostID, nodeproto.ProtocolMaintenanceV1, nodeproto.MethodHealth, "",
		nodeproto.EmptyRequest{}, &health); err != nil {
		return domain.Host{}, err
	}
	if !health.DaemonReady || !health.DriverReady || !health.JournalReady || !health.ReleaseReady || !health.MeterReady ||
		health.FreeStateBytes == 0 || !health.ClockSynchronized {
		return domain.Host{}, fmt.Errorf("Node health does not satisfy enrollment requirements")
	}
	if err := staging.Close(); err != nil {
		return domain.Host{}, err
	}
	_ = client.Close()
	_ = bootstrap.Close()
	clear(secret)

	var enrolled domain.Host
	err = service.store.Write(installContext, func(tx *store.PlatformTx) error {
		var err error
		switch host.Profile {
		case domain.NodeProfilePVE:
			enrolled, err = tx.EnrollPVEHost(installContext, hostID, hello, probe)
		case domain.NodeProfileNativeQEMU:
			enrolled, err = tx.EnrollNativeHost(installContext, hostID, hello, probe)
		default:
			err = fmt.Errorf("%w: invalid Node profile %q", store.ErrInvalid, host.Profile)
		}
		if err != nil {
			return err
		}
		if err := tx.ActivateHostControlIdentity(installContext, hostID, controlIdentity.ID); err != nil {
			return err
		}
		return appendAudit(installContext, tx, audit, "host.enrollment.completed", enrolled)
	})
	if err == nil {
		service.observeEnrolledHost(installContext, enrolled)
		service.logger.Info("Node enrollment completed",
			"host_id", hostID,
			"duration", time.Since(enrollmentStarted),
		)
	}
	return enrolled, err
}

func (service *Service) observeEnrolledHost(ctx context.Context, host domain.Host) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := service.config.RefreshHost(ctx, host.ID, false); err != nil {
		service.logger.Warn("Initial Host sync failed", "host_id", host.ID, "error", err)
	}
	if !host.Capabilities.Has(domain.CapabilityMetricsRead) {
		return
	}
	if err := service.observeInitialMetrics(ctx, host); err != nil {
		service.logger.Warn("Initial Host metrics failed", "host_id", host.ID, "error", err)
	}
}

func (service *Service) observeInitialMetrics(ctx context.Context, host domain.Host) error {
	bindings, err := service.store.HostBindings(ctx, host.ID)
	if err != nil {
		return err
	}
	var snapshot nodeproto.MetricsResponse
	if err := service.node.Call(ctx, host.ID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodMetricsGet, "", nodeproto.MetricsRequest{}, &snapshot); err != nil {
		return err
	}
	if err := snapshot.Validate(); err != nil {
		return err
	}
	// Native's first read establishes cumulative-counter baselines. Only
	// enrollment takes the next sample early; the periodic cadence is unchanged.
	if host.Profile == domain.NodeProfileNativeQEMU && snapshot.Host == nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
		snapshot = nodeproto.MetricsResponse{}
		if err := service.node.Call(ctx, host.ID, nodeproto.ProtocolBusinessV1,
			nodeproto.MethodMetricsGet, "", nodeproto.MetricsRequest{}, &snapshot); err != nil {
			return err
		}
	}
	return service.store.RecordMetricSnapshot(ctx, host.ProviderID, host.ID,
		host.InstallationID, bindings, snapshot)
}

func targetSupport(profile domain.NodeProfile, architecture string, options EnrollOptions) (supportTier, error) {
	switch {
	case architecture == "amd64" && (profile == domain.NodeProfilePVE || profile == domain.NodeProfileNativeQEMU):
		return supportStable, nil
	case architecture == "arm64" && profile == domain.NodeProfilePVE:
		return supportStable, nil
	case architecture == "arm64" && profile == domain.NodeProfileNativeQEMU && options.AllowExperimentalARM64:
		return supportExperimentalARM64, nil
	case architecture == "arm64" && profile == domain.NodeProfileNativeQEMU:
		return "", ErrExperimentalSupportRequired
	default:
		return "", ErrUnsupportedTarget
	}
}

func validateAudit(audit AuditContext) error {
	if audit.RequestID == "" || audit.Actor.ID == "" || audit.Actor.Kind == "" ||
		audit.Actor.Kind != domain.PrincipalKindSystem && audit.Actor.Role == "" ||
		audit.Actor.Kind == domain.PrincipalKindSystem && audit.Actor.Role != "" {
		return fmt.Errorf("enrollment audit identity is required")
	}
	return nil
}

func appendAudit(ctx context.Context, tx *store.PlatformTx, audit AuditContext, action string, host domain.Host) error {
	after, err := json.Marshal(map[string]any{
		"host_id": host.ID, "lifecycle": host.Lifecycle,
		"host_key_state": host.HostKeyState, "installation_id": host.InstallationID,
		"profile": host.Profile, "version": host.Version,
	})
	if err != nil {
		return err
	}
	_, err = tx.AppendAudit(ctx, store.AuditCreate{
		RequestID: audit.RequestID, Actor: audit.Actor, Action: action,
		Resource: domain.ResourceRef{Kind: domain.ResourceKindHost, ID: strconv.FormatInt(int64(host.ID), 10)},
		After:    after, Result: domain.AuditSucceeded,
	})
	return err
}

func (service *Service) enrollmentIdentity(ctx context.Context, hostID domain.HostID) (domain.HostIdentity, []byte, error) {
	identity, privateKey, err := service.store.EnrollmentHostIdentity(ctx, hostID)
	if err == nil {
		return identity, privateKey, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return domain.HostIdentity{}, nil, err
	}
	publicText, privatePEM, err := generateHostIdentity()
	if err != nil {
		return domain.HostIdentity{}, nil, err
	}
	defer clear(privatePEM)
	err = service.store.Write(ctx, func(tx *store.PlatformTx) error {
		identity, err = tx.CreateHostIdentity(ctx, hostID, publicText, privatePEM)
		return err
	})
	if err != nil {
		return domain.HostIdentity{}, nil, err
	}
	return identity, bytes.Clone(privatePEM), nil
}

func (service *Service) artifactPath(artifact releasepkg.Artifact) string {
	return releasepkg.ArtifactPath(service.config.BundleRoot, artifact)
}

func (service *Service) hostLock(hostID domain.HostID) *sync.Mutex {
	service.mu.Lock()
	defer service.mu.Unlock()
	lock := service.locks[hostID]
	if lock == nil {
		lock = &sync.Mutex{}
		service.locks[hostID] = lock
	}
	return lock
}

func probeKey(ctx context.Context, address string, port uint16) (ssh.PublicKey, error) {
	var captured ssh.PublicKey
	config := secureSSHConfig(bootstrapUser, nil, func(_ string, _ net.Addr, key ssh.PublicKey) error {
		if key.Type() != ssh.KeyAlgoED25519 {
			return fmt.Errorf("Host key is not Ed25519")
		}
		captured = key
		return errHostKeyCaptured
	})
	connection, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(address, strconv.Itoa(int(port))))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSSHEndpointUnreachable, contextError(ctx, err))
	}
	defer connection.Close()
	_ = connection.SetDeadline(contextDeadline(ctx))
	_, _, _, handshakeErr := ssh.NewClientConn(connection, net.JoinHostPort(address, strconv.Itoa(int(port))), config)
	if captured == nil || !errors.Is(handshakeErr, errHostKeyCaptured) {
		return nil, fmt.Errorf("%w: %v", ErrSSHProtocolInvalid, contextError(ctx, handshakeErr))
	}
	return captured, nil
}

func bootstrapAuth(input BootstrapCredential) ([]byte, ssh.AuthMethod, error) {
	if (len(input.Password) == 0) == (len(input.PrivateKey) == 0) {
		return nil, nil, fmt.Errorf("exactly one bootstrap credential is required")
	}
	if len(input.Password) != 0 {
		if len(input.Password) > 1024 || bytes.IndexByte(input.Password, 0) >= 0 {
			return nil, nil, fmt.Errorf("bootstrap password is invalid")
		}
		secret := bytes.Clone(input.Password)
		return secret, ssh.PasswordCallback(func() (string, error) { return string(secret), nil }), nil
	}
	if len(input.PrivateKey) > 64<<10 {
		return nil, nil, fmt.Errorf("bootstrap private key is invalid")
	}
	secret := bytes.Clone(input.PrivateKey)
	signer, err := ssh.ParsePrivateKey(secret)
	if err != nil || signer.PublicKey().Type() != ssh.KeyAlgoED25519 {
		clear(secret)
		return nil, nil, fmt.Errorf("bootstrap private key must be Ed25519")
	}
	return secret, ssh.PublicKeys(signer), nil
}

func dialBootstrap(ctx context.Context, host domain.Host, pinnedKey ssh.PublicKey, auth ssh.AuthMethod) (*ssh.Client, error) {
	hostKeyAccepted := false
	pinnedHostKey := ssh.FixedHostKey(pinnedKey)
	config := secureSSHConfig(bootstrapUser, []ssh.AuthMethod{auth}, func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		if err := pinnedHostKey(hostname, remote, key); err != nil {
			return err
		}
		hostKeyAccepted = true
		return nil
	})
	address := net.JoinHostPort(host.SSHAddress, strconv.Itoa(int(host.SSHPort)))
	connection, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, fmt.Errorf("connect pinned bootstrap SSH: %w", contextError(ctx, err))
	}
	_ = connection.SetDeadline(contextDeadline(ctx))
	clientConnection, channels, requests, err := ssh.NewClientConn(connection, address, config)
	if err != nil {
		_ = connection.Close()
		cause := contextError(ctx, err)
		if hostKeyAccepted && ctx.Err() == nil {
			return nil, fmt.Errorf("%w: %v", ErrSSHAuthenticationFailed, cause)
		}
		return nil, fmt.Errorf("establish pinned bootstrap SSH: %w", cause)
	}
	return ssh.NewClient(clientConnection, channels, requests), nil
}

func verifyMaintenanceIdentity(ctx context.Context, host domain.Host, privateKey []byte) error {
	signer, err := ssh.ParsePrivateKey(privateKey)
	if err != nil || signer.PublicKey().Type() != ssh.KeyAlgoED25519 {
		return fmt.Errorf("Host maintenance identity is invalid")
	}
	pinnedKey, err := parsePinnedKey(host.SSHHostKey)
	if err != nil {
		return err
	}
	address := net.JoinHostPort(host.SSHAddress, strconv.Itoa(int(host.SSHPort)))
	connection, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		return fmt.Errorf("connect pinned maintenance SSH: %w", contextError(ctx, err))
	}
	_ = connection.SetDeadline(contextDeadline(ctx))
	clientConnection, _, _, err := ssh.NewClientConn(connection, address,
		secureSSHConfig(maintenanceUser, []ssh.AuthMethod{ssh.PublicKeys(signer)}, ssh.FixedHostKey(pinnedKey)))
	if err != nil {
		_ = connection.Close()
		return fmt.Errorf("authenticate pinned maintenance SSH")
	}
	return clientConnection.Close()
}

func secureSSHConfig(user string, auth []ssh.AuthMethod, callback ssh.HostKeyCallback) *ssh.ClientConfig {
	return &ssh.ClientConfig{
		Config: ssh.Config{
			KeyExchanges: []string{ssh.KeyExchangeMLKEM768X25519, ssh.KeyExchangeCurve25519, ssh.KeyExchangeDH16SHA512, ssh.KeyExchangeDH14SHA256},
			Ciphers:      []string{ssh.CipherAES128GCM, ssh.CipherAES256GCM, ssh.CipherChaCha20Poly1305},
			MACs:         []string{ssh.HMACSHA256ETM, ssh.HMACSHA512ETM, ssh.HMACSHA256, ssh.HMACSHA512},
		},
		User: user, Auth: auth, HostKeyCallback: callback,
		HostKeyAlgorithms: []string{ssh.KeyAlgoED25519}, ClientVersion: "SSH-2.0-virtoka-panel-enrollment",
	}
}

func remoteTarget(ctx context.Context, client *ssh.Client) (string, string, error) {
	raw, err := runFixed(ctx, client, "uname -s; uname -m", 1024)
	if err != nil {
		return "", "", fmt.Errorf("read bootstrap target")
	}
	lines := strings.Fields(string(raw))
	if len(lines) != 2 || lines[0] != "Linux" {
		return "", "", fmt.Errorf("unsupported bootstrap operating system")
	}
	architecture := ""
	switch lines[1] {
	case "x86_64":
		architecture = "amd64"
	case "aarch64":
		architecture = "arm64"
	default:
		return "", "", fmt.Errorf("unsupported bootstrap architecture")
	}
	return "linux", architecture, nil
}

type remoteStaging struct {
	client *sftp.Client
	path   string
}

func openRemoteStaging(client *sftp.Client) (*remoteStaging, error) {
	path, err := newStagingPath()
	if err != nil {
		return nil, err
	}
	staging := &remoteStaging{client: client, path: path}
	if err := client.MkdirAll(path); err != nil {
		return nil, errors.Join(fmt.Errorf("create remote staging: %w", err), staging.Close())
	}
	if err := client.Chmod(path, 0o700); err != nil {
		return nil, errors.Join(fmt.Errorf("protect remote staging: %w", err), staging.Close())
	}
	return staging, nil
}

func (staging *remoteStaging) Path() string {
	return staging.path
}

// Close keeps ownership until deletion succeeds so the deferred call retries a
// failed explicit cleanup instead of losing the sensitive remote path.
func (staging *remoteStaging) Close() error {
	if staging == nil || staging.path == "" {
		return nil
	}
	path := staging.path
	if err := staging.client.RemoveAll(path); err != nil {
		return fmt.Errorf("clean remote staging %q: %w", path, err)
	}
	staging.path = ""
	return nil
}

func uploadBytes(client *sftp.Client, path string, raw []byte, mode os.FileMode) error {
	file, err := client.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return fmt.Errorf("open fixed enrollment upload")
	}
	_, writeErr := file.Write(raw)
	chmodErr := file.Chmod(mode)
	closeErr := file.Close()
	if writeErr != nil || chmodErr != nil || closeErr != nil {
		return fmt.Errorf("write fixed enrollment upload")
	}
	return nil
}

func uploadFile(client *sftp.Client, local, remote string, mode os.FileMode) error {
	source, err := os.Open(local)
	if err != nil {
		return fmt.Errorf("open verified local release artifact: %w", err)
	}
	defer source.Close()
	destination, err := client.OpenFile(remote, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return fmt.Errorf("open fixed artifact upload")
	}
	_, copyErr := io.Copy(destination, source)
	chmodErr := destination.Chmod(mode)
	closeErr := destination.Close()
	if copyErr != nil || chmodErr != nil || closeErr != nil {
		return fmt.Errorf("upload verified release artifact")
	}
	return nil
}

func installCommand(staging string, imported releasepkg.Imported, installer, node releasepkg.Artifact,
	profile domain.NodeProfile, tier supportTier, trustSequence uint64, hostID domain.HostID,
	endpoint, serverName string) string {
	installerHex := strings.TrimPrefix(installer.SHA256, "sha256:")
	return fmt.Sprintf("cd -- %s && openssl pkeyutl -verify -pubin -inkey release-trust.pem -rawin -in manifest.json -sigfile manifest.sig >/dev/null 2>&1 && test \"$(stat -c %%s -- %s)\" = %d && test \"$(sha256sum %s | cut -d ' ' -f1)\" = %s && { /bin/bash ./%s install %s %s %s %s %s %s %d %s manager-key.pub %d %d %s %s control-ca.pem control-client.pem || { status=$?; systemctl status virtoka-node.service --no-pager --full >&2 || true; journalctl --unit=virtoka-node.service --lines=80 --no-pager --output=short-iso >&2 || true; exit \"$status\"; }; }",
		shellQuote(staging), shellQuote(installer.File), installer.Size, shellQuote(installer.File), shellQuote(installerHex), shellQuote(installer.File),
		shellQuote(staging), shellQuote(string(profile)), shellQuote(string(tier)), shellQuote(imported.Digest), shellQuote(imported.Manifest.NodeVersion),
		shellQuote(node.File), node.Size, shellQuote(node.SHA256), trustSequence, hostID,
		shellQuote(endpoint), shellQuote(serverName))
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

func safeControlEndpoint(value string) bool {
	host, port, err := net.SplitHostPort(value)
	if err != nil || host == "" || port == "" || strings.TrimSpace(value) != value || strings.ContainsAny(value, "\x00\r\n") {
		return false
	}
	parsedPort, err := strconv.ParseUint(port, 10, 16)
	return err == nil && parsedPort != 0 && (net.ParseIP(host) != nil || safeControlName(strings.ToLower(host)))
}

func safeControlName(value string) bool {
	if value == "" || len(value) > 253 || strings.TrimSpace(value) != value {
		return false
	}
	for _, label := range strings.Split(value, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, character := range label {
			if character != '-' && (character < 'a' || character > 'z') && (character < '0' || character > '9') {
				return false
			}
		}
	}
	return true
}

type installResult struct {
	InstallationID string             `json:"installation_id"`
	Profile        domain.NodeProfile `json:"profile"`
	Version        string             `json:"version"`
	ReleaseDigest  string             `json:"release_digest"`
}

func parseInstallResult(raw []byte, imported releasepkg.Imported, profile domain.NodeProfile) (installResult, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var result installResult
	if err := decoder.Decode(&result); err != nil {
		return installResult{}, fmt.Errorf("Node installer returned invalid result")
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) ||
		!safeInstallationID(result.InstallationID) || result.Profile != profile ||
		result.Version != imported.Manifest.NodeVersion ||
		result.ReleaseDigest != imported.Digest {
		return installResult{}, fmt.Errorf("Node installer result does not match the signed release")
	}
	return result, nil
}

func validateHello(hello nodeproto.HelloResponse, installed installResult, operatingSystem, architecture string) error {
	if hello.Validate() != nil || hello.InstallationID != installed.InstallationID || hello.Profile != installed.Profile ||
		hello.OperatingSystem != operatingSystem || hello.Architecture != architecture ||
		hello.Version != installed.Version ||
		hello.ReleaseDigest != installed.ReleaseDigest || hello.BusinessProtocol != nodeproto.ProtocolBusinessV1 ||
		hello.Capabilities.Validate() != nil {
		return fmt.Errorf("Node hello does not match the installed signed release")
	}
	return nil
}

func runFixed(ctx context.Context, client *ssh.Client, command string, maximum int) ([]byte, error) {
	session, err := client.NewSession()
	if err != nil {
		return nil, err
	}
	defer session.Close()
	output := &boundedBuffer{maximum: maximum}
	diagnostic := &boundedBuffer{maximum: 16 << 10}
	session.Stdout = output
	session.Stderr = diagnostic
	if err := session.Start(command); err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- session.Wait() }()
	select {
	case err := <-done:
		if err != nil || output.overflow {
			detail := redactSSHDiagnostic(string(diagnostic.bytes))
			if diagnostic.overflow {
				detail += " [truncated]"
			}
			switch {
			case err != nil && detail != "":
				return nil, fmt.Errorf("fixed SSH command failed: %v; stderr=%q", err, detail)
			case err != nil:
				return nil, fmt.Errorf("fixed SSH command failed: %w", err)
			case detail != "":
				return nil, fmt.Errorf("fixed SSH command output exceeded limit; stderr=%q", detail)
			default:
				return nil, fmt.Errorf("fixed SSH command output exceeded limit")
			}
		}
		return bytes.Clone(output.bytes), nil
	case <-ctx.Done():
		_ = client.Close()
		return nil, ctx.Err()
	}
}

func redactSSHDiagnostic(detail string) string {
	detail = privateKeyDiagnostic.ReplaceAllString(detail, "[redacted private key]")
	detail = headerDiagnostic.ReplaceAllString(detail, "${1}[redacted]")
	detail = bearerDiagnostic.ReplaceAllString(detail, "${1}[redacted]")
	detail = flagDiagnostic.ReplaceAllString(detail, "${1}[redacted]")
	detail = fieldDiagnostic.ReplaceAllString(detail, "${1}[redacted]")
	detail = urlCredentialDiagnostic.ReplaceAllString(detail, "${1}[redacted]@")
	return strings.TrimSpace(detail)
}

func nodeInstallerError(err error) error {
	detail := err.Error()
	switch {
	case strings.Contains(detail, "existing Node release trust state conflicts"):
		return fmt.Errorf("%w: %v", ErrNodeReenrollmentRequired, err)
	case strings.Contains(detail, "Node identity is invalid"),
		strings.Contains(detail, "Node identity schema or profile is incompatible"),
		strings.Contains(detail, "configured Node installation differs from durable identity"),
		strings.Contains(detail, "existing Node state belongs to another release"):
		return fmt.Errorf("%w: %v", ErrNodeStateIncompatible, err)
	case strings.Contains(detail, "Job for virtoka-node.service failed"),
		strings.Contains(detail, "Node Daemon did not become active"):
		return fmt.Errorf("%w: %v", ErrNodeStartFailed, err)
	}
	return fmt.Errorf("verified Node installer failed: %w", err)
}

func nodeProviderProbeError(err error) error {
	remote, ok := errors.AsType[*nodeclient.RemoteError](err)
	if ok {
		switch remote.Code {
		case "release_contract_invalid":
			return fmt.Errorf("%w: %v", ErrNodeReleaseIncompatible, err)
		case "provider_unavailable":
			if diagnostic := remote.Details["diagnostic"]; diagnostic != "" {
				return fmt.Errorf("%w: %s", ErrNodeInitializationFailed, diagnostic)
			}
			return fmt.Errorf("%w: %v", ErrNodeInitializationFailed, err)
		}
	}
	return err
}

func nodeHostInitializationError(err error) error {
	remote, ok := errors.AsType[*nodeclient.RemoteError](err)
	if ok && remote.Code == "host_initialization_failed" {
		if diagnostic := remote.Details["diagnostic"]; diagnostic != "" {
			return fmt.Errorf("%w: %s", ErrNodeInitializationFailed, diagnostic)
		}
		return fmt.Errorf("%w: %v", ErrNodeInitializationFailed, err)
	}
	return err
}

type boundedBuffer struct {
	bytes    []byte
	maximum  int
	overflow bool
}

func (buffer *boundedBuffer) Write(raw []byte) (int, error) {
	remaining := buffer.maximum - len(buffer.bytes)
	if remaining > 0 {
		buffer.bytes = append(buffer.bytes, raw[:min(remaining, len(raw))]...)
	}
	if len(raw) > remaining {
		buffer.overflow = true
	}
	return len(raw), nil
}

func parsePinnedKey(raw string) (ssh.PublicKey, error) {
	key, _, _, trailing, err := ssh.ParseAuthorizedKey([]byte(raw))
	if err != nil || strings.TrimSpace(string(trailing)) != "" || key.Type() != ssh.KeyAlgoED25519 {
		return nil, fmt.Errorf("pinned Host key is invalid")
	}
	return key, nil
}

func releaseTrustPEM(publicKey []byte) ([]byte, error) {
	if len(publicKey) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("release trust key is invalid")
	}
	der, err := x509.MarshalPKIXPublicKey(ed25519.PublicKey(publicKey))
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), nil
}

func newStagingPath() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return stagingRoot + "/bootstrap_" + hex.EncodeToString(raw[:]), nil
}

func safeInstallationID(value string) bool {
	if !strings.HasPrefix(value, "installation_") || len(value) != len("installation_")+32 {
		return false
	}
	_, err := hex.DecodeString(strings.TrimPrefix(value, "installation_"))
	return err == nil
}

func contextDeadline(ctx context.Context) time.Time {
	if deadline, exists := ctx.Deadline(); exists {
		return deadline
	}
	return time.Now().Add(30 * time.Minute)
}

func contextError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}
