package store

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// attachServerAllocations loads one bounded page in one query. Usage stays on
// the management projection; delegated product access has separate permissions.
func (s *Platform) attachServerAllocations(ctx context.Context, now time.Time, summaries []domain.ServerSummary) error {
	if len(summaries) == 0 {
		return nil
	}
	ids := make([]domain.ServerID, len(summaries))
	byID := make(map[domain.ServerID]*domain.ServerSummary, len(summaries))
	for i := range summaries {
		ids[i] = summaries[i].Server.ID
		byID[ids[i]] = &summaries[i]
	}
	rawIDs, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT server.id,
		COALESCE(observed.observed_json, '{}'),
		(SELECT SUM(volume.size_bytes) FROM volumes volume
		 WHERE volume.server_id = server.id AND volume.binding_generation = binding.generation
		   AND volume.lifecycle IN ('active', 'detached') AND volume.role IN ('system', 'data')),
		COALESCE((SELECT jsonb_agg(nic.rate_policy_json ORDER BY nic.device_index)
		 FROM server_nics nic WHERE nic.server_id = server.id AND nic.lifecycle = 'active'), '[]'),
		cycle.ends_at, cycle.counted_bytes, cycle.included_bytes
		FROM servers server
		LEFT JOIN server_bindings binding ON binding.server_id = server.id AND binding.unbound_at IS NULL
		LEFT JOIN observed_servers observed ON observed.server_id = server.id AND observed.binding_generation = binding.generation
		LEFT JOIN usage_readiness readiness ON readiness.server_id = server.id
		LEFT JOIN usage_cycles cycle ON cycle.server_id = server.id AND cycle.started_at <= ? AND cycle.ends_at > ?
		  AND cycle.state = 'open' AND readiness.state = 'ready'
		WHERE server.id IN (SELECT jsonb_array_elements_text(?::jsonb))`, now, now, string(rawIDs))
	if err != nil {
		return fmt.Errorf("list Server allocations: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id domain.ServerID
		var resourcesJSON, ratesJSON []byte
		var disk, counted, included databaseBytes
		var endsAt sql.NullTime
		if err := rows.Scan(&id, &resourcesJSON, &disk, &ratesJSON, &endsAt, &counted, &included); err != nil {
			return err
		}
		var resources ObservedResources
		if err := json.Unmarshal(resourcesJSON, &resources); err != nil {
			return fmt.Errorf("read Server %s resources: %w", id, err)
		}
		allocation := &domain.ServerAllocation{}
		if resources.VCPUs > 0 && resources.MemoryBytes > 0 {
			allocation.VCPUs = new(resources.VCPUs)
			allocation.MemoryBytes = new(resources.MemoryBytes)
		}
		if disk.valid {
			allocation.DiskBytes = new(disk.value)
		}
		var policies []domain.NICRatePolicy
		if err := json.Unmarshal(ratesJSON, &policies); err != nil {
			return fmt.Errorf("read Server %s bandwidth: %w", id, err)
		}
		if len(policies) > 0 {
			bandwidth := &domain.ServerBandwidth{}
			var unlimitedIngress, unlimitedEgress bool
			for _, policy := range policies {
				if err := policy.Validate(); err != nil {
					return fmt.Errorf("read Server %s bandwidth: %w", id, err)
				}
				bandwidth.IngressBPS += policy.Ingress.AverageBPS
				bandwidth.EgressBPS += policy.Egress.AverageBPS
				unlimitedIngress = unlimitedIngress || policy.Ingress.AverageBPS == 0
				unlimitedEgress = unlimitedEgress || policy.Egress.AverageBPS == 0
			}
			if unlimitedIngress {
				bandwidth.IngressBPS = 0
			}
			if unlimitedEgress {
				bandwidth.EgressBPS = 0
			}
			allocation.Bandwidth = bandwidth
		}
		summary := byID[id]
		summary.Allocation = allocation
		if endsAt.Valid && counted.valid && included.valid {
			summary.Traffic = &domain.ServerTraffic{EndsAt: endsAt.Time, CountedBytes: counted.value,
				IncludedBytes: included.value}
		}
	}
	return rows.Err()
}
