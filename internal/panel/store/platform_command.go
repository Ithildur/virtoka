package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// CommandRequest is an idempotency identity for a non-Operation HTTP mutation.
// Response bytes must never contain a bearer or another secret.
type CommandRequest struct {
	PrincipalID string
	Method      string
	Scope       string
	Key         string
	Input       json.RawMessage
	ExpiresAt   time.Time
}

// CommandReceipt is either a prior committed response or a token that the
// current transaction must complete after applying the mutation.
type CommandReceipt struct {
	request     CommandRequest
	keyHash     [sha256.Size]byte
	inputDigest string
	Response    json.RawMessage
	StatusCode  int
	Reused      bool
}

// CommandReceipt resolves a principal-scoped key before any mutation runs.
func (tx *PlatformTx) CommandReceipt(ctx context.Context, request CommandRequest) (CommandReceipt, error) {
	if request.PrincipalID == "" || request.Key == "" || len(request.Key) > 256 ||
		request.Scope == "" || len(request.Scope) > 512 || !request.ExpiresAt.After(tx.now) {
		return CommandReceipt{}, fmt.Errorf("%w: command idempotency identity is invalid", ErrInvalid)
	}
	switch request.Method {
	case "POST", "PUT", "PATCH", "DELETE":
	default:
		return CommandReceipt{}, fmt.Errorf("%w: command method is invalid", ErrInvalid)
	}
	canonical, digest, err := canonicalOperationInput(request.Input)
	if err != nil {
		return CommandReceipt{}, err
	}
	request.Input = canonical
	keyHash := sha256.Sum256(append([]byte("virtoka:command-idempotency:v1\x00"), []byte(request.Key)...))
	var storedDigest, response string
	var status int
	err = tx.rw.QueryRowContext(ctx, `SELECT input_digest, response_json, status_code
		FROM command_receipts WHERE principal_id = ? AND method = ?
		  AND resource_scope = ? AND key_hash = ?`, request.PrincipalID,
		request.Method, request.Scope, keyHash[:]).Scan(&storedDigest, &response, &status)
	if err == nil {
		if storedDigest != digest {
			return CommandReceipt{}, fmt.Errorf("%w: idempotency key was already used with different input", ErrConflict)
		}
		return CommandReceipt{request: request, keyHash: keyHash, inputDigest: digest,
			Response: json.RawMessage(response), StatusCode: status, Reused: true}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return CommandReceipt{}, err
	}
	return CommandReceipt{request: request, keyHash: keyHash, inputDigest: digest}, nil
}

// CommitCommand stores the exact non-secret response in the same transaction
// as the mutation. It must be called exactly once for a fresh receipt.
func (tx *PlatformTx) CommitCommand(ctx context.Context, receipt CommandReceipt, status int, response json.RawMessage) error {
	if receipt.Reused || receipt.request.PrincipalID == "" || status < 200 || status > 299 {
		return fmt.Errorf("%w: command receipt cannot be committed", ErrInvalid)
	}
	canonical, err := canonicalJSON(response, 1<<20)
	if err != nil {
		return fmt.Errorf("%w: command response is invalid", ErrInvalid)
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO command_receipts (
		principal_id, method, resource_scope, key_hash, input_digest,
		response_json, status_code, created_at, expires_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, receipt.request.PrincipalID,
		receipt.request.Method, receipt.request.Scope, receipt.keyHash[:], receipt.inputDigest,
		string(canonical), status, databaseTime(tx.now), databaseTime(receipt.request.ExpiresAt))
	return dbError(err)
}
