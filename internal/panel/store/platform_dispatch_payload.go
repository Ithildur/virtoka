package store

import (
	"encoding/json"
	"fmt"

	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const maximumDispatchPayloadBytes = 1 << 20

func buildDispatchPayload[T any](request *T, operation *nodeproto.OperationMeta, inputDigest func(T) (string, error)) ([]byte, string, error) {
	digest, err := inputDigest(*request)
	if err != nil {
		return nil, "", fmt.Errorf("compute input digest: %w", err)
	}
	operation.InputDigest = digest
	payload, err := json.Marshal(request)
	if err != nil {
		return nil, "", fmt.Errorf("marshal payload: %w", err)
	}
	if len(payload) > maximumDispatchPayloadBytes {
		return nil, "", fmt.Errorf("dispatch payload is %d bytes, limit is %d", len(payload), maximumDispatchPayloadBytes)
	}
	return payload, digest, nil
}
