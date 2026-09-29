package consolestate

import (
	"testing"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
)

func TestImpersonatedConsoleUpgrade(t *testing.T) {
	registry := NewRegistry()
	customer := domain.AuthPrincipal{Kind: domain.PrincipalKindUser, ID: "ada", Role: domain.RoleUser,
		SessionID: "login", ImpersonatorID: "admin"}
	slot, err := registry.Reserve(customer, "vm")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	id, ticket, _, err := registry.Register(slot, control.ConsoleLease{Principal: customer, SessionID: customer.SessionID}, now)
	if err != nil {
		t.Fatal(err)
	}
	defer registry.Remove(id)
	identity := httpboundary.Identity{CookieAuth: true, Session: domain.WebSession{ID: "other"}, Principal: customer}
	if _, ok := registry.Claim(id, ticket, identity, now); ok {
		t.Fatal("a different browser session claimed the ticket")
	}
	identity.Session.ID = customer.SessionID
	identity.Principal = domain.AuthPrincipal{Kind: domain.PrincipalKindUser, ID: "admin", Role: domain.RoleAdministrator}
	if _, ok := registry.Claim(id, ticket, identity, now); ok {
		t.Fatal("the administrator claimed a customer ticket without the target user")
	}
	identity.Principal = customer
	identity.Principal.ID = "ben"
	if _, ok := registry.Claim(id, ticket, identity, now); ok {
		t.Fatal("another customer claimed the ticket")
	}
	identity.Principal = customer
	lease, ok := registry.Claim(id, ticket, identity, now)
	if !ok || lease.Principal.ID != customer.ID || lease.Principal.ImpersonatorID != customer.ImpersonatorID {
		t.Fatal("upgrade lost the customer tab identity")
	}
	if _, ok := registry.Claim(id, ticket, identity, now); ok {
		t.Fatal("ticket was reusable")
	}
}
