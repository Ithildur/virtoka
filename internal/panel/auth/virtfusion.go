package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/security"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

func vfLoginDigest(first, second string) [32]byte {
	return sha256.Sum256([]byte("virtfusion-login\x00" + first + "\x00" + second))
}

// VFLoginTokens issues the pair consumed by VirtFusion's browser login URL.
func (service *Service) VFLoginTokens(ctx context.Context, actor domain.AuthPrincipal, user domain.UserID, server domain.ServerID, requestID string) (string, string, time.Time, error) {
	if actor.Kind != domain.PrincipalKindAPIToken || actor.Role != domain.RoleAdministrator || !actor.HasScope("users:write") {
		return "", "", time.Time{}, ErrInvalidCredentials
	}
	first, second := rand.Text(), rand.Text()
	digest := vfLoginDigest(first, second)
	expires := service.now().UTC().Add(time.Minute)
	err := service.store.Write(ctx, func(tx *store.PlatformTx) error {
		if err := tx.IssueVFLogin(ctx, digest[:], user, server, expires); err != nil {
			return err
		}
		_, err := tx.AppendAudit(ctx, store.AuditCreate{RequestID: requestID,
			Actor: domain.PrincipalRef{Kind: actor.Kind, ID: actor.ID, Role: actor.Role}, Action: "auth.vf.issue",
			Resource: domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(server)}, Result: domain.AuditSucceeded})
		return err
	})
	return first, second, expires, err
}

// RedeemVFLogin atomically consumes both tokens and opens the customer's Panel session.
func (service *Service) RedeemVFLogin(ctx context.Context, first, second, requestID string) (SessionResult, domain.ServerID, error) {
	if first == "" || second == "" || len(first) > 128 || len(second) > 128 {
		return SessionResult{}, "", ErrInvalidCredentials
	}
	digest := vfLoginDigest(first, second)
	sessionToken, err := security.NewSessionToken()
	if err != nil {
		return SessionResult{}, "", err
	}
	csrf, err := security.NewCSRFToken()
	if err != nil {
		return SessionResult{}, "", err
	}
	now := service.now().UTC()
	var server domain.ServerID
	result := SessionResult{SessionToken: sessionToken, CSRFToken: csrf}
	err = service.store.Write(ctx, func(tx *store.PlatformTx) error {
		user, id, err := tx.ConsumeVFLogin(ctx, digest[:])
		if err != nil {
			return authenticationError(err)
		}
		server = id
		result.Session, err = tx.CreateWebSession(ctx, store.WebSessionCreate{PrincipalKind: domain.PrincipalKindUser, PrincipalID: string(user),
			TokenHash: security.SessionTokenHash(sessionToken), CSRFHash: security.CSRFTokenHash(csrf), AuthenticatedAt: now, ExpiresAt: now.Add(ticketLifetime)})
		if err != nil {
			return err
		}
		_, err = tx.AppendAudit(ctx, store.AuditCreate{RequestID: requestID, Actor: domain.PrincipalRef{Kind: domain.PrincipalKindUser, ID: string(user), Role: domain.RoleUser},
			Action: "auth.vf.login", Resource: domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(server)}, Result: domain.AuditSucceeded})
		return err
	})
	return result, server, err
}
