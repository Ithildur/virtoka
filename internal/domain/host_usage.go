package domain

import "time"

// HostUsageSummary is the management usage projection for one metering host.
// Byte totals cover the requested reporting window.
type HostUsageSummary struct {
	HostID        HostID      `json:"host_id"`
	HostName      string      `json:"host_name"`
	ProviderName  string      `json:"provider_name"`
	Profile       NodeProfile `json:"profile"`
	ActiveSources uint32      `json:"active_sources"`
	ActiveServers uint32      `json:"active_servers"`
	IngressBytes  Bytes       `json:"ingress_bytes"`
	EgressBytes   Bytes       `json:"egress_bytes"`
	Completeness  string      `json:"completeness"`
	OpenGaps      uint32      `json:"open_gaps"`
	LastObserved  *time.Time  `json:"last_observed_at,omitempty"`
	WindowStart   time.Time   `json:"window_start"`
	WindowEnd     time.Time   `json:"window_end"`
}
