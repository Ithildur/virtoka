package httpresource

import (
	"slices"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// ServerProductResource is the customer-visible server in reads and command results.
type ServerProductResource struct {
	ID              domain.ServerID `json:"id"`
	Number          int64           `json:"number"`
	Name            string          `json:"name"`
	DestructiveLock bool            `json:"destructive_lock"`
	CreatedAt       time.Time       `json:"created_at"`
}

// ProductServer omits placement and administrative state.
func ProductServer(server domain.Server) ServerProductResource {
	return ServerProductResource{
		ID: server.ID, Number: server.Number, Name: server.Name,
		DestructiveLock: server.DestructiveLock, CreatedAt: server.CreatedAt,
	}
}

// ServerProductSummary is the stable customer boundary. Backend placement,
// administrative lifecycle, entitlement revision IDs, and Provider identity
// are intentionally not serializable from this type.
type ServerProductSummary struct {
	InstallationPending bool                         `json:"installation_pending"`
	Server              ServerProductResource        `json:"server"`
	OwnerID             domain.UserID                `json:"owner_id"`
	OwnerName           string                       `json:"owner_name"`
	Power               domain.PowerState            `json:"power_state"`
	Stale               bool                         `json:"stale"`
	PrimaryIP           string                       `json:"primary_ip,omitempty"`
	Metrics             *domain.MetricValues         `json:"metrics,omitzero"`
	MetricsAt           *time.Time                   `json:"metrics_at,omitempty"`
	Access              []domain.ServerSummaryAccess `json:"access,omitempty"`
}

// ProductServerSummary projects a Server without management-only placement and policy facts.
func ProductServerSummary(summary domain.ServerSummary) ServerProductSummary {
	return ServerProductSummary{
		InstallationPending: summary.InstallationPending,
		Server:              ProductServer(summary.Server),
		OwnerID:             summary.OwnerID, OwnerName: summary.OwnerName, Power: summary.Power,
		Stale: summary.Stale, PrimaryIP: summary.PrimaryIP, Metrics: summary.Metrics,
		MetricsAt: summary.MetricsAt, Access: slices.Clone(summary.Access),
	}
}
