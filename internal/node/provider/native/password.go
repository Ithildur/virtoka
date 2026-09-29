package native

import (
	"bytes"
	"errors"
	"fmt"
	"github.com/Ithildur/virtoka/internal/node/guestinit"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/kdomanski/iso9660"
)

func (driver *Driver) preparePasswordSeed(config domainConfig, request nodeproto.PasswordResetRequest) error {
	target := request.NativeSeed
	if target == nil || config.CloudInit == nil || config.CloudInit.ObjectID != target.ObjectPath ||
		config.CloudInit.Serial != target.VolumeID {
		return provider.ErrConfigChanged
	}
	path, err := driver.storage.Path(target.Location, target.ObjectPath)
	if err != nil || path != config.CloudInit.Path {
		return provider.ErrConfigChanged
	}
	file, err := driver.storage.Open(target.Location, target.ObjectPath, false)
	if err != nil {
		return fmt.Errorf("open password initialization image")
	}
	defer file.Close()
	image, err := iso9660.OpenImage(file)
	if err != nil {
		return fmt.Errorf("read password initialization image")
	}
	seed, err := guestinit.Password(image, request.Target.Native.DomainUUID+"-password-"+string(request.Operation.OperationID), request.Username, request.Password)
	if errors.Is(err, guestinit.ErrUnsupported) {
		return provider.ErrCapabilityMissing
	}
	if err != nil {
		return err
	}
	defer clear(seed)
	if err := driver.storage.Replace(target.Location, target.ObjectPath, bytes.NewReader(seed), uint64(len(seed))); err != nil {
		return fmt.Errorf("replace password initialization image")
	}
	return nil
}
