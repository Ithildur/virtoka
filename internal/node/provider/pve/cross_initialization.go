package pve

import (
	"bytes"
	"context"
	"os"
	"strings"

	"github.com/Ithildur/virtoka/internal/node/guestinit"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/kdomanski/iso9660"
)

func (driver *Driver) initializeCrossMigration(ctx context.Context, request nodeproto.CrossMigrationDestinationRequest, base string) error {
	transfer := request.Source.Initialization
	path, err := driver.pveDataTransferPath(*transfer.Destination.PVE)
	if err != nil {
		return err
	}
	manifest, err := inspectPortableSpool(ctx, path, "initialization", transfer.Manifest.SizeBytes)
	if err != nil || manifest.Digest != transfer.Manifest.Digest {
		return provider.ErrConfigChanged
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	defer clear(raw)
	image, err := iso9660.OpenImage(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	seed, err := guestinit.Network(image, initializationNICs(request.PVE.NICs), true, 0)
	if err != nil {
		return err
	}
	defer clear(seed)
	config, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return err
	}
	if _, err := config.crossMigrationInitialized(request.Source.ParentOperationID, request.Source.ReplacementTarget,
		request.Source.CurrentGeneration+1); err != nil {
		return err
	}
	runner, ok := driver.initializationRunner(config)
	if !ok {
		return provider.ErrCapabilityMissing
	}
	if err := runner.WriteInitialization(ctx, driver.nodeName, request.Source.ReplacementTarget.PVE.VMID, config.Digest, seed); err != nil {
		return err
	}
	// Disk presence alone cannot prove that the transferred seed was written.
	// Publish completion only after the write; observation never repairs it.
	tags := append(ordinaryPVETagList(config.Tags), crossMigrationTag(request.Source.ParentOperationID,
		request.Source.ReplacementTarget, request.Source.CurrentGeneration+1)+"_ready")
	_, err = driver.run(ctx, []string{"set", base + "/config", "--digest", config.Digest,
		"--tags", strings.Join(tags, ";"), "--output-format", "json"}, nil)
	return err
}
