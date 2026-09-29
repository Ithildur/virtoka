package enrollment

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/store"
	releasepkg "github.com/Ithildur/virtoka/internal/release"
	"github.com/pkg/sftp"
)

// RepairControlIdentity replaces a lost or expired Host leaf certificate over
// the already pinned root SSH boundary. It neither upgrades the Node release
// nor probes the local Provider.
func (service *Service) RepairControlIdentity(ctx context.Context, hostID domain.HostID,
	installerRelease string, credential BootstrapCredential, audit AuditContext) (hostResult domain.Host, resultErr error) {
	if err := validateAudit(audit); err != nil {
		return domain.Host{}, err
	}
	lock := service.hostLock(hostID)
	lock.Lock()
	defer lock.Unlock()
	if service.pairingOpenFor(hostID) {
		return domain.Host{}, fmt.Errorf("%w: manual pairing is active for this Host", store.ErrConflict)
	}
	repairContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), service.config.InstallTimeout)
	defer cancel()

	secret, auth, err := bootstrapAuth(credential)
	if err != nil {
		return domain.Host{}, err
	}
	defer clear(secret)
	host, err := service.store.GetHost(repairContext, hostID)
	if err != nil {
		return domain.Host{}, err
	}
	if !repairableControlHost(host) {
		return domain.Host{}, fmt.Errorf("%w: Host is not eligible for control identity repair", store.ErrConflict)
	}
	imported, err := service.store.GetRelease(repairContext, installerRelease)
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
	issued, err := service.config.ControlAuthority.IssueHost(int64(hostID))
	if err != nil {
		return domain.Host{}, err
	}
	defer clear(issued.PrivateKey)
	repair, err := service.store.CreatePendingHostControlRepair(repairContext, hostID,
		issued.Fingerprint, issued.KeyFingerprint, issued.Serial, issued.ExpiresAt, issued.Certificate)
	if err != nil {
		return domain.Host{}, err
	}
	service.node.Disconnect(hostID)

	bootstrap, err := dialBootstrap(repairContext, host, pinnedKey, auth)
	if err != nil {
		return domain.Host{}, err
	}
	defer bootstrap.Close()
	osName, architecture, err := remoteTarget(repairContext, bootstrap)
	if err != nil {
		return domain.Host{}, err
	}
	if osName != host.OperatingSystem || architecture != host.Architecture {
		return domain.Host{}, fmt.Errorf("%w: SSH target differs from the enrolled Host", store.ErrConflict)
	}
	installer, err := imported.Manifest.InstallerFor(osName, architecture)
	if err != nil {
		return domain.Host{}, err
	}
	client, err := sftp.NewClient(bootstrap, sftp.MaxPacket(32<<10))
	if err != nil {
		return domain.Host{}, fmt.Errorf("open fixed control repair SFTP channel")
	}
	defer client.Close()
	staging, err := openRemoteStaging(client)
	if err != nil {
		return domain.Host{}, err
	}
	defer func() {
		resultErr = errors.Join(resultErr, staging.Close())
	}()
	controlBundle := append(bytes.Clone(issued.Certificate), issued.PrivateKey...)
	defer clear(controlBundle)
	for _, upload := range []struct {
		name string
		raw  []byte
	}{
		{"control-ca.pem", service.config.ControlCACertificate},
		{"control-client.pem", controlBundle},
	} {
		if err := uploadBytes(client, filepath.Join(staging.Path(), upload.name), upload.raw, 0o600); err != nil {
			return domain.Host{}, err
		}
	}
	if err := uploadFile(client, service.artifactPath(installer),
		filepath.Join(staging.Path(), installer.File), 0o700); err != nil {
		return domain.Host{}, err
	}
	output, err := runFixed(repairContext, bootstrap,
		controlRepairCommand(staging.Path(), installer, host), 16<<10)
	if err != nil {
		return domain.Host{}, fmt.Errorf("verified Node control repair failed")
	}
	result, err := parseControlRepairResult(output)
	if err != nil || result.InstallationID != host.InstallationID || result.Profile != host.Profile {
		return domain.Host{}, fmt.Errorf("Node control repair result differs from the enrolled Host")
	}
	if err := service.node.WaitIdentity(repairContext, hostID, host.InstallationID,
		repair.Pending.Fingerprint); err != nil {
		return domain.Host{}, err
	}
	hello, err := service.node.VerifyHostIdentity(repairContext, hostID, nodeproto.HelloRequest{
		ExpectedInstallationID: host.InstallationID, ExpectedProfile: host.Profile,
		BusinessProtocol: nodeproto.ProtocolBusinessV1,
	})
	if err != nil {
		return domain.Host{}, err
	}
	if err := validateExistingHello(host, hello); err != nil {
		return domain.Host{}, err
	}
	if err := staging.Close(); err != nil {
		return domain.Host{}, err
	}
	_ = client.Close()
	_ = bootstrap.Close()
	clear(secret)

	var repaired domain.Host
	err = service.store.Write(repairContext, func(tx *store.PlatformTx) error {
		current, err := tx.GetHost(repairContext, hostID)
		if err != nil {
			return err
		}
		if current.Lifecycle != host.Lifecycle || current.InstallationID != host.InstallationID ||
			current.Version != host.Version || current.ReleaseDigest != host.ReleaseDigest {
			return fmt.Errorf("%w: Host changed during control identity repair", store.ErrConflict)
		}
		active, pending, err := tx.SwitchHostControlIdentity(repairContext, hostID,
			repair.Active.ID, repair.Pending.ID)
		if err != nil {
			return err
		}
		before, err := json.Marshal(map[string]string{"fingerprint": active.Fingerprint})
		if err != nil {
			return err
		}
		after, err := json.Marshal(map[string]string{"fingerprint": pending.Fingerprint})
		if err != nil {
			return err
		}
		if _, err := tx.AppendAudit(repairContext, store.AuditCreate{
			RequestID: audit.RequestID, Actor: audit.Actor, Action: "host.control_identity.repaired",
			Resource:   domain.ResourceRef{Kind: domain.ResourceKindHost, ID: fmt.Sprint(hostID)},
			ProviderID: host.ProviderID, HostID: hostID, Before: before, After: after,
			Result: domain.AuditSucceeded,
		}); err != nil {
			return err
		}
		repaired, err = tx.GetHost(repairContext, hostID)
		return err
	})
	if err != nil {
		return domain.Host{}, err
	}
	service.node.Disconnect(hostID)
	return repaired, nil
}

func repairableControlHost(host domain.Host) bool {
	return host.Lifecycle == domain.HostLifecycleEnrolled &&
		host.HostKeyState == domain.HostKeyConfirmed && host.InstallationID != "" && host.SSHHostKey != "" &&
		host.OperatingSystem == "linux" && (host.Architecture == "amd64" || host.Architecture == "arm64") &&
		host.Profile.ProviderKind() != "" && host.Version != "" && host.ReleaseDigest != ""
}

func validateExistingHello(host domain.Host, hello nodeproto.HelloResponse) error {
	if hello.Validate() != nil || hello.InstallationID != host.InstallationID || hello.Profile != host.Profile ||
		hello.OperatingSystem != host.OperatingSystem || hello.Architecture != host.Architecture ||
		hello.Version != host.Version ||
		hello.ReleaseDigest != host.ReleaseDigest || hello.BusinessProtocol != nodeproto.ProtocolBusinessV1 ||
		!hello.Capabilities.ContainsAll(host.Capabilities) {
		return fmt.Errorf("Node hello differs from the enrolled Host")
	}
	return nil
}

func controlRepairCommand(staging string, installer releasepkg.Artifact, host domain.Host) string {
	digest := strings.TrimPrefix(installer.SHA256, "sha256:")
	return fmt.Sprintf("cd -- %s && test \"$(stat -c %%s -- %s)\" = %d && test \"$(sha256sum %s | cut -d ' ' -f1)\" = %s && exec /bin/bash ./%s repair-control %s %s %s control-ca.pem control-client.pem",
		shellQuote(staging), shellQuote(installer.File), installer.Size,
		shellQuote(installer.File), shellQuote(digest), shellQuote(installer.File),
		shellQuote(staging), shellQuote(string(host.Profile)), shellQuote(host.InstallationID))
}

type controlRepairResult struct {
	InstallationID string             `json:"installation_id"`
	Profile        domain.NodeProfile `json:"profile"`
}

func parseControlRepairResult(raw []byte) (controlRepairResult, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var result controlRepairResult
	if err := decoder.Decode(&result); err != nil ||
		!errors.Is(decoder.Decode(&struct{}{}), io.EOF) ||
		!safeInstallationID(result.InstallationID) || result.Profile.ProviderKind() == "" {
		return controlRepairResult{}, fmt.Errorf("Node control repair returned invalid result")
	}
	return result, nil
}
