package dispatch

import (
	"context"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// Operation completion always requires a full inventory.
func readInventory(ctx context.Context, platform *store.Platform, node NodeCaller,
	hostID domain.HostID, request nodeproto.InventoryRequest) (store.InventorySnapshot, error) {
	host, err := platform.GetHost(ctx, hostID)
	if err != nil {
		return store.InventorySnapshot{}, err
	}
	bindings, err := platform.PrepareInventory(ctx, host, &request)
	if err != nil {
		return store.InventorySnapshot{}, err
	}
	inventory := store.InventorySnapshot{Bindings: bindings}
	err = node.Call(ctx, hostID, nodeproto.ProtocolBusinessV1, nodeproto.MethodInventoryGet,
		"", request, &inventory.InventoryResponse)
	if err != nil {
		return store.InventorySnapshot{}, err
	}
	if inventory.Profile != host.Profile || inventory.NativeStatus != nil {
		return store.InventorySnapshot{}, fmt.Errorf("unexpected operation inventory profile or scope")
	}
	return inventory, nil
}
