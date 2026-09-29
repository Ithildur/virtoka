package system

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/store"
	releasepkg "github.com/Ithildur/virtoka/internal/release"
)

type releaseTrustRotationInput struct {
	PublicKeyPEM string `json:"public_key_pem"`
	Signature    []byte `json:"signature"`
}

type releaseTrustRotationResult struct {
	Sequence    uint64 `json:"sequence"`
	Fingerprint string `json:"fingerprint"`
}

type rotateCredentialKeyView struct {
	KeyVersion uint32 `json:"key_version"`
}

func rotateCredentialKeyRoute(r *routes.Blueprint, h *handler) {
	r.Post("/credential-key/rotations", "", h.rotateCredentialKeyHandler,
		routing.JSON[rotateCredentialKeyView](200),
		routing.Idempotency(),
	)
}

func (server *handler) rotateCredentialKeyHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "settings:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	actor := httpboundary.Principal(request)
	if !actor.HasActionAuthentication(time.Now().UTC(), 10*time.Minute) {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorRecentAuthenticationRequired,
			Message: "recent browser authentication is required", Status: http.StatusForbidden})
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	version, err := server.Responder.Store.RotateCredentialKey(request.Context(), server.credentialKeyPath,
		actor, httpboundary.RequestID(request.Context()), key)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, rotateCredentialKeyView{KeyVersion: version})
}

func rotateReleaseTrustRoute(r *routes.Blueprint, h *handler) {
	r.Post("/release-trust/rotations", "", h.rotateReleaseTrustHandler,
		routing.Body[releaseTrustRotationInput](),
		routing.JSON[releaseTrustRotationResult](200),
		routing.Idempotency(),
	)
}

func (server *handler) rotateReleaseTrustHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "settings:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	actor := httpboundary.Principal(request)
	if !actor.HasActionAuthentication(time.Now().UTC(), 10*time.Minute) {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorRecentAuthenticationRequired,
			Message: "recent browser authentication is required", Status: http.StatusForbidden})
		return
	}
	var input releaseTrustRotationInput
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	publicKey, err := releasepkg.ParseTrustKeyPEM([]byte(input.PublicKeyPEM))
	if err != nil {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed,
			Message: "release trust key must be an Ed25519 public key", Status: http.StatusBadRequest, Cause: err})
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var result releaseTrustRotationResult
	err = server.Responder.Store.Write(request.Context(), func(tx *store.PlatformTx) error {
		commandInput, err := json.Marshal(input)
		if err != nil {
			return err
		}
		receipt, err := tx.CommandReceipt(request.Context(), store.CommandRequest{
			PrincipalID: actor.ID, Method: "POST", Scope: "/api/v1/system/release-trust/rotations",
			Key: key, Input: commandInput, ExpiresAt: time.Now().UTC().Add(30 * 24 * time.Hour),
		})
		if err != nil {
			return err
		}
		if receipt.Reused {
			return json.Unmarshal(receipt.Response, &result)
		}
		record, err := tx.RotateReleaseTrust(request.Context(), publicKey, input.Signature)
		if err != nil {
			return err
		}
		fingerprint := sha256.Sum256(record.PublicKey)
		result = releaseTrustRotationResult{Sequence: record.Sequence,
			Fingerprint: "SHA256:" + fmt.Sprintf("%x", fingerprint[:])}
		response, err := json.Marshal(result)
		if err != nil {
			return err
		}
		if _, err := tx.AppendAudit(request.Context(), store.AuditCreate{
			RequestID: httpboundary.RequestID(request.Context()),
			Actor:     domain.PrincipalRef{Kind: actor.Kind, ID: actor.ID, Role: actor.Role},
			Action:    "release.trust.rotated",
			Resource:  domain.ResourceRef{Kind: domain.ResourceKindRelease, ID: fmt.Sprint(record.Sequence)},
			After:     response, Result: domain.AuditSucceeded,
		}); err != nil {
			return err
		}
		return tx.CommitCommand(request.Context(), receipt, http.StatusOK, response)
	})
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, result)
}
