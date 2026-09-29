package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
)

const ksmRunPath = "/sys/kernel/mm/ksm/run"

const (
	ksmService      = "ksm.service"
	ksmtunedService = "ksmtuned.service"
)

type ksmServices struct {
	policy string
	units  []string
}

func runKSM(arguments []string, output io.Writer) error {
	if len(arguments) != 1 || arguments[0] != "enable" && arguments[0] != "disable" {
		return fmt.Errorf("ksm requires enable or disable")
	}
	status, err := changeHostKSM(context.Background(), arguments[0] == "enable")
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(status)
}

func hostKSMPolicy(ctx context.Context, enabled *bool) (domain.HostKSMStatus, error) {
	status, err := inspectHostKSM(ctx)
	if err != nil || enabled == nil || ksmPolicyMatches(status, *enabled) {
		return status, err
	}
	if !status.Supported {
		return status, fmt.Errorf("KSM is not supported by this Host kernel")
	}
	action := "disable"
	if *enabled {
		action = "enable"
	}
	command := exec.CommandContext(ctx, "/usr/bin/systemd-run", "--quiet", "--wait", "--collect",
		"--property=Type=exec", "/opt/virtoka-node/current/virtoka-node-cli", "ksm", action)
	command.Stdout = io.Discard
	command.Stderr = io.Discard
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return status, ctx.Err()
		}
		return status, fmt.Errorf("fixed KSM helper failed")
	}
	status, err = inspectHostKSM(ctx)
	if err != nil {
		return status, err
	}
	if !ksmPolicyMatches(status, *enabled) {
		return status, fmt.Errorf("KSM service policy did not change")
	}
	return status, nil
}

func changeHostKSM(ctx context.Context, enabled bool) (domain.HostKSMStatus, error) {
	status, err := inspectHostKSM(ctx)
	if err != nil || ksmPolicyMatches(status, enabled) {
		return status, err
	}
	if !status.Supported {
		return status, fmt.Errorf("KSM is not supported by this Host kernel")
	}
	services, err := inspectKSMServices(ctx)
	if err != nil {
		return status, err
	}
	units := services.units
	action := "enable"
	if !enabled {
		action = "disable"
		slices.Reverse(units)
	}
	arguments := append([]string{action, "--now"}, units...)
	if err := runHostCommand(ctx, nil, "systemctl", arguments...); err != nil {
		return status, fmt.Errorf("apply KSM service policy: %w", err)
	}
	status, err = inspectHostKSM(ctx)
	if err != nil {
		return status, err
	}
	if !ksmPolicyMatches(status, enabled) {
		return status, fmt.Errorf("KSM service policy readback differs")
	}
	return status, nil
}

func inspectHostKSM(ctx context.Context) (domain.HostKSMStatus, error) {
	raw, err := os.ReadFile(ksmRunPath)
	if os.IsNotExist(err) {
		return domain.HostKSMStatus{}, nil
	}
	status := domain.HostKSMStatus{Supported: true}
	if err != nil {
		return status, fmt.Errorf("read KSM kernel state: %w", err)
	}
	switch strings.TrimSpace(string(raw)) {
	case "0":
	case "1":
		status.Running = true
	case "2":
	default:
		return status, fmt.Errorf("KSM kernel state is invalid")
	}
	services, err := inspectKSMServices(ctx)
	if err != nil {
		return status, err
	}
	status.Enabled, err = systemdUnitEnabled(ctx, services.policy)
	return status, err
}

func inspectKSMServices(ctx context.Context) (ksmServices, error) {
	ksm, err := systemdUnitExists(ctx, ksmService)
	if err != nil {
		return ksmServices{}, err
	}
	ksmtuned, err := systemdUnitExists(ctx, ksmtunedService)
	if err != nil {
		return ksmServices{}, err
	}
	return selectKSMServices(ksm, ksmtuned)
}

func selectKSMServices(ksmAvailable, ksmtunedAvailable bool) (ksmServices, error) {
	if ksmtunedAvailable {
		units := []string{ksmtunedService}
		if ksmAvailable {
			units = []string{ksmService, ksmtunedService}
		}
		return ksmServices{policy: ksmtunedService, units: units}, nil
	}
	if ksmAvailable {
		return ksmServices{policy: ksmService, units: []string{ksmService}}, nil
	}
	return ksmServices{}, fmt.Errorf("KSM service is not installed")
}

func ksmPolicyMatches(status domain.HostKSMStatus, enabled bool) bool {
	return status.Enabled == enabled && (enabled || !status.Running)
}

func systemdUnitExists(ctx context.Context, unit string) (bool, error) {
	command := exec.CommandContext(ctx, "/usr/bin/systemctl", "show", "--property=LoadState", "--value", "--", unit)
	raw, err := command.Output()
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err != nil {
		return false, fmt.Errorf("inspect %s load state: %w", unit, err)
	}
	switch state := strings.TrimSpace(string(raw)); state {
	case "not-found":
		return false, nil
	case "loaded", "masked":
		return true, nil
	default:
		return false, fmt.Errorf("%s load state is unavailable: %s", unit, state)
	}
}

func systemdUnitEnabled(ctx context.Context, unit string) (bool, error) {
	command := exec.CommandContext(ctx, "/usr/bin/systemctl", "is-enabled", "--", unit)
	raw, err := command.Output()
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	enabled, err := systemdEnablement(raw, err)
	if err != nil {
		return false, fmt.Errorf("inspect %s enablement: %w", unit, err)
	}
	return enabled, nil
}

// is-enabled uses exit status 1 both for disabled units and query failures.
// Only an explicit unit state proves that the policy is disabled.
func systemdEnablement(raw []byte, commandErr error) (bool, error) {
	switch strings.TrimSpace(string(raw)) {
	case "enabled", "enabled-runtime", "static", "alias", "indirect", "generated":
		if commandErr == nil {
			return true, nil
		}
	case "disabled", "masked", "masked-runtime", "linked", "linked-runtime", "transient":
		if exit, ok := errors.AsType[*exec.ExitError](commandErr); ok && exit.ExitCode() == 1 {
			return false, nil
		}
	}
	if commandErr != nil {
		return false, commandErr
	}
	return false, fmt.Errorf("systemd unit enablement is invalid")
}
