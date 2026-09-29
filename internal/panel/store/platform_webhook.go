package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/credential"
	"github.com/Ithildur/virtoka/internal/domain"
)

const (
	maximumEnabledWebhooks = 128
	maximumWebhookAttempts = 8
)

var webhookEventKinds = []string{
	"meter.integrity_failed",
	"migration.artifact_cleanup_failed",
	"migration.artifact_cleanup_recovered",
	"operation.cancelled",
	"operation.failed",
	"operation.succeeded",
	"usage.finalized",
}

// WebhookEndpointCreate contains validated destination metadata and a caller-
// retained HMAC secret. Only its encrypted form crosses the transaction.
type WebhookEndpointCreate struct {
	Name       string
	URL        string
	EventKinds []string
	Secret     []byte
}

// CreateWebhookEndpoint stores a purpose-bound encrypted HMAC secret.
func (tx *PlatformTx) CreateWebhookEndpoint(ctx context.Context, input WebhookEndpointCreate) (domain.WebhookEndpoint, error) {
	if strings.TrimSpace(input.Name) != input.Name || input.Name == "" || len(input.Name) > 128 ||
		len(input.URL) < 10 || len(input.URL) > 2048 || len(input.Secret) < 32 || len(input.Secret) > 128 {
		return domain.WebhookEndpoint{}, fmt.Errorf("%w: webhook endpoint fields are invalid", ErrInvalid)
	}
	events, err := canonicalWebhookEvents(input.EventKinds)
	if err != nil {
		return domain.WebhookEndpoint{}, err
	}
	if err := tx.checkWebhookCapacity(ctx); err != nil {
		return domain.WebhookEndpoint{}, err
	}
	id, err := newID("webhook")
	if err != nil {
		return domain.WebhookEndpoint{}, err
	}
	envelope, err := tx.keyring.Seal("webhook-secret", []string{id}, input.Secret)
	if err != nil {
		return domain.WebhookEndpoint{}, err
	}
	rawEvents, err := json.Marshal(events)
	if err != nil {
		return domain.WebhookEndpoint{}, err
	}
	now := databaseTime(tx.now)
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO webhook_endpoints (
		id, name, url, event_kinds_json, secret_ciphertext, cipher_version,
		key_version, enabled, created_at, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, TRUE, ?, ?)`, id, input.Name, input.URL, string(rawEvents),
		envelope.Ciphertext, envelope.CipherVersion, envelope.KeyVersion, now, now)
	if err != nil {
		return domain.WebhookEndpoint{}, dbError(err)
	}
	return domain.WebhookEndpoint{ID: id, Name: input.Name, URL: input.URL, EventKinds: events,
		Enabled: true, CreatedAt: tx.now, UpdatedAt: tx.now}, nil
}

// ListWebhookEndpoints returns no credential material.
func (s *Platform) ListWebhookEndpoints(ctx context.Context) ([]domain.WebhookEndpoint, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, url, event_kinds_json, enabled, created_at, updated_at
		FROM webhook_endpoints ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var endpoints []domain.WebhookEndpoint
	for rows.Next() {
		endpoint, err := scanWebhookEndpoint(rows)
		if err != nil {
			return nil, err
		}
		endpoints = append(endpoints, endpoint)
	}
	return endpoints, rows.Err()
}

func scanWebhookEndpoint(scanner scanner) (domain.WebhookEndpoint, error) {
	var endpoint domain.WebhookEndpoint
	var rawEvents string
	var createdAt, updatedAt time.Time
	if err := scanner.Scan(&endpoint.ID, &endpoint.Name, &endpoint.URL, &rawEvents, &endpoint.Enabled,
		&createdAt, &updatedAt); err != nil {
		return domain.WebhookEndpoint{}, err
	}
	if err := json.Unmarshal([]byte(rawEvents), &endpoint.EventKinds); err != nil {
		return domain.WebhookEndpoint{}, fmt.Errorf("decode webhook events: %w", err)
	}
	canonical, err := canonicalWebhookEvents(endpoint.EventKinds)
	if err != nil || !slices.Equal(canonical, endpoint.EventKinds) {
		return domain.WebhookEndpoint{}, fmt.Errorf("stored webhook events are invalid")
	}
	endpoint.CreatedAt, err = readTime(createdAt)
	if err == nil {
		endpoint.UpdatedAt, err = readTime(updatedAt)
	}
	return endpoint, err
}

func (tx *PlatformTx) checkWebhookCapacity(ctx context.Context) error {
	var count int
	if err := tx.rw.QueryRowContext(ctx, `SELECT count(*) FROM webhook_endpoints WHERE enabled`).Scan(&count); err != nil {
		return err
	}
	if count >= maximumEnabledWebhooks {
		return fmt.Errorf("%w: enabled webhook endpoint limit reached", ErrConflict)
	}
	return nil
}

// SetWebhookEndpointEnabled changes delivery eligibility and makes disabling
// terminal for already-created pending deliveries.
func (tx *PlatformTx) SetWebhookEndpointEnabled(ctx context.Context, id string, enabled bool) (domain.WebhookEndpoint, error) {
	if enabled {
		if err := tx.checkWebhookCapacity(ctx); err != nil {
			return domain.WebhookEndpoint{}, err
		}
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE webhook_endpoints SET enabled = ?, updated_at = ?
		WHERE id = ? AND enabled <> ?`, enabled, databaseTime(tx.now), id, enabled)
	if err != nil {
		return domain.WebhookEndpoint{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.WebhookEndpoint{}, fmt.Errorf("%w: webhook endpoint state did not change", ErrConflict)
	}
	if !enabled {
		if err := tx.reconcileChangedDeliveries(ctx, `UPDATE webhook_deliveries SET state = 'failed',
			last_error_code = 'endpoint_disabled', next_attempt_at = ?
			WHERE endpoint_id = ? AND state = 'pending' RETURNING event_id`, tx.now, id); err != nil {
			return domain.WebhookEndpoint{}, err
		}
	}
	return scanWebhookEndpoint(tx.rw.QueryRowContext(ctx, `SELECT id, name, url, event_kinds_json,
		enabled, created_at, updated_at FROM webhook_endpoints WHERE id = ?`, id))
}

// PrepareOutboxDeliveries fans out due events transactionally. A crash can
// repeat preparation, but the endpoint/event primary key prevents duplicates.
func (s *Platform) PrepareOutboxDeliveries(ctx context.Context, limit int) (int, error) {
	if limit < 1 || limit > 200 {
		return 0, fmt.Errorf("%w: outbox preparation limit is invalid", ErrInvalid)
	}
	now := databaseTime(time.Now())
	due, err := s.hasDueWork(ctx, `SELECT 1 FROM outbox_events WHERE `+pendingOutboxEvent+
		` UNION ALL SELECT 1 FROM webhook_deliveries delivery WHERE `+expiredDisabledWebhookDelivery+
		` UNION ALL SELECT 1 FROM mail_deliveries WHERE `+expiredDisabledMailDelivery, now, now, now)
	if err != nil || !due {
		return 0, err
	}
	prepared := 0
	err = s.Write(ctx, func(tx *PlatformTx) error {
		if err := tx.expireDisabledDeliveries(ctx); err != nil {
			return err
		}
		mailSettings, _, mailErr := getMailSettings(ctx, tx.rw)
		if mailErr != nil && !errorsIsNoRows(mailErr) {
			return mailErr
		}
		rows, err := tx.rw.QueryContext(ctx, `SELECT id, kind FROM outbox_events WHERE `+pendingOutboxEvent+
			` ORDER BY created_at, id LIMIT ?`, tx.now, limit)
		if err != nil {
			return err
		}
		var ids, kinds []string
		for rows.Next() {
			var id, kind string
			if err := rows.Scan(&id, &kind); err != nil {
				_ = rows.Close()
				return err
			}
			ids, kinds = append(ids, id), append(kinds, kind)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil || len(ids) == 0 {
			return err
		}
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO webhook_deliveries (endpoint_id, event_id, state, next_attempt_at)
			SELECT endpoint.id, event.id, 'pending', ?
			FROM outbox_events event JOIN webhook_endpoints endpoint ON jsonb_exists(endpoint.event_kinds_json, event.kind)
			WHERE endpoint.enabled AND event.id = ANY(?::text[])
			ON CONFLICT DO NOTHING`, tx.now, textArray(ids)); err != nil {
			return dbError(err)
		}
		if mailErr == nil {
			for i, id := range ids {
				if err := tx.prepareMailDelivery(ctx, id, kinds[i], mailSettings); err != nil {
					return err
				}
			}
		}
		if _, err := tx.rw.ExecContext(ctx, `UPDATE outbox_events SET state = 'delivering',
			attempt_count = attempt_count + 1, next_attempt_at = ?
			WHERE id = ANY(?::text[]) AND state = 'pending'`, tx.now.Add(time.Minute), textArray(ids)); err != nil {
			return dbError(err)
		}
		prepared = len(ids)
		return tx.reconcileOutboxEvents(ctx, ids...)
	})
	return prepared, err
}

const pendingOutboxEvent = `state = 'pending' AND next_attempt_at <= ?`

const expiredDisabledWebhookDelivery = `delivery.state = 'delivering' AND delivery.next_attempt_at <= ?
	AND EXISTS (SELECT 1 FROM webhook_endpoints endpoint
		WHERE endpoint.id = delivery.endpoint_id AND endpoint.enabled = FALSE)`

const expiredDisabledMailDelivery = `state = 'delivering' AND next_attempt_at <= ?
	AND EXISTS (SELECT 1 FROM mail_settings WHERE singleton = 1 AND driver = 'disabled')`

// Disabling prevents new attempts; an in-flight attempt keeps its lease until
// completion or expiry. Reclaim disabled leases even when there is no new mail.
func (tx *PlatformTx) expireDisabledDeliveries(ctx context.Context) error {
	return tx.reconcileChangedDeliveries(ctx, `WITH expired_webhooks AS (
		UPDATE webhook_deliveries delivery SET state = 'failed', last_error_code = 'endpoint_disabled'
		WHERE `+expiredDisabledWebhookDelivery+`
		RETURNING event_id
	), expired_mail AS (
		UPDATE mail_deliveries SET state = 'failed', last_error_code = 'mail_disabled'
		WHERE `+expiredDisabledMailDelivery+`
		RETURNING event_id
	) SELECT event_id FROM expired_webhooks UNION SELECT event_id FROM expired_mail`, tx.now, tx.now)
}

// Read the resulting states in a separate statement so both channels see the changes.
func (tx *PlatformTx) reconcileChangedDeliveries(ctx context.Context, query string, args ...any) error {
	rows, err := tx.rw.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	var events []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return err
		}
		events = append(events, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	return tx.reconcileOutboxEvents(ctx, events...)
}

// DeliveryClaim reports what a queue lookup did with its next row.
type DeliveryClaim uint8

const (
	DeliveryEmpty DeliveryClaim = iota
	DeliverySkipped
	DeliveryReady
)

const claimableWebhookDeliveries = `FROM webhook_deliveries delivery
	JOIN outbox_events event ON event.id = delivery.event_id
	JOIN webhook_endpoints endpoint ON endpoint.id = delivery.endpoint_id
	WHERE delivery.state IN ('pending', 'delivering') AND delivery.next_attempt_at <= ?
	  AND event.state = 'delivering' AND endpoint.enabled = TRUE`

// ClaimWebhookDelivery leases one attempt before network I/O. A process crash
// after the peer accepts can cause a duplicate, which is why event ID is stable.
func (s *Platform) ClaimWebhookDelivery(ctx context.Context, lease time.Duration) (domain.WebhookAttempt, DeliveryClaim, error) {
	if lease < 5*time.Second || lease > time.Minute {
		return domain.WebhookAttempt{}, DeliveryEmpty, fmt.Errorf("%w: webhook delivery lease is invalid", ErrInvalid)
	}
	due, err := s.hasDueWork(ctx, "SELECT 1 "+claimableWebhookDeliveries, databaseTime(time.Now()))
	if err != nil || !due {
		return domain.WebhookAttempt{}, DeliveryEmpty, err
	}
	var attempt domain.WebhookAttempt
	var envelope credential.Envelope
	found := false
	err = s.Write(ctx, func(tx *PlatformTx) error {
		var payload string
		var createdAt time.Time
		err := tx.rw.QueryRowContext(ctx, `SELECT delivery.endpoint_id, delivery.event_id,
			event.kind, event.aggregate_kind, event.aggregate_id, event.payload_json, event.created_at,
			endpoint.url, endpoint.secret_ciphertext, endpoint.cipher_version, endpoint.key_version,
			delivery.attempt_count `+claimableWebhookDeliveries+`
			ORDER BY delivery.next_attempt_at, event.created_at, delivery.endpoint_id LIMIT 1`,
			databaseTime(tx.now)).Scan(&attempt.EndpointID, &attempt.Event.ID, &attempt.Event.Kind,
			&attempt.Event.AggregateKind, &attempt.Event.AggregateID, &payload, &createdAt,
			&attempt.URL, &envelope.Ciphertext, &envelope.CipherVersion, &envelope.KeyVersion, &attempt.Attempt)
		if errorsIsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		attempt.Event.Payload = json.RawMessage(payload)
		attempt.Event.CreatedAt, err = readTime(createdAt)
		if err != nil {
			return err
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE webhook_deliveries SET state = 'delivering',
			attempt_count = attempt_count + 1, next_attempt_at = ?
			WHERE endpoint_id = ? AND event_id = ? AND state IN ('pending', 'delivering')
			  AND next_attempt_at <= ?`, databaseTime(tx.now.Add(lease)), attempt.EndpointID,
			attempt.Event.ID, databaseTime(tx.now))
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: webhook delivery was claimed concurrently", ErrConflict)
		}
		attempt.Attempt++
		found = true
		return nil
	})
	if err != nil || !found {
		return domain.WebhookAttempt{}, DeliveryEmpty, err
	}
	secret, err := s.keyring.Open(envelope, "webhook-secret", []string{attempt.EndpointID})
	if err != nil {
		completeErr := s.CompleteWebhookDelivery(ctx, attempt, false, 0, "secret_unavailable")
		return domain.WebhookAttempt{}, DeliveryEmpty, errors.Join(fmt.Errorf("open webhook secret: %w", err), completeErr)
	}
	attempt.Secret = secret
	return attempt, DeliveryReady, nil
}

// CompleteWebhookDelivery records a peer result and advances the parent event.
func (s *Platform) CompleteWebhookDelivery(ctx context.Context, attempt domain.WebhookAttempt, delivered bool, status int, errorCode string) error {
	if attempt.EndpointID == "" || attempt.Event.ID == "" || attempt.Attempt == 0 ||
		status < 0 || status > 599 || (!delivered && (errorCode == "" || len(errorCode) > 128)) ||
		delivered && (errorCode != "" || status < 200 || status > 299) {
		return fmt.Errorf("%w: webhook delivery result is invalid", ErrInvalid)
	}
	return s.Write(ctx, func(tx *PlatformTx) error {
		var storedAttempt uint32
		var state string
		var enabled bool
		if err := tx.rw.QueryRowContext(ctx, `SELECT delivery.attempt_count, delivery.state, endpoint.enabled
			FROM webhook_deliveries delivery JOIN webhook_endpoints endpoint ON endpoint.id = delivery.endpoint_id
			WHERE delivery.endpoint_id = ? AND delivery.event_id = ?`, attempt.EndpointID, attempt.Event.ID).
			Scan(&storedAttempt, &state, &enabled); err != nil {
			return err
		}
		if state != "delivering" || storedAttempt != attempt.Attempt {
			return fmt.Errorf("%w: webhook delivery lease changed", ErrConflict)
		}
		if !delivered && !enabled {
			errorCode = "endpoint_disabled"
		}
		if delivered {
			_, err := tx.rw.ExecContext(ctx, `UPDATE webhook_deliveries SET state = 'delivered',
				delivered_at = ?, last_status = ?, last_error_code = ''
				WHERE endpoint_id = ? AND event_id = ? AND state = 'delivering' AND attempt_count = ?`,
				databaseTime(tx.now), status, attempt.EndpointID, attempt.Event.ID, attempt.Attempt)
			if err != nil {
				return dbError(err)
			}
		} else if !enabled || attempt.Attempt >= maximumWebhookAttempts || errorCode == "secret_unavailable" {
			if _, err := tx.rw.ExecContext(ctx, `UPDATE webhook_deliveries SET state = 'failed',
				last_status = ?, last_error_code = ?, next_attempt_at = ?
				WHERE endpoint_id = ? AND event_id = ? AND state = 'delivering' AND attempt_count = ?`,
				status, errorCode, databaseTime(tx.now), attempt.EndpointID, attempt.Event.ID, attempt.Attempt); err != nil {
				return dbError(err)
			}
		} else {
			delay := webhookBackoff(attempt.Attempt)
			if _, err := tx.rw.ExecContext(ctx, `UPDATE webhook_deliveries SET state = 'pending',
				last_status = ?, last_error_code = ?, next_attempt_at = ?
				WHERE endpoint_id = ? AND event_id = ? AND state = 'delivering' AND attempt_count = ?`,
				status, errorCode, databaseTime(tx.now.Add(delay)), attempt.EndpointID, attempt.Event.ID, attempt.Attempt); err != nil {
				return dbError(err)
			}
		}
		return tx.reconcileOutboxEvents(ctx, attempt.Event.ID)
	})
}

func canonicalWebhookEvents(events []string) ([]string, error) {
	if len(events) == 0 || len(events) > len(webhookEventKinds) {
		return nil, fmt.Errorf("%w: webhook events are invalid", ErrInvalid)
	}
	canonical := slices.Clone(events)
	slices.Sort(canonical)
	for index, event := range canonical {
		if !slices.Contains(webhookEventKinds, event) || index > 0 && event == canonical[index-1] {
			return nil, fmt.Errorf("%w: webhook event is unsupported or duplicated", ErrInvalid)
		}
	}
	return canonical, nil
}

func (tx *PlatformTx) reconcileOutboxEvents(ctx context.Context, ids ...string) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := tx.rw.ExecContext(ctx, `WITH outcomes AS (
		SELECT event.id, CASE
			WHEN bool_or(delivery.state IN ('pending', 'delivering')) THEN 'delivering'
			WHEN bool_or(delivery.state = 'failed') THEN 'failed'
			ELSE 'delivered' END AS state
		FROM unnest(?::text[]) event(id)
		LEFT JOIN (
			SELECT event_id, state FROM webhook_deliveries
			UNION ALL
			SELECT event_id, state FROM mail_deliveries
		) delivery ON delivery.event_id = event.id
		GROUP BY event.id
	)
	UPDATE outbox_events event SET state = outcomes.state,
		delivered_at = CASE WHEN outcomes.state = 'delivered' THEN ?::timestamptz END,
		next_attempt_at = CASE WHEN outcomes.state = 'delivering' THEN ?::timestamptz ELSE ?::timestamptz END
	FROM outcomes WHERE event.id = outcomes.id AND event.state = 'delivering'`,
		textArray(ids), tx.now, tx.now.Add(time.Minute), tx.now)
	return dbError(err)
}

func webhookBackoff(attempt uint32) time.Duration {
	delay := time.Minute << min(attempt-1, 6)
	if delay > time.Hour {
		return time.Hour
	}
	return delay
}
