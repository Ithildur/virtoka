package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Ithildur/virtoka/internal/domain"
)

const maximumUserSSHKeys = 10

// CreateUserSSHKey adds one active named public key to a user account.
func (s *Platform) CreateUserSSHKey(ctx context.Context, userID domain.UserID, name, publicKey string,
	actor domain.PrincipalRef, requestID string) (domain.UserSSHKey, error) {
	var key domain.UserSSHKey
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		key, err = tx.createUserSSHKey(ctx, userID, name, publicKey)
		if err != nil {
			return err
		}
		after, _ := json.Marshal(struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			Fingerprint string `json:"fingerprint"`
		}{key.ID, key.Name, key.Fingerprint})
		_, err = tx.AppendAudit(ctx, AuditCreate{
			RequestID: requestID, Actor: actor, Action: "user.ssh_key.create",
			Resource: domain.ResourceRef{Kind: domain.ResourceKindUser, ID: string(userID)},
			OwnerID:  userID, After: after, Result: domain.AuditSucceeded,
		})
		return err
	})
	return key, err
}

func (tx *PlatformTx) createUserSSHKey(ctx context.Context, userID domain.UserID,
	name, publicKey string) (domain.UserSSHKey, error) {
	name = strings.TrimSpace(name)
	if userID == "" || name == "" || len([]rune(name)) > 80 || !utf8.ValidString(name) ||
		strings.ContainsAny(name, "\x00\r\n") {
		return domain.UserSSHKey{}, fmt.Errorf("%w: SSH key name is invalid", ErrInvalid)
	}
	canonical, fingerprint, err := domain.NormalizeSSHPublicKey(publicKey)
	if err != nil {
		return domain.UserSSHKey{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	var lifecycle domain.UserLifecycle
	var count int
	if err := tx.rw.QueryRowContext(ctx, `SELECT lifecycle,
		(SELECT COUNT(*) FROM user_ssh_keys WHERE user_id = users.id AND revoked_at IS NULL)
		FROM users WHERE id = ?`, userID).Scan(&lifecycle, &count); err != nil {
		if errorsIsNoRows(err) {
			return domain.UserSSHKey{}, ErrNotFound
		}
		return domain.UserSSHKey{}, err
	}
	if lifecycle != domain.UserLifecycleActive {
		return domain.UserSSHKey{}, fmt.Errorf("%w: only an active user can add SSH keys", ErrConflict)
	}
	if count >= maximumUserSSHKeys {
		return domain.UserSSHKey{}, fmt.Errorf("%w: an account can have at most %d active SSH keys", ErrConflict, maximumUserSSHKeys)
	}
	id, err := newID("ssh-key")
	if err != nil {
		return domain.UserSSHKey{}, err
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO user_ssh_keys (
		id, user_id, name, public_key, fingerprint, created_at
	) VALUES (?, ?, ?, ?, ?, ?)`, id, userID, name, canonical, fingerprint, databaseTime(tx.now)); err != nil {
		return domain.UserSSHKey{}, dbError(err)
	}
	return domain.UserSSHKey{ID: id, UserID: userID, Name: name, PublicKey: canonical,
		Fingerprint: fingerprint, CreatedAt: tx.now}, nil
}

// ListUserSSHKeys returns the bounded active key set in creation order.
func (s *Platform) ListUserSSHKeys(ctx context.Context, userID domain.UserID) ([]domain.UserSSHKey, error) {
	if userID == "" {
		return nil, fmt.Errorf("%w: user ID is required", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, user_id, name, public_key, fingerprint, created_at
		FROM user_ssh_keys WHERE user_id = ? AND revoked_at IS NULL ORDER BY created_at, id LIMIT 11`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := make([]domain.UserSSHKey, 0, maximumUserSSHKeys)
	for rows.Next() {
		var key domain.UserSSHKey
		var createdAt time.Time
		if err := rows.Scan(&key.ID, &key.UserID, &key.Name, &key.PublicKey, &key.Fingerprint, &createdAt); err != nil {
			return nil, err
		}
		key.CreatedAt, err = readTime(createdAt)
		if err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(keys) > maximumUserSSHKeys {
		return nil, fmt.Errorf("stored user SSH key limit is invalid")
	}
	return keys, nil
}

// RevokeUserSSHKey removes one key from future selections without changing
// immutable Operation snapshots that already contain its public material.
func (s *Platform) RevokeUserSSHKey(ctx context.Context, userID domain.UserID, keyID string,
	actor domain.PrincipalRef, requestID string) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		var name, fingerprint string
		if err := tx.rw.QueryRowContext(ctx, `SELECT name, fingerprint FROM user_ssh_keys
			WHERE id = ? AND user_id = ? AND revoked_at IS NULL`, keyID, userID).Scan(&name, &fingerprint); err != nil {
			if errorsIsNoRows(err) {
				return ErrNotFound
			}
			return err
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE user_ssh_keys SET revoked_at = ?
			WHERE id = ? AND user_id = ? AND revoked_at IS NULL`, databaseTime(tx.now), keyID, userID)
		if err != nil {
			return err
		}
		if affected, _ := result.RowsAffected(); affected != 1 {
			return ErrConflict
		}
		before, _ := json.Marshal(struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			Fingerprint string `json:"fingerprint"`
		}{keyID, name, fingerprint})
		_, err = tx.AppendAudit(ctx, AuditCreate{
			RequestID: requestID, Actor: actor, Action: "user.ssh_key.revoke",
			Resource: domain.ResourceRef{Kind: domain.ResourceKindUser, ID: string(userID)},
			OwnerID:  userID, Before: before, Result: domain.AuditSucceeded,
		})
		return err
	})
}

func selectedGuestSSHAccess(ctx context.Context, queryer sqlQueryer, userID domain.UserID,
	username string, ids []string) (*domain.GuestSSHAccess, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if userID == "" || len(ids) > maximumUserSSHKeys {
		return nil, fmt.Errorf("%w: SSH key selection is invalid", ErrInvalid)
	}
	access := &domain.GuestSSHAccess{Username: username, PublicKeys: make([]string, 0, len(ids))}
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id == "" {
			return nil, fmt.Errorf("%w: SSH key selection is invalid", ErrInvalid)
		}
		if _, duplicate := seen[id]; duplicate {
			return nil, fmt.Errorf("%w: SSH key selection contains a duplicate", ErrInvalid)
		}
		seen[id] = struct{}{}
		var publicKey string
		if err := queryer.QueryRowContext(ctx, `SELECT public_key FROM user_ssh_keys
			WHERE id = ? AND user_id = ? AND revoked_at IS NULL`, id, userID).Scan(&publicKey); err != nil {
			if errorsIsNoRows(err) {
				return nil, fmt.Errorf("%w: selected SSH key is unavailable", ErrConflict)
			}
			return nil, err
		}
		access.PublicKeys = append(access.PublicKeys, publicKey)
	}
	if err := access.Validate(); err != nil {
		return nil, fmt.Errorf("stored SSH key selection is invalid: %w", err)
	}
	return access, nil
}
