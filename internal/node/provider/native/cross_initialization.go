package native

import (
	"context"

	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

func (driver *Driver) crossMigrationInitialization(ctx context.Context, request nodeproto.CrossMigrationDestinationRequest,
	provision nodeproto.NativeProvisionRequest) ([]byte, error) {
	transfer := request.Source.Initialization
	object := transfer.Destination.Native
	if object == nil || driver.verifyMigrationObject(ctx, *object, transfer.Manifest) != nil {
		return nil, provider.ErrConfigChanged
	}
	return driver.networkSeed(*object.Location, object.ObjectPath, provision.NICs)
}
