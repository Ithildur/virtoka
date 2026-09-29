package store

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// DashboardSummary contains exact aggregate counts. Lists remain separate,
// bounded feeds so the browser never infers totals from a page.
type DashboardSummary struct {
	Servers              uint64       `json:"servers"`
	RunningServers       uint64       `json:"running_servers"`
	Hosts                uint64       `json:"hosts"`
	UnhealthyHosts       uint64       `json:"unhealthy_hosts"`
	PendingHosts         uint64       `json:"pending_hosts"`
	MaintenanceHosts     uint64       `json:"maintenance_hosts"`
	ActiveOperations     uint64       `json:"active_operations"`
	AttentionOperations  uint64       `json:"attention_operations"`
	CurrentUsageCycles   uint64       `json:"current_usage_cycles"`
	CurrentIngressBytes  domain.Bytes `json:"current_ingress_bytes"`
	CurrentEgressBytes   domain.Bytes `json:"current_egress_bytes"`
	CurrentCountedBytes  domain.Bytes `json:"current_counted_bytes"`
	CurrentIncludedBytes domain.Bytes `json:"current_included_bytes"`
}

// GetDashboardSummary applies the same current ownership and delegation
// boundary as the Server and Operation lists.
func (s *Platform) GetDashboardSummary(ctx context.Context, userID domain.UserID) (DashboardSummary, error) {
	var summary DashboardSummary
	now := databaseTime(time.Now().UTC())
	assignments := `SELECT server_id FROM server_assignments
		WHERE effective_from <= @access_at AND (effective_until IS NULL OR effective_until > @access_at)`
	if userID != "" {
		assignments = visibleServersSQL
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(*) FILTER (WHERE observed.power_state = 'running')
		FROM (`+assignments+`) assigned
		JOIN servers server ON server.id = assigned.server_id
		LEFT JOIN observed_servers observed ON observed.server_id = server.id
		WHERE server.lifecycle <> 'deleted'`, sql.Named("access_user", userID), sql.Named("access_at", now),
		sql.Named("access_action", "")).Scan(&summary.Servers, &summary.RunningServers); err != nil {
		return DashboardSummary{}, fmt.Errorf("count Dashboard Servers: %w", err)
	}
	if userID == "" {
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM (`+attentionOperationIDs+`) pending`).Scan(&summary.AttentionOperations); err != nil {
			return DashboardSummary{}, fmt.Errorf("count Dashboard pending tasks: %w", err)
		}
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*),
			COUNT(*) FILTER (WHERE host.lifecycle = 'enrolled' AND NOT host.maintenance AND NOT EXISTS (
				SELECT 1 FROM host_health health WHERE health.host_id = host.id
				  AND health.control_state = 'ready' AND health.daemon_state = 'ready'
				  AND health.driver_state = 'ready' AND health.checked_at >= ?
			)),
			COUNT(*) FILTER (WHERE host.lifecycle = 'pending'),
			COUNT(*) FILTER (WHERE host.lifecycle = 'enrolled' AND host.maintenance)
			FROM hosts host WHERE host.lifecycle <> 'removed'`,
			databaseTime(time.Now().UTC().Add(-maximumHostHealthAge))).Scan(
			&summary.Hosts, &summary.UnhealthyHosts, &summary.PendingHosts, &summary.MaintenanceHosts); err != nil {
			return DashboardSummary{}, fmt.Errorf("count Dashboard Hosts: %w", err)
		}
	}
	var accessArgs []any
	if userID != "" {
		accessArgs = []any{sql.Named("access_user", userID), sql.Named("access_at", now), sql.Named("access_action", domain.ActionServerRead)}
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM operations operation`+operationAccessJoin(userID)+`
		WHERE operation.history_expired_at IS NULL AND `+activeOperationSQL, accessArgs...).Scan(&summary.ActiveOperations); err != nil {
		return DashboardSummary{}, fmt.Errorf("count Dashboard Operations: %w", err)
	}
	if userID != "" {
		var ingress, egress, counted, included string
		var unlimited bool
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*),
			COALESCE(SUM(cycle.ingress_bytes), 0)::text,
			COALESCE(SUM(cycle.egress_bytes), 0)::text,
			COALESCE(SUM(cycle.counted_bytes), 0)::text,
			COALESCE(SUM(cycle.included_bytes), 0)::text,
			COALESCE(BOOL_OR(cycle.included_bytes = 0), FALSE)
			FROM usage_cycles cycle`+usageAccessJoin(userID)+`
			WHERE cycle.state <> 'finalized'
			  AND cycle.started_at <= @access_at AND cycle.ends_at > @access_at`, sql.Named("access_user", userID), sql.Named("access_at", now),
			sql.Named("access_action", domain.ActionServerUsageRead)).Scan(
			&summary.CurrentUsageCycles, &ingress, &egress, &counted, &included, &unlimited); err != nil {
			return DashboardSummary{}, fmt.Errorf("aggregate Dashboard Usage: %w", err)
		}
		raw := []string{ingress, egress, counted, included}
		targets := []*domain.Bytes{&summary.CurrentIngressBytes, &summary.CurrentEgressBytes,
			&summary.CurrentCountedBytes, &summary.CurrentIncludedBytes}
		for index, value := range raw {
			parsed, err := strconv.ParseUint(value, 10, 64)
			if err != nil {
				return DashboardSummary{}, fmt.Errorf("aggregate Dashboard Usage is outside uint64: %w", err)
			}
			*targets[index] = domain.Bytes(parsed)
		}
		if unlimited {
			summary.CurrentIncludedBytes = 0
		}
	}
	return summary, nil
}
