package store

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func testTransaction(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("VIRTOKA_TEST_DSN")
	if dsn == "" {
		t.Skip("VIRTOKA_TEST_DSN must point to an empty migrated test database")
	}
	orm, err := gorm.Open(postgres.Open(dsn))
	if err != nil {
		t.Fatal(err)
	}
	conn, err := orm.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	transaction := orm.Begin()
	t.Cleanup(func() { transaction.Rollback() })
	return transaction
}

func TestImpersonationTabs(t *testing.T) {
	transaction := testTransaction(t)
	if err := transaction.Exec(`INSERT INTO users(id,email,last_name,first_name,role,lifecycle,created_at,updated_at) VALUES
		('staff','staff@example.test','Staff','Test','administrator','active',now(),now()),
		('ada','ada@example.test','Ada','Test','user','active',now(),now()),
		('ben','ben@example.test','Ben','Test','user','active',now(),now())`).Error; err != nil {
		t.Fatal(err)
	}
	ctx, now := t.Context(), time.Now().UTC()
	platform := &Platform{db: &postgresDB{orm: transaction}}
	tx := &PlatformTx{rw: platform.db, now: now}
	createSession := func(id string, hash [32]byte) string {
		t.Helper()
		session, err := tx.CreateWebSession(ctx, WebSessionCreate{
			PrincipalKind: domain.PrincipalKindUser, PrincipalID: id, TokenHash: hash,
			AuthenticatedAt: now, ExpiresAt: now.Add(time.Hour),
		})
		if err != nil {
			t.Fatal(err)
		}
		return session.ID
	}
	token := [32]byte{1}
	parent := createSession("staff", token)
	customer := createSession("ada", [32]byte{2})
	check := func(target domain.UserID, want string) {
		t.Helper()
		principal, session, _, err := platform.PrincipalBySessionHash(ctx, token, target, now)
		console, consoleErr := platform.PrincipalBySessionID(ctx, parent, target, now)
		if want == "" {
			if !errors.Is(err, ErrNotFound) || !errors.Is(consoleErr, ErrNotFound) {
				t.Fatalf("invalid target resolved: HTTP %v, console %v", err, consoleErr)
			}
			return
		}
		if err != nil || consoleErr != nil || session.PrincipalID != "staff" || principal.ID != want || console.ID != want {
			t.Fatalf("want %q, got HTTP %q (%v), console %q (%v)", want, principal.ID, err, console.ID, consoleErr)
		}
		if target == "" && (principal.Role != domain.RoleAdministrator || principal.Impersonating()) ||
			target != "" && (principal.Role != domain.RoleUser || string(principal.OwnerScopeID) != want || principal.ImpersonatorID != "staff" || principal.ImpersonatedUserID() != target) {
			t.Fatalf("wrong identity for %q: %+v", want, principal)
		}
	}
	check("", "staff")
	check("ada", "ada")
	check("ben", "ben")
	check("staff", "")
	check("missing", "")
	ada, err := platform.PrincipalBySessionID(ctx, parent, "ada", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.AppendAudit(WithImpersonationAudit(ctx, ada), AuditCreate{
		RequestID: "profile-edit", Action: "user.profile.change", Result: domain.AuditSucceeded,
		Actor:    domain.PrincipalRef{Kind: ada.Kind, ID: ada.ID, Role: ada.Role},
		Resource: domain.ResourceRef{Kind: domain.ResourceKindUser, ID: ada.ID},
	}); err != nil {
		t.Fatal(err)
	}
	events, err := platform.ListAuditEvents(ctx, ListCursor{}, 10, ListSearch{Query: "ada@example.test"})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Actor.ID != "staff" || events[0].Actor.Role != domain.RoleAdministrator ||
		events[0].ImpersonatedUserID != "ada" || events[0].ImpersonatedUserName != "Ada" {
		t.Fatalf("audit lost the administrator or customer: %+v", events)
	}
	if _, err := platform.PrincipalBySessionID(ctx, customer, "ben", now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("customer could impersonate another user: %v", err)
	}
	// Renewing the administrator session also keeps idle customer tabs valid.
	tx.now = now.Add(30 * time.Minute)
	next := [32]byte{3}
	if err := tx.RenewWebSession(ctx, parent, token, next, [32]byte{4}, time.Hour, time.Minute); err != nil {
		t.Fatal(err)
	}
	token = next
	now = now.Add(time.Hour)
	tx.now = now
	check("", "staff")
	check("ada", "ada")
	check("ben", "ben")
	if err := transaction.Exec("UPDATE users SET lifecycle = 'suspended' WHERE id = 'ada'").Error; err != nil {
		t.Fatal(err)
	}
	check("ada", "")
	check("ben", "ben")
	check("", "staff")
	if err := tx.RevokeWebSession(ctx, parent); err != nil {
		t.Fatal(err)
	}
	check("ben", "")
}
