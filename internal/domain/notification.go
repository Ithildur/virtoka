package domain

import (
	"encoding/json"
	"time"
)

// WebhookEndpoint is one outbound notification destination. Its HMAC secret
// is deliberately absent from every ordinary read model.
type WebhookEndpoint struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	URL        string    `json:"url"`
	EventKinds []string  `json:"event_kinds"`
	Enabled    bool      `json:"enabled"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// OutboxEvent is the durable notification envelope committed with its source fact.
type OutboxEvent struct {
	ID            string          `json:"id"`
	Kind          string          `json:"kind"`
	AggregateKind string          `json:"aggregate_kind"`
	AggregateID   string          `json:"aggregate_id"`
	Payload       json.RawMessage `json:"payload"`
	CreatedAt     time.Time       `json:"created_at"`
}

// QueueEventState is the durable delivery state of one queued event.
type QueueEventState string

const (
	QueueEventPending    QueueEventState = "pending"
	QueueEventDelivering QueueEventState = "delivering"
	QueueEventDelivered  QueueEventState = "delivered"
	QueueEventFailed     QueueEventState = "failed"
)

// QueueEvent is the management read model for one durable outbox event. The
// payload is deliberately excluded because it can contain internal facts.
type QueueEvent struct {
	ID            string          `json:"id"`
	Kind          string          `json:"kind"`
	AggregateKind string          `json:"aggregate_kind"`
	AggregateID   string          `json:"aggregate_id"`
	State         QueueEventState `json:"state"`
	CreatedAt     time.Time       `json:"created_at"`
	DeliveredAt   *time.Time      `json:"delivered_at,omitempty"`
}

// WebhookAttempt is an internal, single-delivery lease. Secret is never serialized.
type WebhookAttempt struct {
	EndpointID string      `json:"endpoint_id"`
	Event      OutboxEvent `json:"event"`
	URL        string      `json:"url"`
	Secret     []byte      `json:"-"`
	Attempt    uint32      `json:"attempt"`
}

// MailTLSMode defines how the built-in SMTP engine protects its connection.
type MailTLSMode string

const (
	MailTLSStartTLS MailTLSMode = "starttls"
	MailTLSImplicit MailTLSMode = "tls"
	MailTLSNone     MailTLSMode = "none"
)

// MailDriver selects the single outbound mail transport.
type MailDriver string

const (
	MailDriverDisabled MailDriver = "disabled"
	MailDriverSendmail MailDriver = "sendmail"
	MailDriverSMTP     MailDriver = "smtp"
)

// MailSettings is the non-secret outbound mail configuration returned to management.
type MailSettings struct {
	Driver              MailDriver   `json:"driver"`
	Host                string       `json:"host"`
	Port                uint16       `json:"port"`
	FromEmail           string       `json:"from_email"`
	FromName            string       `json:"from_name"`
	Username            string       `json:"username"`
	TLSMode             MailTLSMode  `json:"tls_mode"`
	EventKinds          []string     `json:"event_kinds"`
	SupportedEventKinds []string     `json:"supported_event_kinds"`
	SupportedDrivers    []MailDriver `json:"supported_drivers"`
	HasPassword         bool         `json:"has_password"`
	UpdatedAt           *time.Time   `json:"updated_at,omitempty"`
}

// MailTemplate is one effective built-in or localized override. Built-in
// versions advance with application releases; an override remains explicit.
type MailTemplate struct {
	EventKind  string     `json:"event_kind"`
	Locale     string     `json:"locale"`
	Name       string     `json:"name"`
	Subject    string     `json:"subject"`
	Body       string     `json:"body"`
	Version    uint32     `json:"version"`
	Required   bool       `json:"required"`
	Overridden bool       `json:"overridden"`
	Variables  []string   `json:"variables"`
	UpdatedAt  *time.Time `json:"updated_at,omitempty"`
}

// MailPreference contains only user-controlled optional delivery choices.
type MailPreference struct {
	UserID             UserID     `json:"user_id"`
	Locale             string     `json:"locale"`
	DisabledEventKinds []string   `json:"disabled_event_kinds"`
	OptionalEventKinds []string   `json:"optional_event_kinds"`
	UpdatedAt          *time.Time `json:"updated_at,omitempty"`
}

// MailAttempt is an internal single-recipient delivery lease. Password is
// opened only after the durable lease is committed and is never serialized.
type MailAttempt struct {
	Event     OutboxEvent  `json:"event"`
	Recipient string       `json:"recipient"`
	Subject   string       `json:"subject"`
	Body      string       `json:"body"`
	Settings  MailSettings `json:"settings"`
	Password  []byte       `json:"-"`
	Attempt   uint32       `json:"attempt"`
}
