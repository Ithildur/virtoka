package notification

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

func (worker *Worker) sendWebhook(ctx context.Context, attempt domain.WebhookAttempt) (int, error) {
	body, err := json.Marshal(struct {
		ID            string          `json:"id"`
		Kind          string          `json:"kind"`
		AggregateKind string          `json:"aggregate_kind"`
		AggregateID   string          `json:"aggregate_id"`
		Payload       json.RawMessage `json:"payload"`
		CreatedAt     time.Time       `json:"created_at"`
	}{attempt.Event.ID, attempt.Event.Kind, attempt.Event.AggregateKind,
		attempt.Event.AggregateID, attempt.Event.Payload, attempt.Event.CreatedAt})
	if err != nil {
		return 0, fmt.Errorf("encode webhook envelope")
	}
	timestamp := time.Now().UTC().Format(time.RFC3339Nano)
	mac := hmac.New(sha256.New, attempt.Secret)
	mac.Write([]byte(attempt.Event.ID))
	mac.Write([]byte{'\n'})
	mac.Write([]byte(timestamp))
	mac.Write([]byte{'\n'})
	mac.Write(body)
	headers := make(http.Header)
	headers.Set("Content-Type", "application/json")
	headers.Set("User-Agent", "Virtoka-Webhook/1")
	headers.Set("X-Virtoka-Event-ID", attempt.Event.ID)
	headers.Set("X-Virtoka-Timestamp", timestamp)
	headers.Set("X-Virtoka-Signature", "v1="+hex.EncodeToString(mac.Sum(nil)))
	return worker.client.Post(ctx, attempt.URL, headers, body)
}
