package store

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"strconv"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
)

const planOptionLimit = 50

// SearchPlanRevisions lists active plans for installation or import.
func (s *Platform) SearchPlanRevisions(ctx context.Context, query string, zoneID domain.AvailabilityZoneID,
	minimum domain.ResourceLimits) ([]PlanRevisionOption, error) {
	return s.searchPlanRevisions(ctx, query, zoneID, minimum, nil)
}

// Plan changes also compare the current network and QoS. Read another batch
// only when those checks rejected some candidates in a full page.
func (s *Platform) searchPlanRevisions(ctx context.Context, query string, zoneID domain.AvailabilityZoneID,
	minimum domain.ResourceLimits, accept func(domain.PlanSpec) bool) ([]PlanRevisionOption, error) {
	query = strings.TrimSpace(query)
	if len(query) > 96 {
		return nil, fmt.Errorf("%w: Plan revision option query is invalid", ErrInvalid)
	}
	statement := `SELECT r.id, r.plan_id, p.name, r.revision_number, r.spec_json
		FROM plan_revisions r JOIN plans p ON p.id = r.plan_id
		LEFT JOIN plan_revision_retirements retired ON retired.revision_id = r.id
		WHERE retired.revision_id IS NULL AND p.lifecycle = 'active'`
	var args []any
	if query != "" {
		pattern := "%" + escapeLike(query) + "%"
		statement += ` AND (p.name LIKE ? ESCAPE '\' OR r.id LIKE ? ESCAPE '\')`
		args = append(args, pattern, pattern)
	}
	if zoneID != "" {
		statement += ` AND (COALESCE(jsonb_array_length(r.spec_json->'availability_zone_ids'), 0) = 0
			OR jsonb_exists(r.spec_json->'availability_zone_ids', ?))`
		args = append(args, zoneID)
	}
	if minimum != (domain.ResourceLimits{}) {
		statement += ` AND (r.spec_json #>> '{resources,vcpus}')::bigint >= ?
			AND (r.spec_json #>> '{resources,nics}')::int >= ?
			AND (r.spec_json #>> '{resources,memory_bytes}')::numeric >= ?::numeric
			AND (r.spec_json #>> '{resources,storage_bytes}')::numeric >= ?::numeric`
		args = append(args, minimum.VCPUs, minimum.NICs,
			strconv.FormatUint(uint64(minimum.MemoryBytes), 10), strconv.FormatUint(uint64(minimum.StorageBytes), 10))
	}

	items := make([]PlanRevisionOption, 0, planOptionLimit)
	var last PlanRevisionOption
	for {
		sql, params := statement, args
		if last.ID != "" {
			sql += ` AND (p.name, -r.revision_number, r.id) > (?, ?, ?)`
			params = append(params, last.PlanName, -int64(last.Number), last.ID)
		}
		rows, err := s.db.QueryContext(ctx, sql+` ORDER BY p.name, r.revision_number DESC, r.id LIMIT ?`,
			append(params, planOptionLimit)...)
		if err != nil {
			return nil, err
		}
		count := 0
		for rows.Next() {
			var raw []byte
			if err := rows.Scan(&last.ID, &last.PlanID, &last.PlanName, &last.Number, &raw); err != nil {
				rows.Close()
				return nil, err
			}
			count++
			var spec domain.PlanSpec
			if err := json.Unmarshal(raw, &spec); err != nil {
				rows.Close()
				return nil, fmt.Errorf("decode Plan revision option: %w", err)
			}
			if accept != nil && !accept(spec) {
				continue
			}
			last.Resources, last.Networks = spec.Resources, spec.Networks
			items = append(items, last)
			if len(items) == planOptionLimit {
				break
			}
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if count < planOptionLimit || len(items) == planOptionLimit {
			return items, nil
		}
	}
}
