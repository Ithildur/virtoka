package pve

import (
	"context"
	"strconv"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// ReconcileConfigure reads the original configuration intent without replaying
// its optimistic write. An unchanged revision proves that it was not applied;
// a mixed configuration remains an administrative decision.
func (driver *Driver) ReconcileConfigure(ctx context.Context, request nodeproto.PVEConfigureRequest) (
	nodeproto.PVEConfigureResult, domain.OperationState, error) {
	if request.Validate() != nil || request.Target.PVE == nil {
		return nodeproto.PVEConfigureResult{}, domain.OperationStateUncertain, provider.ErrInvalidTarget
	}
	target := request.Target.PVE
	base := "/nodes/" + driver.nodeName + "/" + string(target.GuestType) + "/" + strconv.FormatUint(uint64(target.VMID), 10)
	config, err := driver.readGuestConfig(ctx, base+"/config")
	if err != nil {
		return nodeproto.PVEConfigureResult{}, domain.OperationStateUncertain, err
	}
	lock, err := config.configLock()
	if err != nil || lock != "" {
		return nodeproto.PVEConfigureResult{}, domain.OperationStateUncertain, err
	}
	pending, err := driver.hasPendingConfiguration(ctx, base+"/pending")
	if err != nil || pending {
		return nodeproto.PVEConfigureResult{}, domain.OperationStateUncertain, err
	}
	if config.matches(request.Desired) {
		return nodeproto.PVEConfigureResult{ConfigurationDigest: config.Digest}, domain.OperationStateSucceeded, nil
	}
	if config.Digest == request.ExpectedDigest {
		return nodeproto.PVEConfigureResult{}, domain.OperationStateFailed, nil
	}
	return nodeproto.PVEConfigureResult{}, domain.OperationStateUncertain, nil
}
