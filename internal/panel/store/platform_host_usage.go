package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// ListHostUsageSummaries returns host-bound metering totals for one reporting
// window. Management pages must not infer host attribution from user cycles.
func (s *Platform) ListHostUsageSummaries(ctx context.Context, after domain.HostID,
	limit int, start, end time.Time, search ListSearch) ([]domain.HostUsageSummary, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: host usage page size is invalid", ErrInvalid)
	}
	// Filter Host metadata before reading counters unless the query can match computed status.
	query := search.query()
	if query == "" || (len(search.Matches) == 0 && !strings.Contains(query, " ") &&
		!search.Match("complete", "incomplete", "pending")) {
		return s.hostUsageSummaries(ctx, after, limit, start, end, query)
	}
	items := make([]domain.HostUsageSummary, 0, limit)
	for {
		batch, err := s.hostUsageSummaries(ctx, after, 200, start, end, "")
		if err != nil {
			return nil, err
		}
		for _, item := range batch {
			if search.Match(item.HostName, item.ProviderName, string(item.Profile), string(item.Completeness)) {
				items = append(items, item)
				if len(items) == limit {
					return items, nil
				}
			}
		}
		if len(batch) < 200 {
			return items, nil
		}
		after = batch[len(batch)-1].HostID
	}
}

func (s *Platform) hostUsageSummaries(ctx context.Context, after domain.HostID,
	limit int, start, end time.Time, query string) ([]domain.HostUsageSummary, error) {
	start, end = start.UTC(), end.UTC()
	if start.IsZero() || end.IsZero() || !end.After(start) || end.Sub(start) > 366*24*time.Hour {
		return nil, fmt.Errorf("%w: host usage window is invalid", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `WITH page AS (
		SELECT host.id, host.name, provider.name AS provider_name, host.profile
		FROM hosts host JOIN providers provider ON provider.id = host.provider_id
		WHERE host.id > @after AND host.lifecycle <> 'removed'
		  AND strpos(lower(concat_ws(' ', host.name, provider.name, host.profile)), @query) > 0
		ORDER BY host.id LIMIT @limit
	), deltas AS (
		SELECT source.host_id, source.id, source.end_state,
			last_sample.ingress_bytes - COALESCE(prior.ingress_bytes, first_sample.ingress_bytes) AS ingress,
			last_sample.egress_bytes - COALESCE(prior.egress_bytes, first_sample.egress_bytes) AS egress,
			prior.observed_at IS NOT NULL OR
				(first_sample.boundary = 'source_start' AND first_sample.boundary_at = source.started_at) AS baseline,
			EXISTS (SELECT 1 FROM usage_rejections rejection WHERE rejection.source_id = source.id
				AND rejection.observed_at BETWEEN @start AND @end) AS rejected
		FROM page JOIN meter_sources source ON source.host_id = page.id
		LEFT JOIN LATERAL (
			SELECT observed_at, ingress_bytes, egress_bytes FROM usage_records
			WHERE source.started_at <= @start AND source_id = source.id AND observed_at <= @start
			ORDER BY observed_at DESC, sequence DESC LIMIT 1
		) prior ON TRUE
		LEFT JOIN LATERAL (
			SELECT boundary, boundary_at, ingress_bytes, egress_bytes FROM usage_records
			WHERE prior.observed_at IS NULL AND source_id = source.id AND observed_at BETWEEN @start AND @end
			ORDER BY observed_at, sequence LIMIT 1
		) first_sample ON TRUE
		LEFT JOIN LATERAL (
			SELECT ingress_bytes, egress_bytes FROM usage_records
			WHERE source_id = source.id AND observed_at BETWEEN @start AND @end
			ORDER BY observed_at DESC, sequence DESC LIMIT 1
		) last_sample ON TRUE
		WHERE source.counts_toward_allowance AND source.started_at < @end
			AND (source.ended_at IS NULL OR source.ended_at > @start)
	), totals AS (
		SELECT host_id, SUM(ingress) AS ingress, SUM(egress) AS egress,
			MIN(id) FILTER (WHERE ingress < 0 OR egress < 0) AS regressed_source,
			BOOL_OR(end_state = 'incomplete' OR rejected OR
				(ingress IS NULL AND end_state <> '') OR (ingress IS NOT NULL AND NOT baseline)) AS incomplete,
			BOOL_OR(ingress IS NULL) AS pending
		FROM deltas GROUP BY host_id
	)
	SELECT page.id, page.name, page.provider_name, page.profile, active.sources, active.servers,
		(SELECT COUNT(*) FROM usage_gaps gap WHERE gap.host_id = page.id AND gap.resolved_at IS NULL
			AND (gap.observed_before IS NULL OR gap.observed_before >= @start)
			AND (gap.observed_after IS NULL OR gap.observed_after <= @end)),
		(SELECT MAX(observed_at) FROM usage_records WHERE host_id = page.id AND observed_at BETWEEN @start AND @end),
		EXISTS (SELECT 1 FROM meter_integrity_events event WHERE event.host_id = page.id
			AND event.started_at <= @end AND (event.resolved_at IS NULL OR event.resolved_at >= @start)),
		COALESCE(totals.ingress, 0)::text, COALESCE(totals.egress, 0)::text,
		COALESCE(totals.regressed_source, ''), COALESCE(totals.incomplete, FALSE), COALESCE(totals.pending, TRUE)
	FROM page
	CROSS JOIN LATERAL (
		SELECT COUNT(*) AS sources, COUNT(DISTINCT server_id) AS servers
		FROM meter_sources WHERE host_id = page.id AND ended_at IS NULL
	) active
	LEFT JOIN totals ON totals.host_id = page.id
	ORDER BY page.id`, sql.Named("after", after), sql.Named("limit", limit), sql.Named("query", query),
		sql.Named("start", databaseTime(start)), sql.Named("end", databaseTime(end)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.HostUsageSummary, 0, limit)
	for rows.Next() {
		var item domain.HostUsageSummary
		var observed sql.NullTime
		var integrityEvent, incomplete, pending bool
		var regressedSource string
		if err := rows.Scan(&item.HostID, &item.HostName, &item.ProviderName, &item.Profile,
			&item.ActiveSources, &item.ActiveServers, &item.OpenGaps, &observed, &integrityEvent,
			&item.IngressBytes, &item.EgressBytes, &regressedSource, &incomplete, &pending); err != nil {
			return nil, err
		}
		if regressedSource != "" {
			return nil, fmt.Errorf("stored host usage counter for %s regressed", regressedSource)
		}
		item.LastObserved, err = timePtr(observed)
		if err != nil {
			return nil, err
		}
		item.WindowStart, item.WindowEnd = start, end
		switch {
		case item.OpenGaps != 0 || integrityEvent || incomplete:
			item.Completeness = "incomplete"
		case pending:
			item.Completeness = "pending"
		default:
			item.Completeness = "complete"
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
