package pve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// MountMedia attaches one catalog-owned PVE ISO to a stopped QEMU guest.
func (driver *Driver) MountMedia(ctx context.Context, request nodeproto.PVEMediaMountRequest) (nodeproto.PVEMediaResult, error) {
	if request.Validate() != nil {
		return nodeproto.PVEMediaResult{}, provider.ErrInvalidTarget
	}
	if err := driver.requireWriteReady(ctx); err != nil {
		return nodeproto.PVEMediaResult{}, err
	}
	base, config, err := driver.runtimeGuest(ctx, request.Target, request.Operation.BindingGeneration, true)
	if err != nil {
		return nodeproto.PVEMediaResult{}, err
	}
	found, size, err := driver.pveMediaContent(ctx, request.Source.Storage, request.Source.VolumeID)
	if err != nil {
		return nodeproto.PVEMediaResult{}, err
	}
	if !found || size != request.Source.SizeBytes {
		return nodeproto.PVEMediaResult{}, provider.ErrConfigChanged
	}
	device := pveMediaDevice(request.Slot)
	present, volumeID, err := pveConfiguredMedia(config, device)
	if err != nil {
		return nodeproto.PVEMediaResult{}, provider.ErrConfigChanged
	}
	if present {
		if volumeID != request.Source.VolumeID {
			return nodeproto.PVEMediaResult{}, provider.ErrConfigChanged
		}
		return pveMediaResult(config, request.Source.AssignmentID, request.Slot, volumeID, true), nil
	}
	if _, err := driver.run(ctx, []string{"set", base + "/config", "--" + device,
		request.Source.VolumeID + ",media=cdrom", "--digest", config.Digest,
		"--output-format", "json"}, nil); err != nil {
		return nodeproto.PVEMediaResult{}, errors.Join(provider.ErrWriteUncertain, err)
	}
	result, state, err := driver.ReconcileMediaMount(ctx, request)
	if err != nil || state != domain.OperationStateSucceeded {
		if err != nil {
			return nodeproto.PVEMediaResult{}, errors.Join(provider.ErrWriteUncertain, err)
		}
		return nodeproto.PVEMediaResult{}, fmt.Errorf("%w: PVE media mount readback", provider.ErrWriteUncertain)
	}
	return result, nil
}

// EjectMedia removes only the exact ISO fixed in the durable intent.
func (driver *Driver) EjectMedia(ctx context.Context, request nodeproto.PVEMediaEjectRequest) (nodeproto.PVEMediaResult, error) {
	if request.Validate() != nil {
		return nodeproto.PVEMediaResult{}, provider.ErrInvalidTarget
	}
	if err := driver.requireWriteReady(ctx); err != nil {
		return nodeproto.PVEMediaResult{}, err
	}
	base, config, err := driver.runtimeGuest(ctx, request.Target, request.Operation.BindingGeneration, true)
	if err != nil {
		return nodeproto.PVEMediaResult{}, err
	}
	device := pveMediaDevice(request.Slot)
	present, volumeID, err := pveConfiguredMedia(config, device)
	if err != nil || !present || volumeID != request.VolumeID {
		return nodeproto.PVEMediaResult{}, provider.ErrConfigChanged
	}
	if _, err := driver.run(ctx, []string{"set", base + "/config", "--delete", device,
		"--digest", config.Digest, "--output-format", "json"}, nil); err != nil {
		return nodeproto.PVEMediaResult{}, errors.Join(provider.ErrWriteUncertain, err)
	}
	result, state, err := driver.ReconcileMediaEject(ctx, request)
	if err != nil || state != domain.OperationStateSucceeded {
		if err != nil {
			return nodeproto.PVEMediaResult{}, errors.Join(provider.ErrWriteUncertain, err)
		}
		return nodeproto.PVEMediaResult{}, fmt.Errorf("%w: PVE media eject readback", provider.ErrWriteUncertain)
	}
	return result, nil
}

// ReconcileMediaMount observes the exact slot without replaying a write.
func (driver *Driver) ReconcileMediaMount(ctx context.Context, request nodeproto.PVEMediaMountRequest) (nodeproto.PVEMediaResult, domain.OperationState, error) {
	if request.Validate() != nil {
		return nodeproto.PVEMediaResult{}, domain.OperationStateUncertain, provider.ErrInvalidTarget
	}
	return driver.reconcileMedia(ctx, request.Target, request.Operation.BindingGeneration,
		request.Source.AssignmentID, request.Slot, request.Source.VolumeID, true)
}

// ReconcileMediaEject observes the exact slot without replaying a write.
func (driver *Driver) ReconcileMediaEject(ctx context.Context, request nodeproto.PVEMediaEjectRequest) (nodeproto.PVEMediaResult, domain.OperationState, error) {
	if request.Validate() != nil {
		return nodeproto.PVEMediaResult{}, domain.OperationStateUncertain, provider.ErrInvalidTarget
	}
	return driver.reconcileMedia(ctx, request.Target, request.Operation.BindingGeneration,
		request.AssignmentID, request.Slot, request.VolumeID, false)
}

func (driver *Driver) reconcileMedia(ctx context.Context, target nodeproto.ServerTarget, generation uint64,
	assignmentID string, slot uint8, volumeID string, wantedMounted bool) (nodeproto.PVEMediaResult, domain.OperationState, error) {
	_, config, err := driver.runtimeGuest(ctx, target, generation, false)
	if err != nil {
		return nodeproto.PVEMediaResult{}, domain.OperationStateUncertain, err
	}
	present, current, err := pveConfiguredMedia(config, pveMediaDevice(slot))
	if err != nil {
		return nodeproto.PVEMediaResult{}, domain.OperationStateUncertain, nil
	}
	switch {
	case wantedMounted && present && current == volumeID:
		return pveMediaResult(config, assignmentID, slot, volumeID, true), domain.OperationStateSucceeded, nil
	case wantedMounted && !present:
		return nodeproto.PVEMediaResult{}, domain.OperationStateFailed, nil
	case !wantedMounted && !present:
		return pveMediaResult(config, assignmentID, slot, "", false), domain.OperationStateSucceeded, nil
	case !wantedMounted && present && current == volumeID:
		return nodeproto.PVEMediaResult{}, domain.OperationStateFailed, nil
	default:
		return nodeproto.PVEMediaResult{}, domain.OperationStateUncertain, nil
	}
}

func pveMediaDevice(slot uint8) string {
	return "sata" + strconv.Itoa(int(slot))
}

func pveConfiguredMedia(config guestConfigView, device string) (bool, string, error) {
	raw, exists := config.Fields[device]
	if !exists {
		return false, "", nil
	}
	var value string
	if json.Unmarshal(raw, &value) != nil || strings.ContainsAny(value, "\x00\r\n") {
		return false, "", fmt.Errorf("PVE media configuration is invalid")
	}
	parts := strings.Split(value, ",")
	if len(parts) < 2 || !strings.Contains(parts[0], ":iso/") {
		return false, "", fmt.Errorf("PVE media configuration is invalid")
	}
	media := false
	for _, part := range parts[1:] {
		key, field, ok := strings.Cut(part, "=")
		if !ok || key == "" || field == "" {
			return false, "", fmt.Errorf("PVE media option is invalid")
		}
		if key == "media" {
			if media || field != "cdrom" {
				return false, "", fmt.Errorf("PVE media option is invalid")
			}
			media = true
		}
	}
	if !media {
		return false, "", fmt.Errorf("PVE media type is invalid")
	}
	return true, parts[0], nil
}

func pveMediaResult(config guestConfigView, assignmentID string, slot uint8,
	volumeID string, mounted bool) nodeproto.PVEMediaResult {
	return nodeproto.PVEMediaResult{AssignmentID: assignmentID, Slot: slot,
		VolumeID: volumeID, Mounted: mounted, ConfigurationDigest: config.Digest}
}
