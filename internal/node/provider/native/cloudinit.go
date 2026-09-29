package native

import (
	"errors"
	"fmt"

	"github.com/Ithildur/virtoka/internal/node/guestinit"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/kdomanski/iso9660"
)

// buildCloudInitSeed creates the boot-time desired-state channel from reserved
// NIC/IPAM facts. The stable incarnation instance-id is intentionally separate
// from seed contents so a future stopped-guest refresh can change networking
// without replaying unrelated once-per-instance modules. Initial credentials
// are part of this first-boot contract. Password updates have a separate,
// restricted initialization identity and also attempt online Guest Agent use.
func buildCloudInitSeed(request nodeproto.NativeProvisionRequest) (seed []byte, err error) {
	if request.Validate() != nil {
		return nil, fmt.Errorf("Native cloud-init request is invalid")
	}
	return guestinit.BuildWithTimezone(request.Operation, request.Target, request.Name, request.NICs,
		request.OS.Initialization, request.Access, request.InitialCredential, request.Timezone)
}

func (driver *Driver) buildNICChangeSeed(request nodeproto.ServerNICChangeRequest, applied bool) ([]byte, error) {
	if request.Validate() != nil || request.NativeSeed == nil || !request.Change.UpdatesGuestNetwork() {
		return nil, fmt.Errorf("Native NIC change seed request is invalid")
	}
	runtimeNICs := request.NativeSeed.After
	if !applied {
		runtimeNICs = request.NativeSeed.Before
	}
	nics := make([]nodeproto.NativeProvisionNIC, 0, len(runtimeNICs))
	for _, nic := range runtimeNICs {
		nics = append(nics, nodeproto.NativeProvisionNIC(nic))
	}
	volume := request.NativeSeed.Volume
	return driver.networkSeed(volume.Location, volume.ObjectPath, nics)
}

func (driver *Driver) networkSeed(location nodeproto.NativeStorageTarget, object string, nics []nodeproto.NativeProvisionNIC) ([]byte, error) {
	file, err := driver.storage.Open(location, object, false)
	if err != nil {
		return nil, fmt.Errorf("open Native initialization image")
	}
	defer file.Close()
	current, err := iso9660.OpenImage(file)
	if err != nil {
		return nil, fmt.Errorf("read Native initialization image")
	}
	seed, err := guestinit.Network(current, nics, true, 0)
	if errors.Is(err, guestinit.ErrUnsupported) {
		return nil, provider.ErrCapabilityMissing
	}
	return seed, err
}

func buildRescueInitSeed(request nodeproto.NativeRescueRequest) ([]byte, error) {
	if request.Validate() != nil {
		return nil, fmt.Errorf("Native rescue initialization request is invalid")
	}
	name := "rescue-" + string(request.Target.ServerID)
	if len(name) > 63 {
		name = name[:63]
	}
	return guestinit.Build(request.Operation, request.Target, name, request.NICs, request.Image.Initialization, nil, request.InitialCredential)
}
