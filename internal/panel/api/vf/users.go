package vf

import (
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

type createUser struct {
	Name       string      `json:"name"`
	Email      string      `json:"email"`
	ExternalID json.Number `json:"extRelationId,omitempty"`
	Relation   string      `json:"relStr,omitempty"`
}

type userView struct {
	Admin         bool      `json:"admin"`
	TwoFactorAuth bool      `json:"twoFactorAuth"`
	SelfService   int       `json:"selfService"`
	ID            int64     `json:"id"`
	ExternalID    *int64    `json:"extRelationId" jsonschema:"nullable"`
	Relation      string    `json:"relStr,omitempty"`
	Name          string    `json:"name"`
	Email         string    `json:"email"`
	Suspended     bool      `json:"suspended"`
	Created       time.Time `json:"created"`
	Updated       time.Time `json:"updated"`
	Password      string    `json:"password,omitempty"`
}

type credential struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type loginResponse struct {
	Authentication struct {
		Tokens           map[string]string `json:"tokens"`
		Endpoint         string            `json:"endpoint"`
		EndpointComplete string            `json:"endpoint_complete"`
		Expiry           struct {
			TTL     int       `json:"ttl"`
			Expires time.Time `json:"expires"`
		} `json:"expiry"`
	} `json:"authentication"`
}

func (h *handler) loginTokens(w http.ResponseWriter, r *http.Request) {
	user, _, err := h.relatedUser(r)
	if err != nil {
		failure(w, r, err, "user not found")
		return
	}
	id, err := h.serverID(r)
	if err != nil {
		failure(w, r, err, "server not found")
		return
	}
	first, second, expires, err := h.auth.VFLoginTokens(r.Context(), httpboundary.AccountPrincipal(r), user.ID, id, httpboundary.RequestID(r.Context()))
	if err != nil {
		failure(w, r, err, "server not found")
		return
	}
	var result loginResponse
	a := &result.Authentication
	a.Tokens = map[string]string{"1": first, "2": second}
	a.Endpoint = "/token_authenticate"
	a.EndpointComplete = a.Endpoint + "/?" + url.Values{"1": {first}, "2": {second}}.Encode()
	a.Expiry.TTL, a.Expiry.Expires = 60, expires
	httpboundary.WriteJSON(w, 200, data[loginResponse]{result})
}

func viewUser(user domain.User, relation store.VFUserRelation) userView {
	v := userView{ID: user.Number, Relation: relation.String, Name: user.FirstName + " " + user.LastName,
		Email: user.Email, Suspended: user.Lifecycle != domain.UserLifecycleActive, Created: user.CreatedAt, Updated: user.UpdatedAt}
	if relation.ExternalID != 0 {
		v.ExternalID = &relation.ExternalID
	}
	return v
}

func (h *handler) relatedUser(r *http.Request) (domain.User, store.VFUserRelation, error) {
	var ref store.VFUserRelation
	value := r.PathValue("ref")
	if r.URL.Query().Get("relStr") == "true" {
		ref.String = value
	} else {
		var err error
		ref.ExternalID, err = strconv.ParseInt(value, 10, 64)
		if err != nil || ref.ExternalID <= 0 {
			return domain.User{}, ref, store.ErrNotFound
		}
	}
	u, err := h.db.VFUser(r.Context(), ref)
	return u, ref, err
}

func (h *handler) user(w http.ResponseWriter, r *http.Request) {
	u, ref, err := h.relatedUser(r)
	if err != nil {
		failure(w, r, err, "user not found")
		return
	}
	mfa, err := h.db.UserMFAStatus(r.Context(), u.ID)
	if err != nil {
		failure(w, r, err, "user not found")
		return
	}
	v := viewUser(u, ref)
	v.TwoFactorAuth = mfa.Enabled
	httpboundary.WriteJSON(w, 200, data[userView]{v})
}

func (h *handler) createUser(w http.ResponseWriter, r *http.Request) {
	var in createUser
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		httpboundary.WriteJSON(w, 422, validation{[]string{"invalid user details"}})
		return
	}
	ref := store.VFUserRelation{String: in.Relation}
	if in.ExternalID != "" {
		id, err := in.ExternalID.Int64()
		if err != nil || id <= 0 || ref.String != "" {
			httpboundary.WriteJSON(w, 422, validation{[]string{"invalid external relation"}})
			return
		}
		ref.ExternalID = id
	}
	names := strings.Fields(in.Name)
	if len(names) < 2 || (ref.ExternalID == 0 && ref.String == "") {
		httpboundary.WriteJSON(w, 422, validation{[]string{"name and external relation are required"}})
		return
	}
	password := rand.Text()
	u, _, err := h.management.CreateVFUser(r.Context(), httpboundary.AccountPrincipal(r), command(r), control.UserCreate{
		FirstName: names[0], LastName: strings.Join(names[1:], " "), Email: in.Email, Password: password,
	}, ref)
	if err != nil {
		failure(w, r, err, "user not found")
		return
	}
	v := viewUser(u, ref)
	v.Password = password
	httpboundary.WriteJSON(w, 201, data[userView]{v})
}

func (h *handler) resetPassword(w http.ResponseWriter, r *http.Request) {
	u, _, err := h.relatedUser(r)
	if err != nil {
		failure(w, r, err, "user not found")
		return
	}
	password := rand.Text()
	u, _, err = h.management.ResetUserPassword(r.Context(), httpboundary.AccountPrincipal(r), command(r), u.ID, control.UserPasswordReset{Password: password})
	if err != nil {
		failure(w, r, err, "user not found")
		return
	}
	httpboundary.WriteJSON(w, 201, data[credential]{credential{u.Email, password}})
}
