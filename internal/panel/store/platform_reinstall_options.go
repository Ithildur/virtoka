package store

import (
	"cmp"
	"context"
	"database/sql"
	"slices"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// ReinstallImages contains only the system choices and default relevant to the Server.
type ReinstallImages struct {
	Items           []InstallImageOption `json:"items"`
	DefaultTimezone string               `json:"default_timezone"`
}

// ServerReinstallImages evaluates the current entitlement and replacement target.
func (s *Platform) ServerReinstallImages(ctx context.Context, serverID domain.ServerID) (ReinstallImages, error) {
	return s.reinstallImages(ctx, []domain.ServerID{serverID})
}

// CommonReinstallImages returns only choices valid for every selected Server.
func (s *Platform) CommonReinstallImages(ctx context.Context, serverIDs []domain.ServerID) ([]InstallImageOption, error) {
	if len(serverIDs) == 0 || len(serverIDs) > 50 {
		return nil, ErrInvalid
	}
	result, err := s.reinstallImages(ctx, serverIDs)
	if err != nil {
		return nil, err
	}
	items := result.Items
	slices.SortFunc(items, func(a, b InstallImageOption) int {
		if order := cmp.Compare(a.Name, b.Name); order != 0 {
			return order
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return items, nil
}

func (s *Platform) reinstallImages(ctx context.Context, serverIDs []domain.ServerID) (ReinstallImages, error) {
	result := ReinstallImages{Items: []InstallImageOption{}}
	tx, err := s.db.begin(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return result, err
	}
	defer rollback(tx)
	now := time.Now().UTC()
	targets := make(map[domain.ServerID]reinstallEligibility, len(serverIDs))
	var allowed []string
	for i, id := range serverIDs {
		if _, seen := targets[id]; seen {
			return result, ErrInvalid
		}
		target, err := readReinstallEligibility(ctx, tx, now, id)
		if err != nil {
			return result, err
		}
		targets[id] = target
		ids := target.Plan.SystemImages.AllowedImageIDs
		if i == 0 {
			allowed = slices.Clone(ids)
		} else {
			allowed = slices.DeleteFunc(allowed, func(id string) bool { return !slices.Contains(ids, id) })
		}
	}
	if len(serverIDs) == 1 {
		host, err := getPlatformHost(ctx, tx, targets[serverIDs[0]].HostID)
		if err != nil {
			return result, err
		}
		result.DefaultTimezone = host.GuestTimezone
	}
	type location struct {
		host    domain.HostID
		storage domain.StorageRef
		kind    domain.ServerKind
	}
	images := make(map[location][]installationCandidate)
	for i, id := range serverIDs {
		if len(allowed) == 0 {
			break
		}
		target := targets[id]
		base, machines, err := target.delivery(ctx, tx, id)
		if err != nil {
			return result, err
		}
		key := location{target.HostID, base.StorageRef(), target.Kind}
		candidates, found := images[key]
		if !found {
			intent := domain.ProvisionServerIntent{ProviderID: target.ProviderID, HostID: target.HostID}
			candidates, err = installationCandidates(ctx, tx, allowed, intent, base)
			if err != nil {
				return result, err
			}
			images[key] = candidates
		}
		options, err := installImageOptions(candidates, base, func(spec domain.ProvisioningProfileSpec, copy provisionImageCopy) (domain.GuestImageContract, error) {
			_, err := target.checkReplacement(spec, machines, copy)
			return copy.Guest, err
		})
		if err != nil {
			return result, err
		}
		if i == 0 {
			result.Items = options
		} else {
			present := make(map[string]InstallImageOption, len(options))
			for _, item := range options {
				present[item.ID] = item
			}
			common := result.Items[:0]
			for _, item := range result.Items {
				if other, ok := present[item.ID]; ok {
					item.SSHKeySupported = item.SSHKeySupported && other.SSHKeySupported
					common = append(common, item)
				}
			}
			result.Items = common
		}
		if len(result.Items) == 0 {
			break
		}
	}
	result.Items = distinctImageNames(result.Items)
	return result, tx.Commit()
}
