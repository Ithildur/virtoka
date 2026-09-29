package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/Ithildur/virtoka/internal/domain"
)

// InstallImageOption exposes only the image identity needed by the installer.
type InstallImageOption struct {
	ID                string               `json:"id"`
	Name              string               `json:"name"`
	OSFamily          domain.GuestOSFamily `json:"os_family"`
	TimezoneSupported bool                 `json:"timezone_supported"`
	SSHKeySupported   bool                 `json:"ssh_key_supported"`
}

// InstallationImages lists allowed images with a Host-accessible copy or source.
func (s *Platform) InstallationImages(ctx context.Context, hostID domain.HostID, kind domain.ServerKind,
	planID domain.PlanRevisionID, storageID string) ([]InstallImageOption, error) {
	return s.installationImages(ctx, hostID, kind, planID, storageID, false)
}

func (s *Platform) installationImages(ctx context.Context, hostID domain.HostID, kind domain.ServerKind,
	planID domain.PlanRevisionID, storageID string, pinned bool) ([]InstallImageOption, error) {
	if storageID == "" {
		return nil, fmt.Errorf("%w: storage target is required", ErrInvalid)
	}
	reader, err := s.db.begin(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer rollback(reader)
	host, err := getPlatformHost(ctx, reader, hostID)
	if err != nil {
		return nil, err
	}
	if host.Lifecycle != domain.HostLifecycleEnrolled || !host.Enabled || host.Maintenance ||
		!host.Capabilities.Has(domain.CapabilityServerProvision) || kind.ProviderKind() == "" || kind.ProviderKind() != host.Profile.ProviderKind() {
		return nil, fmt.Errorf("%w: Host and Server kind do not match", ErrConflict)
	}
	plan, err := getPlanRevision(ctx, reader, planID)
	if err != nil {
		return nil, err
	}
	product, err := getPlan(ctx, reader, plan.PlanID)
	if err != nil {
		return nil, err
	}
	if (!pinned && (product.Lifecycle != domain.PlanLifecycleActive || plan.RetiredAt != nil)) || len(plan.Spec.SystemImages.AllowedImageIDs) == 0 || len(plan.Spec.AvailabilityZoneIDs) != 0 && !slices.Contains(plan.Spec.AvailabilityZoneIDs, host.AvailabilityZoneID) {
		return []InstallImageOption{}, nil
	}
	provider, err := getPlatformProvider(ctx, reader, host.ProviderID)
	if err != nil {
		return nil, err
	}
	if provider.State != domain.ProviderStateActive || !provider.Capabilities.Has(domain.CapabilityServerProvision) {
		return nil, fmt.Errorf("%w: Host provider cannot provision", ErrConflict)
	}
	intent := domain.ProvisionServerIntent{HostID: host.ID, ProviderID: host.ProviderID, ServerKind: kind}
	if kind.ProviderKind() == domain.ProviderKindPVE {
		intent.StoragePool = domain.StoragePoolID(storageID)
		if err := requirePVEProfileStorageContent(ctx, reader, intent.StoragePool, kind); err != nil {
			if errors.Is(err, ErrInvalid) {
				return []InstallImageOption{}, nil
			}
			return nil, err
		}
	} else {
		intent.StorageLocation = domain.StorageLocationID(storageID)
	}
	base, machines, err := installationBase(ctx, reader, host, intent, plan.Spec)
	if err != nil {
		if imageUnavailable(err) {
			return []InstallImageOption{}, nil
		}
		return nil, err
	}
	candidates, err := installationCandidates(ctx, reader, plan.Spec.SystemImages.AllowedImageIDs, intent, base)
	if err != nil {
		return nil, err
	}
	items, err := installImageOptions(candidates, base,
		func(spec domain.ProvisioningProfileSpec, copy provisionImageCopy) (domain.GuestImageContract, error) {
			return copy.Guest, validateInstallationGuest(spec.Server, machines, copy.Guest)
		})
	return distinctImageNames(items), err
}

// Keep the first eligible source in priority order, after intersecting batch targets.
func distinctImageNames(items []InstallImageOption) []InstallImageOption {
	seen := make(map[string]bool, len(items))
	return slices.DeleteFunc(items, func(item InstallImageOption) bool {
		duplicate := seen[item.Name]
		seen[item.Name] = true
		return duplicate
	})
}

func validateInstallationGuest(server domain.ServerTemplate, machines []domain.NativeMachineCapability, guest domain.GuestImageContract) error {
	if err := validateTemplateGuest(server, guest); err != nil {
		return err
	}
	if native := server.NativeQEMU; native != nil && !nativeProfileSupported(machines, *native, guest.Firmware) {
		return ErrConflict
	}
	return nil
}

func imageUnavailable(err error) bool {
	return errors.Is(err, ErrInvalid) || errors.Is(err, ErrConflict) || errors.Is(err, ErrNotFound)
}

type installationCandidate struct {
	installationRevision
	copy provisionImageCopy
}

func installationCandidates(ctx context.Context, reader sqlRowsQueryer, ids []string, intent domain.ProvisionServerIntent,
	base domain.ProvisioningProfileSpec) ([]installationCandidate, error) {
	revisions, err := installationRevisions(ctx, reader, ids, base.StorageRef(), false)
	if err != nil || len(revisions) == 0 {
		return nil, err
	}
	keys := make([]domain.ImageRevisionID, len(revisions))
	for i, revision := range revisions {
		keys[i] = revision.revision
	}
	copies, err := provisioningImagesOnHost(ctx, reader, intent, base, keys)
	if imageUnavailable(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var candidates []installationCandidate
	for _, revision := range revisions {
		if copy, ok := copies[revision.revision]; ok {
			candidates = append(candidates, installationCandidate{revision, copy})
		}
	}
	return candidates, nil
}

func installImageOptions(candidates []installationCandidate, base domain.ProvisioningProfileSpec,
	check func(domain.ProvisioningProfileSpec, provisionImageCopy) (domain.GuestImageContract, error)) ([]InstallImageOption, error) {
	items := make([]InstallImageOption, 0, len(candidates))
	for _, candidate := range candidates {
		base.ImageRevision = candidate.revision
		guest, err := check(base, candidate.copy)
		if imageUnavailable(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		items = append(items, InstallImageOption{ID: candidate.id, Name: candidate.name, OSFamily: guest.Family, TimezoneSupported: true,
			SSHKeySupported: base.Server.Kind != domain.ServerKindPVELXC && guest.Family == domain.GuestOSLinux})
	}
	return items, nil
}

// InstallOption is an administrator-selectable infrastructure resource.
type InstallOption struct {
	ID                    string `json:"id"`
	Name                  string `json:"name"`
	AllocationMode        string `json:"allocation_mode,omitempty"`
	PrefixLength          int    `json:"prefix_length,omitzero"`
	DelegatedPrefixLength int    `json:"delegated_prefix_length,omitzero"`
}

// InstallNetworkOption contains prefixes scoped to one Host's availability zone.
type InstallNetworkOption struct {
	InstallOption
	IPv4Prefixes           []InstallOption `json:"ipv4_prefixes"`
	IPv6Prefixes           []InstallOption `json:"ipv6_prefixes"`
	IPv6DelegationPrefixes []InstallOption `json:"ipv6_delegation_prefixes"`
}

// InstallResources contains the infrastructure choices for one Host and kind.
type InstallResources struct {
	Storages        []InstallOption        `json:"storages"`
	Networks        []InstallNetworkOption `json:"networks"`
	DefaultTimezone string                 `json:"default_timezone"`
}

// InstallationResources lists active bound resources; submission revalidates availability.
func (s *Platform) InstallationResources(ctx context.Context, hostID domain.HostID, kind domain.ServerKind) (InstallResources, error) {
	result := InstallResources{Storages: []InstallOption{}, Networks: []InstallNetworkOption{}}
	host, err := s.GetHost(ctx, hostID)
	if err != nil {
		return result, err
	}
	result.DefaultTimezone = host.GuestTimezone
	if host.Lifecycle != domain.HostLifecycleEnrolled || !host.Enabled || host.Maintenance ||
		!host.Capabilities.Has(domain.CapabilityServerProvision) || kind.ProviderKind() == "" || kind.ProviderKind() != host.Profile.ProviderKind() {
		return result, fmt.Errorf("%w: Host and Server kind do not match", ErrConflict)
	}
	var rowsQuery string
	var args []any
	if kind.ProviderKind() == domain.ProviderKindPVE {
		content := "images"
		if kind == domain.ServerKindPVELXC {
			content = "rootdir"
		}
		rowsQuery = `SELECT id, name FROM storage_pools pool WHERE provider_id = ? AND lifecycle = 'active'
			AND (shared = TRUE OR host_id = ?) AND ? = ANY(pool.capabilities)
			ORDER BY name, id`
		args = []any{host.ProviderID, host.ID, content}
	} else {
		rowsQuery = `SELECT id, name FROM storage_locations WHERE provider_id = ? AND host_id = ?
			AND lifecycle = 'active' AND active = TRUE ORDER BY name, id`
		args = []any{host.ProviderID, host.ID}
	}
	rows, err := s.db.QueryContext(ctx, rowsQuery, args...)
	if err != nil {
		return result, err
	}
	for rows.Next() {
		var item InstallOption
		if err := rows.Scan(&item.ID, &item.Name); err != nil {
			rows.Close()
			return result, err
		}
		result.Storages = append(result.Storages, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return result, err
	}
	if err := rows.Close(); err != nil {
		return result, err
	}
	rows, err = s.db.QueryContext(ctx, `SELECT network.id, network.name, COALESCE(prefix.id, ''), COALESCE(prefix.prefix::text, ''),
		COALESCE(prefix.family, 0), COALESCE(prefix.allocation_mode, ''), COALESCE(prefix.address_assignment_mode, ''),
		COALESCE(masklen(prefix.prefix), 0), COALESCE(prefix.delegated_prefix_length, 0)
		FROM server_networks network JOIN network_host_bindings binding ON binding.network_id = network.id AND binding.host_id = ?
		LEFT JOIN network_prefix_options prefix ON prefix.network_id = network.id AND prefix.availability_zone_id = ? AND prefix.deleted_at IS NULL
		WHERE network.provider_id = ?
		ORDER BY network.name, network.id, prefix.family, prefix.prefix`, host.ID, host.AvailabilityZoneID, host.ProviderID)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	indexes := make(map[string]int)
	for rows.Next() {
		var networkID, networkName, prefixID, prefixName, mode, assignmentMode string
		var family, prefixLength, delegatedLength int
		if err := rows.Scan(&networkID, &networkName, &prefixID, &prefixName, &family, &mode, &assignmentMode, &prefixLength, &delegatedLength); err != nil {
			return result, err
		}
		index, ok := indexes[networkID]
		if !ok {
			index = len(result.Networks)
			indexes[networkID] = index
			result.Networks = append(result.Networks, InstallNetworkOption{InstallOption: InstallOption{ID: networkID, Name: networkName}, IPv4Prefixes: []InstallOption{}, IPv6Prefixes: []InstallOption{}, IPv6DelegationPrefixes: []InstallOption{}})
		}
		prefix := InstallOption{ID: prefixID, Name: prefixName, PrefixLength: prefixLength, DelegatedPrefixLength: delegatedLength}
		if family == 4 {
			prefix.AllocationMode = assignmentMode
		}
		switch {
		case mode == "prefix_delegation":
			result.Networks[index].IPv6DelegationPrefixes = append(result.Networks[index].IPv6DelegationPrefixes, prefix)
		case family == 4:
			result.Networks[index].IPv4Prefixes = append(result.Networks[index].IPv4Prefixes, prefix)
		case family == 6:
			result.Networks[index].IPv6Prefixes = append(result.Networks[index].IPv6Prefixes, prefix)
		}
	}
	return result, rows.Err()
}
