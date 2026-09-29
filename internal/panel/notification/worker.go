// Package notification delivers durable Outbox events to signed webhooks and SMTP.
package notification

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/outbound"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

const (
	idleInterval    = 5 * time.Second
	deliveryTimeout = 10 * time.Second
	concurrency     = 4
	batchSize       = 100
	maximumResponse = 64 << 10
)

// Worker prepares outbox events and advances the at-least-once delivery queues.
type Worker struct {
	store  *store.Platform
	client *outbound.Client
	logger *slog.Logger
}

// New constructs the worker with fixed HTTPS and mail transports.
func New(platform *store.Platform, logger *slog.Logger) (*Worker, error) {
	client, err := outbound.NewClient(deliveryTimeout, maximumResponse)
	if err != nil {
		return nil, err
	}
	return &Worker{store: platform, client: client, logger: logger}, nil
}

// Run drains full batches without waiting for the next idle poll.
func (worker *Worker) Run(ctx context.Context) error {
	var queues sync.WaitGroup
	startQueue := func(deliver func()) chan<- struct{} {
		ready := make(chan struct{}, 1)
		queues.Go(func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-ready:
					deliver()
				}
			}
		})
		return ready
	}
	webhook := startQueue(func() {
		worker.runDeliveries(ctx, "webhook", worker.store.ClaimWebhookDelivery, worker.deliver)
	})
	mail := startQueue(func() {
		worker.runDeliveries(ctx, "mail", worker.store.ClaimMailDelivery, worker.deliverMail)
	})

	var nextAudienceCheck time.Time
	for ctx.Err() == nil {
		if now := time.Now(); !now.Before(nextAudienceCheck) {
			if err := worker.store.ReconcileMaintenances(ctx, 200); err != nil && ctx.Err() == nil {
				worker.logger.Error("reconcile maintenance notice scopes", "error", err)
			}
			nextAudienceCheck = now.Add(time.Minute)
		}
		prepared, err := worker.store.PrepareOutboxDeliveries(ctx, batchSize)
		if err != nil && ctx.Err() == nil {
			worker.logger.Error("prepare notification Outbox", "code", "outbox_prepare_failed", "error", err)
		}
		for _, queue := range [...]chan<- struct{}{webhook, mail} {
			// A busy queue needs at most one pending wakeup.
			select {
			case queue <- struct{}{}:
			default:
			}
		}
		if err == nil && prepared == batchSize {
			continue
		}
		select {
		case <-ctx.Done():
		case <-time.After(idleInterval):
		}
	}
	queues.Wait()
	return ctx.Err()
}

func (worker *Worker) runDeliveries[T any](ctx context.Context, channel string,
	claim func(context.Context, time.Duration) (T, store.DeliveryClaim, error), deliver func(context.Context, T)) {
	var batch sync.WaitGroup
	defer batch.Wait()
	for i := 0; ctx.Err() == nil; i++ {
		attempt, state, err := claim(ctx, deliveryTimeout+5*time.Second)
		if err != nil {
			worker.logger.Error("claim notification delivery", "code", channel+"_claim_failed", "error", err)
			return
		}
		switch state {
		case store.DeliveryEmpty:
			return
		case store.DeliveryReady:
			batch.Go(func() { deliver(ctx, attempt) })
		}
		if (i+1)%concurrency == 0 {
			batch.Wait()
		}
	}
}

func (worker *Worker) deliver(ctx context.Context, attempt domain.WebhookAttempt) {
	deliveryContext, cancel := context.WithTimeout(ctx, deliveryTimeout)
	status, err := worker.sendWebhook(deliveryContext, attempt)
	cancel()
	clear(attempt.Secret)
	delivered := err == nil
	errorCode := ""
	if err != nil {
		errorCode = "delivery_failed"
	}
	if completeErr := worker.store.CompleteWebhookDelivery(ctx, attempt, delivered, status, errorCode); completeErr != nil && ctx.Err() == nil {
		worker.logger.Error("complete webhook delivery", "event_id", attempt.Event.ID,
			"endpoint_id", attempt.EndpointID, "code", "webhook_completion_failed", "error", completeErr)
	}
}

func (worker *Worker) deliverMail(ctx context.Context, attempt domain.MailAttempt) {
	deliveryContext, cancel := context.WithTimeout(ctx, deliveryTimeout)
	err := sendMail(deliveryContext, attempt)
	cancel()
	clear(attempt.Password)
	code := ""
	if err != nil {
		code = "mail_delivery_failed"
	}
	if completeErr := worker.store.CompleteMailDelivery(ctx, attempt, err == nil, code); completeErr != nil && ctx.Err() == nil {
		worker.logger.Error("complete email delivery", "event_id", attempt.Event.ID,
			"code", "mail_completion_failed", "error", completeErr)
	}
}
