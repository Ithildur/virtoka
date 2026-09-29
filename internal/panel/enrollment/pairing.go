package enrollment

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/controltls"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodepair"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

const (
	pairingLifetime = 5 * time.Minute
	pairingAlphabet = "23456789ABCDEFGHJKMNPQRSTUVWXYZ"
)

var ErrPairingNotFound = errors.New("Node pairing is unavailable")

// PairingOptions binds a pending manual installation to one release target.
// Installed Hosts derive their repair target from durable Host facts.
type PairingOptions struct {
	Architecture           string `json:"architecture,omitempty"`
	AllowExperimentalARM64 bool   `json:"allow_experimental_arm64,omitempty"`
}

// PairingWindow is returned once when an administrator opens pairing. Code is
// never persisted and cannot be recovered after this response.
type PairingWindow struct {
	HostID        domain.HostID    `json:"host_id"`
	Purpose       nodepair.Purpose `json:"purpose"`
	Code          string           `json:"code,omitempty"`
	ExpiresAt     time.Time        `json:"expires_at"`
	Architecture  string           `json:"architecture"`
	ReleaseDigest string           `json:"release_digest"`
}

// Pairing returns the open window metadata for one Host. The pairing code is
// deliberately available only in the StartPairing response.
func (service *Service) Pairing(hostID domain.HostID) (PairingWindow, error) {
	service.pairMu.Lock()
	defer service.pairMu.Unlock()
	session := service.pairing
	if session == nil || session.hostID != hostID || session.completed != nil ||
		!time.Now().UTC().Before(session.expiresAt) {
		return PairingWindow{}, ErrPairingNotFound
	}
	return session.window(), nil
}

type pairingSession struct {
	hostID         domain.HostID
	purpose        nodepair.Purpose
	codeHash       [sha256.Size]byte
	expiresAt      time.Time
	architecture   string
	nodeVersion    string
	releaseDigest  string
	audit          AuditContext
	installationID string
	keyFingerprint string
	activeIdentity string
	pending        domain.HostControlIdentity
	completing     bool
	completed      *domain.Host
	timer          *time.Timer
}

func (s *pairingSession) window() PairingWindow {
	return PairingWindow{
		HostID: s.hostID, Purpose: s.purpose, ExpiresAt: s.expiresAt,
		Architecture: s.architecture, ReleaseDigest: s.releaseDigest,
	}
}

// PairingAvailable reports whether the public pairing endpoint is currently
// open. PairIdentity and CompletePairing still perform the authoritative check.
func (service *Service) PairingAvailable() bool {
	service.pairMu.Lock()
	defer service.pairMu.Unlock()
	return service.pairing != nil && time.Now().UTC().Before(service.pairing.expiresAt)
}

// StartPairing opens the sole process-wide manual pairing window.
func (service *Service) StartPairing(ctx context.Context, hostID domain.HostID,
	options PairingOptions, audit AuditContext) (PairingWindow, error) {
	if err := validateAudit(audit); err != nil {
		return PairingWindow{}, err
	}
	lock := service.hostLock(hostID)
	if !lock.TryLock() {
		return PairingWindow{}, fmt.Errorf("%w: another Host enrollment action is active", store.ErrConflict)
	}
	defer lock.Unlock()
	host, err := service.store.GetHost(ctx, hostID)
	if err != nil {
		return PairingWindow{}, err
	}
	session, code, err := service.newPairingSession(ctx, host, options, audit)
	if err != nil {
		return PairingWindow{}, err
	}
	now := time.Now().UTC()

	service.pairMu.Lock()
	defer service.pairMu.Unlock()
	if current := service.pairing; current != nil && current.completed == nil && now.Before(current.expiresAt) {
		return PairingWindow{}, fmt.Errorf("%w: another Node pairing window is active", store.ErrConflict)
	}
	if current := service.pairing; current != nil {
		if current.completing {
			return PairingWindow{}, fmt.Errorf("%w: Node pairing completion is active", store.ErrConflict)
		}
		if err := service.closePairingLocked(ctx, current); err != nil {
			return PairingWindow{}, err
		}
	}
	if err := service.writePairingAudit(ctx, audit, host, "host.pairing.opened", session.purpose,
		session.architecture, session.nodeVersion, session.releaseDigest, session.expiresAt); err != nil {
		return PairingWindow{}, err
	}
	service.pairing = session
	session.timer = time.AfterFunc(pairingLifetime, func() { service.expirePairing(session) })
	window := session.window()
	window.Code = code
	return window, nil
}

func (service *Service) pairingOpenFor(hostID domain.HostID) bool {
	service.pairMu.Lock()
	defer service.pairMu.Unlock()
	return service.pairing != nil && service.pairing.hostID == hostID && service.pairing.completed == nil &&
		time.Now().UTC().Before(service.pairing.expiresAt)
}

// CancelPairing closes an exact Host window and revokes any certificate issued
// before completion.
func (service *Service) CancelPairing(ctx context.Context, hostID domain.HostID, audit AuditContext) error {
	if err := validateAudit(audit); err != nil {
		return err
	}
	service.pairMu.Lock()
	defer service.pairMu.Unlock()
	session := service.pairing
	if session == nil || session.hostID != hostID || session.completed != nil || !time.Now().UTC().Before(session.expiresAt) {
		return ErrPairingNotFound
	}
	if session.completing {
		return fmt.Errorf("%w: Node pairing completion is active", store.ErrConflict)
	}
	host, err := service.store.GetHost(ctx, hostID)
	if err != nil {
		return err
	}
	if err := service.writePairingAudit(ctx, audit, host, "host.pairing.cancelled", session.purpose,
		session.architecture, session.nodeVersion, session.releaseDigest, session.expiresAt); err != nil {
		return err
	}
	return service.closePairingLocked(ctx, session)
}

// PairIdentity signs and stores one exact Node-generated CSR. Identical
// retries return the first certificate; a different installation or key is rejected.
func (service *Service) PairIdentity(ctx context.Context, request nodepair.IdentityRequest) (nodepair.Identity, error) {
	service.pairMu.Lock()
	defer service.pairMu.Unlock()
	session, err := service.matchPairingLocked(request.HostID, request.Purpose, request.Code)
	if err != nil {
		return nodepair.Identity{}, err
	}
	if !safeInstallationID(request.InstallationID) || len(request.CSR) == 0 || len(request.CSR) > 16<<10 ||
		request.Profile.ProviderKind() == "" || request.Architecture != session.architecture ||
		request.ReleaseDigest != session.releaseDigest {
		return nodepair.Identity{}, fmt.Errorf("%w: pairing identity request does not match the opened Host target", store.ErrInvalid)
	}
	host, err := service.store.GetHost(ctx, session.hostID)
	if err != nil {
		return nodepair.Identity{}, err
	}
	if host.Profile != request.Profile || !pairingHostCurrent(host, session) {
		return nodepair.Identity{}, fmt.Errorf("%w: Host changed after pairing opened", store.ErrConflict)
	}
	keyFingerprint, err := controltls.HostCSRKeyFingerprint(int64(session.hostID), request.CSR)
	if err != nil {
		return nodepair.Identity{}, fmt.Errorf("%w: invalid Node control CSR: %v", store.ErrInvalid, err)
	}
	if session.pending.ID != "" {
		if session.installationID != request.InstallationID || session.keyFingerprint != keyFingerprint {
			return nodepair.Identity{}, fmt.Errorf("%w: pairing is already bound to another Node identity", store.ErrConflict)
		}
		return pairedIdentity(session.pending), nil
	}
	issued, err := service.config.ControlAuthority.IssueHostCSR(int64(session.hostID), request.CSR)
	if err != nil {
		return nodepair.Identity{}, err
	}
	var pending domain.HostControlIdentity
	switch session.purpose {
	case nodepair.PurposeEnroll:
		pending, err = service.store.CreatePendingHostControlIdentity(ctx, session.hostID,
			issued.Fingerprint, issued.KeyFingerprint, issued.Serial, issued.ExpiresAt, issued.Certificate)
	case nodepair.PurposeControlRepair:
		var repair store.HostControlRepair
		repair, err = service.store.CreatePendingHostControlRepair(ctx, session.hostID,
			issued.Fingerprint, issued.KeyFingerprint, issued.Serial, issued.ExpiresAt, issued.Certificate)
		if err == nil {
			session.activeIdentity = repair.Active.ID
			pending = repair.Pending
		}
	default:
		err = fmt.Errorf("pairing purpose is invalid")
	}
	if err != nil {
		return nodepair.Identity{}, err
	}
	service.node.Disconnect(session.hostID)
	session.installationID = request.InstallationID
	session.keyFingerprint = keyFingerprint
	session.pending = pending
	return pairedIdentity(pending), nil
}

// CompletePairing verifies the exact outbound control identity and commits the
// existing Host enrollment transaction. A lost response is safely retryable
// while the pairing window remains open.
func (service *Service) CompletePairing(ctx context.Context, request nodepair.Completion) (domain.Host, error) {
	service.pairMu.Lock()
	session, err := service.matchPairingLocked(request.HostID, request.Purpose, request.Code)
	if err != nil {
		service.pairMu.Unlock()
		return domain.Host{}, err
	}
	if session.completed != nil {
		completed := *session.completed
		service.pairMu.Unlock()
		return completed, nil
	}
	if session.completing {
		service.pairMu.Unlock()
		return domain.Host{}, fmt.Errorf("%w: Node pairing completion is already active", store.ErrConflict)
	}
	if session.pending.ID == "" || request.InstallationID != session.installationID ||
		request.Fingerprint != session.pending.Fingerprint || request.Profile.ProviderKind() == "" ||
		request.Architecture != session.architecture ||
		request.ReleaseDigest != session.releaseDigest {
		service.pairMu.Unlock()
		return domain.Host{}, fmt.Errorf("%w: pairing completion does not match the issued Node identity", store.ErrInvalid)
	}
	session.completing = true
	service.pairMu.Unlock()

	completionContext, cancel := context.WithDeadline(ctx, session.expiresAt)
	defer cancel()
	var completed domain.Host
	switch session.purpose {
	case nodepair.PurposeEnroll:
		completed, err = service.completePairedEnrollment(completionContext, session, request)
	case nodepair.PurposeControlRepair:
		completed, err = service.completePairedControlRepair(completionContext, session, request)
	default:
		err = fmt.Errorf("pairing purpose is invalid")
	}
	service.finishPairing(session, completed, err)
	return completed, err
}

func (service *Service) newPairingSession(ctx context.Context, host domain.Host,
	options PairingOptions, audit AuditContext) (*pairingSession, string, error) {
	session := &pairingSession{hostID: host.ID, audit: audit}
	switch host.Lifecycle {
	case domain.HostLifecyclePending:
		target, err := service.manualTarget(ctx, host, options)
		if err != nil {
			return nil, "", err
		}
		session.purpose = nodepair.PurposeEnroll
		session.architecture = target.node.Architecture
		session.nodeVersion = target.release.Manifest.NodeVersion
		session.releaseDigest = target.release.Digest
	case domain.HostLifecycleEnrolled:
		if options.Architecture != "" || options.AllowExperimentalARM64 {
			return nil, "", fmt.Errorf("%w: control identity repair does not accept installation options", store.ErrInvalid)
		}
		if host.InstallationID == "" || host.OperatingSystem != "linux" ||
			(host.Architecture != "amd64" && host.Architecture != "arm64") || host.Profile.ProviderKind() == "" ||
			host.Version == "" || host.ReleaseDigest == "" {
			return nil, "", fmt.Errorf("%w: Host is not eligible for control identity repair", store.ErrConflict)
		}
		session.purpose = nodepair.PurposeControlRepair
		session.architecture = host.Architecture
		session.nodeVersion = host.Version
		session.releaseDigest = host.ReleaseDigest
		session.installationID = host.InstallationID
	default:
		return nil, "", fmt.Errorf("%w: Host cannot be paired", store.ErrConflict)
	}
	code, err := newPairingCode()
	if err != nil {
		return nil, "", err
	}
	session.codeHash = pairingCodeHash(code)
	session.expiresAt = time.Now().UTC().Add(pairingLifetime)
	return session, formatPairingCode(code), nil
}

func (service *Service) completePairedEnrollment(ctx context.Context, session *pairingSession,
	request nodepair.Completion) (domain.Host, error) {
	if err := service.node.WaitIdentity(ctx, session.hostID, session.installationID,
		session.pending.Fingerprint); err != nil {
		return domain.Host{}, err
	}
	hello, err := service.node.VerifyHostIdentity(ctx, session.hostID, nodeproto.HelloRequest{
		ExpectedInstallationID: session.installationID, ExpectedProfile: request.Profile,
		BusinessProtocol: nodeproto.ProtocolBusinessV1,
	})
	if err != nil {
		return domain.Host{}, err
	}
	installed := installResult{InstallationID: session.installationID, Profile: request.Profile,
		Version:       session.nodeVersion,
		ReleaseDigest: session.releaseDigest}
	if err := validateHello(hello, installed, "linux", session.architecture); err != nil {
		return domain.Host{}, err
	}
	if err := service.node.InitializeHost(ctx, session.hostID); err != nil {
		return domain.Host{}, nodeHostInitializationError(err)
	}
	var probe nodeproto.ProviderProbeResponse
	if err := service.node.Call(ctx, session.hostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodProviderProbe, "", nodeproto.EmptyRequest{}, &probe); err != nil {
		return domain.Host{}, nodeProviderProbeError(err)
	}
	if probe.ValidateFor(hello.Profile, hello.Capabilities) != nil || hello.Profile != request.Profile {
		return domain.Host{}, fmt.Errorf("Node Provider probe does not match pairing")
	}
	var health nodeproto.HealthResponse
	if err := service.node.Call(ctx, session.hostID, nodeproto.ProtocolMaintenanceV1,
		nodeproto.MethodHealth, "", nodeproto.EmptyRequest{}, &health); err != nil {
		return domain.Host{}, err
	}
	if !health.DaemonReady || !health.DriverReady || !health.JournalReady || !health.ReleaseReady ||
		!health.MeterReady || health.FreeStateBytes == 0 || !health.ClockSynchronized {
		return domain.Host{}, fmt.Errorf("Node health does not satisfy pairing requirements")
	}
	var enrolled domain.Host
	err = service.store.Write(ctx, func(tx *store.PlatformTx) error {
		current, err := tx.GetHost(ctx, session.hostID)
		if err != nil {
			return err
		}
		if !pairingHostCurrent(current, session) {
			return fmt.Errorf("%w: Host changed during pairing", store.ErrConflict)
		}
		if err := tx.DiscardHostSSHBootstrap(ctx, session.hostID); err != nil {
			return err
		}
		switch request.Profile {
		case domain.NodeProfilePVE:
			enrolled, err = tx.EnrollPVEHost(ctx, session.hostID, hello, probe)
		case domain.NodeProfileNativeQEMU:
			enrolled, err = tx.EnrollNativeHost(ctx, session.hostID, hello, probe)
		default:
			err = fmt.Errorf("%w: invalid Node profile", store.ErrInvalid)
		}
		if err != nil {
			return err
		}
		if err := tx.ActivateHostControlIdentity(ctx, session.hostID, session.pending.ID); err != nil {
			return err
		}
		return appendAudit(ctx, tx, session.audit, "host.enrollment.completed", enrolled)
	})
	if err == nil {
		service.observeEnrolledHost(ctx, enrolled)
	}
	return enrolled, err
}

func (service *Service) completePairedControlRepair(ctx context.Context, session *pairingSession,
	request nodepair.Completion) (domain.Host, error) {
	if err := service.node.WaitIdentity(ctx, session.hostID, session.installationID,
		session.pending.Fingerprint); err != nil {
		return domain.Host{}, err
	}
	hello, err := service.node.VerifyHostIdentity(ctx, session.hostID, nodeproto.HelloRequest{
		ExpectedInstallationID: session.installationID, ExpectedProfile: request.Profile,
		BusinessProtocol: nodeproto.ProtocolBusinessV1,
	})
	if err != nil {
		return domain.Host{}, err
	}
	var repaired domain.Host
	err = service.store.Write(ctx, func(tx *store.PlatformTx) error {
		current, err := tx.GetHost(ctx, session.hostID)
		if err != nil {
			return err
		}
		if !pairingHostCurrent(current, session) || validateExistingHello(current, hello) != nil {
			return fmt.Errorf("%w: Host changed during control identity pairing", store.ErrConflict)
		}
		active, pending, err := tx.SwitchHostControlIdentity(ctx, session.hostID,
			session.activeIdentity, session.pending.ID)
		if err != nil {
			return err
		}
		before, _ := json.Marshal(map[string]string{"fingerprint": active.Fingerprint})
		after, _ := json.Marshal(map[string]string{"fingerprint": pending.Fingerprint})
		if _, err := tx.AppendAudit(ctx, store.AuditCreate{
			RequestID: session.audit.RequestID, Actor: session.audit.Actor,
			Action:     "host.control_identity.repaired",
			Resource:   domain.ResourceRef{Kind: domain.ResourceKindHost, ID: strconv.FormatInt(int64(session.hostID), 10)},
			ProviderID: current.ProviderID, HostID: session.hostID, Before: before, After: after,
			Result: domain.AuditSucceeded,
		}); err != nil {
			return err
		}
		repaired, err = tx.GetHost(ctx, session.hostID)
		return err
	})
	if err == nil {
		service.node.Disconnect(session.hostID)
	}
	return repaired, err
}

func (service *Service) matchPairingLocked(hostID domain.HostID, purpose nodepair.Purpose,
	code string) (*pairingSession, error) {
	session := service.pairing
	normalized, ok := normalizePairingCode(code)
	if session == nil || !ok || hostID != session.hostID || purpose != session.purpose ||
		!time.Now().UTC().Before(session.expiresAt) {
		return nil, ErrPairingNotFound
	}
	digest := pairingCodeHash(normalized)
	if subtle.ConstantTimeCompare(digest[:], session.codeHash[:]) != 1 {
		return nil, ErrPairingNotFound
	}
	return session, nil
}

func pairingHostCurrent(host domain.Host, session *pairingSession) bool {
	if host.ID != session.hostID || host.Profile.ProviderKind() == "" {
		return false
	}
	if session.purpose == nodepair.PurposeEnroll {
		return host.Lifecycle == domain.HostLifecyclePending && host.InstallationID == ""
	}
	return host.Lifecycle == domain.HostLifecycleEnrolled &&
		host.InstallationID == session.installationID && host.Architecture == session.architecture &&
		host.Version == session.nodeVersion && host.ReleaseDigest == session.releaseDigest
}

func pairedIdentity(identity domain.HostControlIdentity) nodepair.Identity {
	return nodepair.Identity{Certificate: slices.Clone(identity.Certificate), Fingerprint: identity.Fingerprint,
		KeyFingerprint: identity.KeyFingerprint, ExpiresAt: identity.ExpiresAt}
}

func (service *Service) finishPairing(session *pairingSession, host domain.Host, completionErr error) {
	service.pairMu.Lock()
	defer service.pairMu.Unlock()
	if service.pairing == session {
		session.completing = false
		if completionErr == nil {
			completed := host
			session.completed = &completed
		}
		if !time.Now().UTC().Before(session.expiresAt) {
			if completionErr != nil && session.pending.ID != "" {
				service.revokePairingIdentity(session)
			}
			service.pairing = nil
		}
	}
}

func (service *Service) expirePairing(session *pairingSession) {
	service.pairMu.Lock()
	defer service.pairMu.Unlock()
	if service.pairing != session || session.completing || time.Now().UTC().Before(session.expiresAt) {
		return
	}
	if session.completed == nil && session.pending.ID != "" {
		service.revokePairingIdentity(session)
	}
	service.pairing = nil
}

func (service *Service) revokePairingIdentity(session *pairingSession) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := service.store.RevokePendingHostControlIdentity(ctx, session.hostID, session.pending.ID); err != nil {
		service.logger.Error("expired Node pairing identity could not be revoked",
			"host_id", session.hostID, "identity_id", session.pending.ID, "error", err)
	}
	service.node.Disconnect(session.hostID)
}

func (service *Service) closePairingLocked(ctx context.Context, session *pairingSession) error {
	if session.timer != nil {
		session.timer.Stop()
	}
	if session.completed == nil && session.pending.ID != "" {
		if err := service.store.RevokePendingHostControlIdentity(ctx, session.hostID, session.pending.ID); err != nil {
			return err
		}
		service.node.Disconnect(session.hostID)
	}
	if service.pairing == session {
		service.pairing = nil
	}
	return nil
}

func (service *Service) writePairingAudit(ctx context.Context, audit AuditContext, host domain.Host,
	action string, purpose nodepair.Purpose, architecture string, nodeVersion string,
	releaseDigest string, expiresAt time.Time) error {
	details := map[string]any{
		"host_id": host.ID, "purpose": purpose, "architecture": architecture,
		"version": nodeVersion, "release_digest": releaseDigest,
	}
	if !expiresAt.IsZero() {
		details["expires_at"] = expiresAt
	}
	after, err := json.Marshal(details)
	if err != nil {
		return err
	}
	return service.store.Write(ctx, func(tx *store.PlatformTx) error {
		_, err := tx.AppendAudit(ctx, store.AuditCreate{
			RequestID: audit.RequestID, Actor: audit.Actor, Action: action,
			Resource:   domain.ResourceRef{Kind: domain.ResourceKindHost, ID: strconv.FormatInt(int64(host.ID), 10)},
			ProviderID: host.ProviderID, HostID: host.ID, After: after, Result: domain.AuditSucceeded,
		})
		return err
	})
}

func newPairingCode() (string, error) {
	code := make([]byte, 10)
	upper := big.NewInt(int64(len(pairingAlphabet)))
	for index := range code {
		value, err := rand.Int(rand.Reader, upper)
		if err != nil {
			return "", fmt.Errorf("generate Node pairing code: %w", err)
		}
		code[index] = pairingAlphabet[value.Int64()]
	}
	return string(code), nil
}

func formatPairingCode(code string) string {
	return code[:5] + "-" + code[5:]
}

func normalizePairingCode(code string) (string, bool) {
	code = strings.ToUpper(strings.TrimSpace(code))
	code = strings.ReplaceAll(code, "-", "")
	if len(code) != 10 {
		return "", false
	}
	for _, character := range code {
		if !strings.ContainsRune(pairingAlphabet, character) {
			return "", false
		}
	}
	return code, true
}

func pairingCodeHash(code string) [sha256.Size]byte {
	return sha256.Sum256(append([]byte("virtoka:node-pairing:v1\x00"), []byte(code)...))
}

func safePanelOrigin(raw string) bool {
	parsed, err := url.Parse(raw)
	return err == nil && parsed.Scheme == "https" && parsed.Host != "" && parsed.User == nil &&
		parsed.Path == "" && parsed.RawQuery == "" && parsed.Fragment == ""
}
