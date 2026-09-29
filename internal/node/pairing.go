package node

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/controltls"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/nodepair"
	"golang.org/x/sys/unix"
)

type pairingArguments struct {
	panelOrigin    string
	purpose        nodepair.Purpose
	hostID         int64
	installationID string
	profile        domain.NodeProfile
	architecture   string
	releaseDigest  string
	files          controltls.NodeIdentityFiles
}

func runPairing(arguments []string, input io.Reader, output io.Writer) error {
	if len(arguments) > 0 && arguments[0] == "repair" {
		return runPairingRepair(arguments[1:], input, output)
	}
	if len(arguments) == 0 || (arguments[0] != "identity" && arguments[0] != "complete") {
		return fmt.Errorf("pairing requires identity, complete, or repair")
	}
	action := arguments[0]
	flags := flag.NewFlagSet("pairing "+action, flag.ContinueOnError)
	flags.SetOutput(output)
	panelOrigin := flags.String("panel-origin", "", "exact Panel HTTPS origin")
	purpose := flags.String("purpose", "", "enroll or control_repair")
	hostID := flags.Int64("host-id", 0, "platform Host identity")
	installationID := flags.String("installation-id", "", "fixed Node installation identity")
	releaseDigest := flags.String("release-digest", "", "signed release manifest digest")
	controlCA := flags.String("control-ca", "/etc/virtoka-node/control/ca.pem", "Panel control CA")
	controlIdentity := flags.String("control-identity", "/etc/virtoka-node/control/client.pem", "Node control identity bundle")
	prompt := flags.Bool("prompt", true, "prompt before reading the pairing code from stdin")
	if err := flags.Parse(arguments[1:]); err != nil || flags.NArg() != 0 {
		return fmt.Errorf("invalid Node pairing arguments")
	}
	parsed := pairingArguments{
		panelOrigin: *panelOrigin, purpose: nodepair.Purpose(*purpose), hostID: *hostID,
		installationID: *installationID, profile: domain.NodeProfile(buildProfile),
		architecture: runtime.GOARCH, releaseDigest: *releaseDigest,
		files: controltls.NodeIdentityFiles{CACertificate: *controlCA, Identity: *controlIdentity,
			PendingKey: filepath.Join(filepath.Dir(*controlIdentity), "client.next.key")},
	}
	if err := parsed.validate(); err != nil {
		return err
	}
	client, err := nodepair.NewClient(parsed.panelOrigin)
	if err != nil {
		return err
	}
	if *prompt {
		if _, err := fmt.Fprint(output, "Pairing code: "); err != nil {
			return err
		}
	}
	code, err := readPairingCode(bufio.NewReader(input))
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if action == "identity" {
		return pairNodeIdentity(ctx, client, parsed, code)
	}
	return completeNodePairing(ctx, client, parsed, code)
}

func runPairingRepair(arguments []string, input io.Reader, output io.Writer) error {
	flags := flag.NewFlagSet("pairing repair", flag.ContinueOnError)
	flags.SetOutput(output)
	panelOrigin := flags.String("panel-origin", "", "exact Panel HTTPS origin; defaults to the installed manual pairing origin")
	if err := flags.Parse(arguments); err != nil || flags.NArg() != 0 {
		return fmt.Errorf("invalid control repair arguments")
	}
	profileRaw, err := readNodeSetting("/etc/virtoka-node/profile", 32)
	if err != nil {
		return err
	}
	profile := domain.NodeProfile(profileRaw)
	if profile != domain.NodeProfile(buildProfile) {
		return fmt.Errorf("installed Node profile differs from this binary")
	}
	inspection, err := state.Inspect("/var/lib/virtoka-node/state", profile)
	if err != nil {
		return err
	}
	hostRaw, err := readNodeSetting("/etc/virtoka-node/host-id", 32)
	if err != nil {
		return err
	}
	hostID, err := strconv.ParseInt(hostRaw, 10, 64)
	if err != nil || hostID <= 0 {
		return fmt.Errorf("stored Panel Host ID is invalid")
	}
	origin := *panelOrigin
	if origin == "" {
		origin, err = readNodeSetting("/etc/virtoka-node/panel-origin", 1024)
		if err != nil {
			return err
		}
	}
	client, err := nodepair.NewClient(origin)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprint(output, "Pairing code: "); err != nil {
		return err
	}
	reader := bufio.NewReader(input)
	code, err := readPairingCode(reader)
	if err != nil {
		return err
	}
	pairing := pairingArguments{
		panelOrigin: origin, purpose: nodepair.PurposeControlRepair, hostID: hostID,
		installationID: inspection.Identity.InstallationID, profile: profile,
		architecture:  runtime.GOARCH,
		releaseDigest: inspection.Identity.ReleaseDigest,
		files: controltls.NodeIdentityFiles{
			CACertificate: "/etc/virtoka-node/control/ca.pem",
			Identity:      "/etc/virtoka-node/control/client.pem",
			PendingKey:    "/etc/virtoka-node/control/client.next.key",
		},
	}
	if err := pairing.validate(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	if err := pairNodeIdentity(ctx, client, pairing, code); err != nil {
		client, err = trustPairingCertificate(client, origin, input, reader, output, err)
		if err != nil {
			return err
		}
		if err := pairNodeIdentity(ctx, client, pairing, code); err != nil {
			return err
		}
	}
	if err := runSystemctl("restart", "virtoka-node.service"); err != nil {
		return err
	}
	return completeNodePairing(ctx, client, pairing, code)
}

func (arguments pairingArguments) validate() error {
	if arguments.hostID <= 0 || !safeNodeInstallationID(arguments.installationID) ||
		arguments.profile.ProviderKind() == "" ||
		(arguments.architecture != "amd64" && arguments.architecture != "arm64") ||
		!safeNodeReleaseDigest(arguments.releaseDigest) ||
		(arguments.purpose != nodepair.PurposeEnroll && arguments.purpose != nodepair.PurposeControlRepair) {
		return fmt.Errorf("invalid Node pairing arguments")
	}
	return nil
}

func pairNodeIdentity(ctx context.Context, client *nodepair.Client, arguments pairingArguments, code string) error {
	var csr []byte
	var keyFingerprint string
	if arguments.purpose == nodepair.PurposeEnroll {
		prepared, err := controltls.PrepareInitialHostIdentity(arguments.files, arguments.hostID)
		if err != nil {
			return err
		}
		csr, keyFingerprint = prepared.CSR, prepared.KeyFingerprint
	} else {
		prepared, err := controltls.PrepareHostIdentityRepair(arguments.files, arguments.hostID)
		if err != nil {
			return err
		}
		csr, keyFingerprint = prepared.CSR, prepared.KeyFingerprint
	}
	issued, err := client.Identity(ctx, nodepair.IdentityRequest{
		HostID: domain.HostID(arguments.hostID), Purpose: arguments.purpose, Code: code,
		InstallationID: arguments.installationID, Profile: arguments.profile,
		Architecture:  arguments.architecture,
		ReleaseDigest: arguments.releaseDigest, CSR: csr,
	})
	if err != nil {
		return err
	}
	if issued.KeyFingerprint != keyFingerprint {
		return fmt.Errorf("Panel paired a different Node control key")
	}
	if arguments.purpose == nodepair.PurposeEnroll {
		_, err = controltls.InstallInitialHostIdentity(arguments.files, arguments.hostID,
			issued.Certificate, issued.Fingerprint, issued.KeyFingerprint)
		return err
	}
	_, err = controltls.InstallHostIdentityRepair(arguments.files, arguments.hostID,
		issued.Certificate, issued.Fingerprint, issued.KeyFingerprint)
	return err
}

func completeNodePairing(ctx context.Context, client *nodepair.Client, arguments pairingArguments, code string) error {
	identity, err := controltls.InspectHostIdentity(arguments.files, arguments.hostID)
	if err != nil {
		return err
	}
	return client.Complete(ctx, nodepair.Completion{
		HostID: domain.HostID(arguments.hostID), Purpose: arguments.purpose, Code: code,
		InstallationID: arguments.installationID, Profile: arguments.profile,
		Architecture:  arguments.architecture,
		ReleaseDigest: arguments.releaseDigest, Fingerprint: identity.Fingerprint,
	})
}

func trustPairingCertificate(client *nodepair.Client, origin string, input io.Reader, reader *bufio.Reader, output io.Writer, cause error) (*nodepair.Client, error) {
	verification, ok := errors.AsType[*tls.CertificateVerificationError](cause)
	if !ok || len(verification.UnverifiedCertificates) == 0 {
		return nil, cause
	}
	terminal, ok := input.(*os.File)
	if !ok {
		return nil, cause
	}
	if _, err := unix.IoctlGetTermios(int(terminal.Fd()), unix.TCGETS); err != nil {
		return nil, cause
	}
	if err := confirmPairingCertificate(origin, verification, reader, output); err != nil {
		return nil, errors.Join(cause, err)
	}
	return client.WithTrustedCertificate(verification.UnverifiedCertificates[0]), nil
}

func confirmPairingCertificate(origin string, verification *tls.CertificateVerificationError, input *bufio.Reader, output io.Writer) error {
	certificate := verification.UnverifiedCertificates[0]
	if _, err := fmt.Fprintf(output, "Panel: %s\nCertificate verification failed: %v\nSHA-256: %x\nTrust this certificate for this pairing only? [y/N]: ",
		origin, verification.Err, sha256.Sum256(certificate.Raw)); err != nil {
		return err
	}
	line, err := input.ReadSlice('\n')
	if err != nil {
		return fmt.Errorf("read certificate trust confirmation: %w", err)
	}
	answer := strings.ToLower(strings.TrimSpace(string(line)))
	if answer != "y" && answer != "yes" {
		return fmt.Errorf("Panel HTTPS certificate was not trusted")
	}
	return nil
}

func readPairingCode(input *bufio.Reader) (string, error) {
	line, err := input.ReadSlice('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read pairing code: %w", err)
	}
	code := strings.TrimSpace(string(line))
	if len(line) > 64 || code == "" || len(code) > 16 || strings.ContainsAny(code, " \t\r\n") {
		return "", fmt.Errorf("pairing code is invalid")
	}
	return code, nil
}

func readNodeSetting(path string, maximum int64) (string, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 ||
		info.Size() <= 0 || info.Size() > maximum {
		return "", fmt.Errorf("stored Node setting %s is unsafe", filepath.Base(path))
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	value := strings.TrimSpace(string(raw))
	if value == "" || strings.ContainsAny(value, "\r\n") {
		return "", fmt.Errorf("stored Node setting %s is invalid", filepath.Base(path))
	}
	return value, nil
}
