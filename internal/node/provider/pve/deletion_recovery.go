package pve

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// ObserveBackupDelete checks the pinned local archive and active storage workers
// without issuing a delete. Remote repositories use their existing reconciliation.
func (driver *Driver) ObserveBackupDelete(ctx context.Context, request nodeproto.BackupDeleteRequest) (nodeproto.LifecycleObservation, error) {
	observation := nodeproto.LifecycleObservation{Power: domain.PowerStateUnknown}
	if request.Validate() != nil || request.Profile != domain.NodeProfilePVE ||
		request.Repository.Driver != domain.BackupRepositoryProviderStorage || request.Repository.NeedsSecrets() {
		return observation, provider.ErrInvalidTarget
	}
	// PVE's active list also contains recently finished tasks. Paginate instead
	// of assuming that the default first page includes every running worker.
	for start := 0; ; start += 100 {
		raw, err := driver.get(ctx, "/nodes/"+driver.nodeName+"/tasks", "--source", "active", "--typefilter", "imgdel", "--start", strconv.Itoa(start), "--limit", "100")
		if err != nil {
			return observation, err
		}
		var tasks []struct {
			Reference string `json:"upid"`
			Type      string `json:"type"`
			Status    string `json:"status"`
			ID        string `json:"id"`
		}
		if decodeData(raw, &tasks) != nil {
			return observation, fmt.Errorf("invalid PVE storage task list")
		}
		for _, task := range tasks {
			if task.ID != request.Repository.PVEStorage && !strings.HasSuffix(task.ID, "@"+request.Repository.PVEStorage) {
				continue
			}
			if task.Status == "RUNNING" || task.Status == "" {
				observation.Active = true
				observation.Tasks = append(observation.Tasks, nodeproto.LifecycleTask{Reference: task.Reference, Type: task.Type, Active: true})
			}
		}
		if len(tasks) < 100 {
			break
		}
	}
	if observation.Active {
		return observation, nil
	}
	found, err := driver.verifyBackupDeleteTarget(ctx, request)
	observation.Exists = found
	if found {
		observation.Revision = request.Digest
	}
	return observation, err
}
