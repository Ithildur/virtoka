package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// HostIdentityRotationCreate contains generated key material and the exact
// command identity. Only the encrypted private key is persisted.
type HostIdentityRotationCreate struct {
	HostID      domain.HostID
	PublicKey   string
	PrivateKey  []byte
	Actor       domain.PrincipalRef
	Idempotency domain.OperationIdempotency
	RequestID   string
}

// HostIdentityRotationResult identifies a durable resumable transition.
type HostIdentityRotationResult struct {
	Operation domain.Operation    `json:"operation"`
	Previous  domain.HostIdentity `json:"previous"`
	Candidate domain.HostIdentity `json:"candidate"`
	Reused    bool                `json:"reused"`
}

// GetHostIdentity reads public lifecycle metadata for one exact key.
func (s *Platform) GetHostIdentity(ctx context.Context, hostID domain.HostID,
	identityID string) (domain.HostIdentity, error) {
	return getHostIdentity(ctx, s.db, hostID, identityID)
}

// ListHostIdentities returns the complete small key lifecycle ordered by generation.
func (s *Platform) ListHostIdentities(ctx context.Context, hostID domain.HostID) ([]domain.HostIdentity, error) {
	rows, err := s.db.QueryContext(ctx, hostIdentitySelect+" WHERE host_id = ? ORDER BY generation", hostID)
	if err != nil {
		return nil, err
	}
	return collectRows(rows, 0, scanHostIdentity)
}

// ListPendingHostIdentityRotations returns bounded local-control work that is
// deliberately excluded from the Provider dispatcher.
func (s *Platform) ListPendingHostIdentityRotations(ctx context.Context, limit int) ([]domain.OperationID, error) {
	if limit < 1 || limit > 500 {
		return nil, fmt.Errorf("%w: identity rotation page size must be between 1 and 500", ErrInvalid)
	}
	return s.pendingHostOperations(ctx, domain.OperationTypeHostIdentityRotate, limit)
}

// CreateHostIdentityRotation atomically creates the pending encrypted key and
// its Host-locked Operation. A repeated command returns the exact same keys.
func (s *Platform) CreateHostIdentityRotation(ctx context.Context,
	input HostIdentityRotationCreate) (HostIdentityRotationResult, error) {
	var result HostIdentityRotationResult
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		result, err = tx.createHostIdentityRotation(ctx, input)
		return err
	})
	return result, err
}

func (tx *PlatformTx) createHostIdentityRotation(ctx context.Context,
	input HostIdentityRotationCreate) (HostIdentityRotationResult, error) {
	if input.HostID <= 0 || input.RequestID == "" || input.Idempotency.Method == "" ||
		input.Idempotency.ResourceScope == "" || !input.Idempotency.ExpiresAt.After(tx.now) {
		return HostIdentityRotationResult{}, fmt.Errorf("%w: Host identity rotation command is incomplete", ErrInvalid)
	}
	if err := validateOperationActor(input.Actor); err != nil {
		return HostIdentityRotationResult{}, err
	}
	requestRaw, err := json.Marshal(struct {
		HostID domain.HostID `json:"host_id"`
	}{HostID: input.HostID})
	if err != nil {
		return HostIdentityRotationResult{}, err
	}
	canonicalRequest, requestDigest, err := canonicalOperationInput(requestRaw)
	if err != nil {
		return HostIdentityRotationResult{}, err
	}
	if existingID, existingDigest, found, err := tx.idempotentOperation(ctx, input.Actor.ID, input.Idempotency); err != nil {
		return HostIdentityRotationResult{}, err
	} else if found {
		if existingDigest != requestDigest {
			return HostIdentityRotationResult{}, fmt.Errorf("%w: idempotency key was already used with different input", ErrConflict)
		}
		operation, err := tx.GetOperation(ctx, existingID)
		if err != nil {
			return HostIdentityRotationResult{}, err
		}
		if operation.Type != domain.OperationTypeHostIdentityRotate {
			return HostIdentityRotationResult{}, fmt.Errorf("stored idempotency record references the wrong Operation type")
		}
		intent, err := decodeHostIdentityRotation(operation.Input)
		if err != nil || intent.HostID != input.HostID {
			return HostIdentityRotationResult{}, fmt.Errorf("stored Host identity rotation is invalid")
		}
		previous, err := tx.getHostIdentity(ctx, input.HostID, intent.PreviousIdentityID)
		if err != nil {
			return HostIdentityRotationResult{}, err
		}
		candidate, err := tx.getHostIdentity(ctx, input.HostID, intent.CandidateIdentityID)
		if err != nil {
			return HostIdentityRotationResult{}, err
		}
		return HostIdentityRotationResult{Operation: operation, Previous: previous,
			Candidate: candidate, Reused: true}, nil
	}
	host, err := tx.GetHost(ctx, input.HostID)
	if err != nil {
		return HostIdentityRotationResult{}, err
	}
	if host.InstallationID == "" || host.Lifecycle != domain.HostLifecycleEnrolled {
		return HostIdentityRotationResult{}, fmt.Errorf("%w: only an installed Host can rotate identity", ErrConflict)
	}
	var activeID string
	if err := tx.rw.QueryRowContext(ctx, `SELECT id FROM host_identities
		WHERE host_id = ? AND state = 'active'`, input.HostID).Scan(&activeID); err != nil {
		if errorsIsNoRows(err) {
			return HostIdentityRotationResult{}, fmt.Errorf("%w: Host has no active identity", ErrConflict)
		}
		return HostIdentityRotationResult{}, err
	}
	var unfinished int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM host_identities
		WHERE host_id = ? AND state IN ('pending', 'retiring')`, input.HostID).Scan(&unfinished); err != nil {
		return HostIdentityRotationResult{}, err
	}
	if unfinished != 0 {
		return HostIdentityRotationResult{}, fmt.Errorf("%w: Host already has a rotation_pending identity", ErrConflict)
	}
	previous, err := tx.getHostIdentity(ctx, input.HostID, activeID)
	if err != nil {
		return HostIdentityRotationResult{}, err
	}
	candidate, err := tx.CreateHostIdentity(ctx, input.HostID, input.PublicKey, input.PrivateKey)
	if err != nil {
		return HostIdentityRotationResult{}, err
	}
	intent := domain.HostIdentityRotationIntent{
		HostID: input.HostID, PreviousIdentityID: previous.ID, CandidateIdentityID: candidate.ID,
		PreviousPublicKey: previous.PublicKey, CandidatePublicKey: candidate.PublicKey,
	}
	operationInput, err := json.Marshal(intent)
	if err != nil {
		return HostIdentityRotationResult{}, err
	}
	operation, reused, err := tx.CreateOperation(ctx, domain.OperationCreate{
		Type: domain.OperationTypeHostIdentityRotate, Actor: input.Actor,
		Input: operationInput, IdempotencyInput: canonicalRequest,
		Resources: []domain.ResourceRef{
			{Kind: domain.ResourceKindProvider, ID: string(host.ProviderID)},
			{Kind: domain.ResourceKindHost, ID: fmt.Sprint(host.ID)},
		},
		Locks: []domain.OperationLock{{
			Resource:   domain.ResourceRef{Kind: domain.ResourceKindHost, ID: fmt.Sprint(host.ID)},
			Generation: uint64(candidate.Generation),
		}},
		Idempotency: input.Idempotency, RequestID: input.RequestID,
	})
	if err != nil {
		return HostIdentityRotationResult{}, err
	}
	if reused {
		return HostIdentityRotationResult{}, fmt.Errorf("idempotency changed during one write transaction")
	}
	return HostIdentityRotationResult{Operation: operation, Previous: previous, Candidate: candidate}, nil
}

func decodeHostIdentityRotation(raw json.RawMessage) (domain.HostIdentityRotationIntent, error) {
	var intent domain.HostIdentityRotationIntent
	if err := json.Unmarshal(raw, &intent); err != nil || intent.HostID <= 0 ||
		intent.PreviousIdentityID == "" || intent.CandidateIdentityID == "" ||
		intent.PreviousPublicKey == "" || intent.CandidatePublicKey == "" ||
		intent.PreviousIdentityID == intent.CandidateIdentityID ||
		intent.PreviousPublicKey == intent.CandidatePublicKey {
		return domain.HostIdentityRotationIntent{}, fmt.Errorf("Host identity rotation input is invalid")
	}
	return intent, nil
}

func (tx *PlatformTx) getHostIdentity(ctx context.Context, hostID domain.HostID, identityID string) (domain.HostIdentity, error) {
	return getHostIdentity(ctx, tx.rw, hostID, identityID)
}

const hostIdentitySelect = `SELECT id, host_id, public_key, cipher_version,
	generation, key_version, state, created_at, activated_at, revoked_at
	FROM host_identities`

func getHostIdentity(ctx context.Context, queryer sqlQueryer, hostID domain.HostID, identityID string) (domain.HostIdentity, error) {
	return scanHostIdentity(queryer.QueryRowContext(ctx, hostIdentitySelect+" WHERE host_id = ? AND id = ?", hostID, identityID))
}

func scanHostIdentity(row scanner) (domain.HostIdentity, error) {
	var identity domain.HostIdentity
	var created time.Time
	var activated, revoked sql.NullTime
	err := row.Scan(
		&identity.ID, &identity.HostID, &identity.PublicKey, &identity.CipherVersion,
		&identity.Generation, &identity.KeyVersion, &identity.State,
		&created, &activated, &revoked)
	if errorsIsNoRows(err) {
		return domain.HostIdentity{}, ErrNotFound
	}
	if err != nil {
		return domain.HostIdentity{}, err
	}
	identity.CreatedAt, err = readTime(created)
	if err != nil {
		return domain.HostIdentity{}, err
	}
	identity.ActivatedAt, err = timePtr(activated)
	if err != nil {
		return domain.HostIdentity{}, err
	}
	identity.RevokedAt, err = timePtr(revoked)
	return identity, err
}
