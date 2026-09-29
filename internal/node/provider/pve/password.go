package pve

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/Ithildur/virtoka/internal/node/guestinit"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/kdomanski/iso9660"
)

func (driver *Driver) preparePasswordInitialization(ctx context.Context, request nodeproto.PasswordResetRequest) (bool, error) {
	base := "/nodes/" + driver.nodeName + "/qemu/" + strconv.FormatUint(uint64(request.Target.PVE.VMID), 10)
	config, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return false, err
	}
	runner, supported := driver.initializationRunner(config)
	if !supported {
		return false, nil
	}
	raw, err := runner.ReadInitialization(ctx, driver.nodeName, request.Target.PVE.VMID, config.Digest)
	if err != nil {
		return false, err
	}
	defer clear(raw)
	image, err := iso9660.OpenImage(bytes.NewReader(raw))
	if err != nil {
		return false, fmt.Errorf("read PVE initialization image")
	}
	seed, err := guestinit.Password(image, string(request.Target.ServerID)+"-password-"+string(request.Operation.OperationID), request.Username, request.Password)
	if errors.Is(err, guestinit.ErrUnsupported) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer clear(seed)
	if err := runner.WriteInitialization(ctx, driver.nodeName, request.Target.PVE.VMID, config.Digest, seed); err != nil {
		return false, err
	}
	return true, nil
}
