package store

import (
	"context"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
)

// pveClusterScope returns the observed cluster identity used to coordinate
// otherwise independent node Sources. It is not a platform resource.
func pveClusterScope(ctx context.Context, queryer sqlQueryer,
	providerID domain.ProviderID) (string, error) {
	var scope string
	if err := queryer.QueryRowContext(ctx, `SELECT topology.cluster_identity
		FROM provider_topologies topology
		JOIN providers provider ON provider.id = topology.provider_id AND provider.kind = 'pve'
		WHERE topology.provider_id = ?`, providerID).Scan(&scope); err != nil {
		if errorsIsNoRows(err) {
			return "", fmt.Errorf("%w: PVE cluster topology is unavailable", ErrConflict)
		}
		return "", err
	}
	if scope == "" {
		return "", fmt.Errorf("stored PVE cluster identity is invalid")
	}
	return scope, nil
}

func pveProvidersShareCluster(ctx context.Context, queryer sqlQueryer,
	left, right domain.ProviderID) (bool, error) {
	if left == "" || right == "" {
		return false, fmt.Errorf("%w: PVE Source identity is required", ErrInvalid)
	}
	leftScope, err := pveClusterScope(ctx, queryer, left)
	if err != nil {
		return false, err
	}
	rightScope, err := pveClusterScope(ctx, queryer, right)
	if err != nil {
		return false, err
	}
	return leftScope == rightScope, nil
}
