package domain

import "time"

// Maintenance is a service notice record, independent of Host maintenance mode.
type Maintenance struct {
	ID       string `json:"id"`
	Revision uint64 `json:"revision"`
	State    string `json:"state"`
	MaintenanceSpec
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// MaintenanceSpec describes customer-visible impact and the intended resource scope.
type MaintenanceSpec struct {
	Kind       string     `json:"kind,omitempty"`
	ReadPolicy string     `json:"read_policy,omitempty"`
	Title      string     `json:"title"`
	Content    string     `json:"content"`
	Impact     string     `json:"impact"`
	StartsAt   time.Time  `json:"starts_at,omitzero"`
	EndsAt     time.Time  `json:"ends_at,omitzero"`
	HostIDs    []HostID   `json:"host_ids,omitempty"`
	ServerIDs  []ServerID `json:"server_ids,omitempty"`
}

// MaintenanceServer is one currently affected resource and its mail recipient.
type MaintenanceServer struct {
	ServerID  ServerID `json:"server_id"`
	Name      string   `json:"name"`
	OwnerID   UserID   `json:"owner_id"`
	OwnerName string   `json:"owner_name"`
}

// MaintenanceRevision preserves a published change and its actual actor.
type MaintenanceRevision struct {
	Maintenance
	Action string       `json:"action"`
	Actor  PrincipalRef `json:"actor"`
}

// MaintenanceDelivery exposes actual mail status independently of webhook status.
type MaintenanceDelivery struct {
	ID        string    `json:"id"`
	Revision  uint64    `json:"revision"`
	UserID    UserID    `json:"user_id"`
	UserName  string    `json:"user_name"`
	Kind      string    `json:"kind"`
	State     string    `json:"state"`
	ErrorCode string    `json:"error_code,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}
