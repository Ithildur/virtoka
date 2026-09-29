package node

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/meter"
	"github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/node/update"
)

func safeNodeInstallationID(value string) bool {
	if !strings.HasPrefix(value, "installation_") || len(value) != len("installation_")+32 {
		return false
	}
	_, err := hex.DecodeString(strings.TrimPrefix(value, "installation_"))
	return err == nil
}

func safeNodeReleaseDigest(value string) bool {
	if !strings.HasPrefix(value, "sha256:") || len(value) != len("sha256:")+64 {
		return false
	}
	_, err := hex.DecodeString(strings.TrimPrefix(value, "sha256:"))
	return err == nil
}

func runTrustInit(arguments []string) error {
	flags := flag.NewFlagSet("trust-init", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	keyPath := flags.String("key", "", "verified release public key")
	statePath := flags.String("state", "/etc/virtoka-node/release-trust.json", "atomic release trust state")
	sequence := flags.Uint64("sequence", 0, "release trust sequence")
	if err := flags.Parse(arguments); err != nil || flags.NArg() != 0 || *keyPath == "" || *sequence == 0 {
		return fmt.Errorf("invalid trust initialization arguments")
	}
	return update.InitializeTrust(*keyPath, *statePath, *sequence)
}

func runCandidate(arguments []string, version string) error {
	profile := domain.NodeProfile(buildProfile)
	flags := flag.NewFlagSet("candidate", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	statePath := flags.String("state", "/var/lib/virtoka-node/state", "fixed Node state directory")
	meterPath := flags.String("meter-store", "/var/lib/virtoka-node/meter", "fixed Meter database directory")
	updateID := flags.String("update-id", "", "active release update identity")
	releaseDigest := flags.String("release-digest", "", "candidate release digest")
	driverFlags := addDriverFlags(flags)
	if err := flags.Parse(arguments); err != nil || flags.NArg() != 0 || *updateID == "" ||
		*releaseDigest == "" || driverFlags.Validate() != nil {
		return fmt.Errorf("invalid candidate arguments")
	}
	inspection, err := state.Inspect(*statePath, profile)
	if err != nil {
		return err
	}
	if inspection.Update == nil || inspection.Update.ID != *updateID ||
		inspection.Update.CandidateDigest != *releaseDigest ||
		inspection.Update.CandidateVersion != version ||
		(inspection.Update.State != state.ReleaseUpdateStaged &&
			inspection.Update.State != state.ReleaseUpdateCandidateHealthy) {
		return fmt.Errorf("candidate does not match the durable update journal")
	}
	if err := meter.Inspect(*meterPath, inspection.Identity.InstallationID); err != nil {
		return err
	}
	driver, err := newProfileDriver(driverFlags, *statePath)
	if err != nil {
		return err
	}
	supported := profileCapabilities()
	if len(supported) == 0 || supported.Validate() != nil {
		return fmt.Errorf("candidate release capability contract is invalid")
	}
	probeContext, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	probe, err := driver.ProviderProbe(probeContext)
	if err != nil {
		return err
	}
	if probe.ValidateFor(profile, supported) != nil {
		return fmt.Errorf("candidate Provider probe exceeds the release capability contract")
	}
	return json.NewEncoder(os.Stdout).Encode(update.CandidateHealth{
		UpdateID: *updateID, ReleaseDigest: *releaseDigest,
		Profile: profile, Capabilities: supported, DriverReady: true, JournalReady: true,
	})
}
