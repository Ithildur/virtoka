package store

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/release"
)

func TestReleaseUpgrade(t *testing.T) {
	ctx := t.Context()
	db := testTransaction(t)
	if err := db.Exec(`INSERT INTO platform_state(singleton, mode, instance_id, controller_epoch, credential_key_version, updated_at)
		VALUES (1, 'starting', 'test', 1, 1, now())`).Error; err != nil {
		t.Fatal(err)
	}
	platform := &Platform{db: &postgresDB{orm: db}}
	tx := &PlatformTx{rw: platform.db, now: time.Now().UTC()}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	trust, err := tx.BootstrapReleaseTrust(ctx, public)
	if err != nil {
		t.Fatal(err)
	}
	manifest := release.Manifest{Format: release.Format, DatabaseRuntime: release.BaselineDatabaseRuntime(),
		Artifacts: []release.Artifact{
			{Kind: release.ArtifactPanel, OS: "linux", Architecture: "amd64"},
			{Kind: release.ArtifactPanelInstaller, OS: "linux", Architecture: "amd64"},
			{Kind: release.ArtifactInstaller, OS: "linux"},
			{Kind: release.ArtifactNode, Profile: domain.NodeProfilePVE, OS: "linux", Architecture: "amd64"},
			{Kind: release.ArtifactNode, Profile: domain.NodeProfileNativeQEMU, OS: "linux", Architecture: "amd64"},
			{Kind: release.ArtifactWeb}, {Kind: release.ArtifactNotices}, {Kind: release.ArtifactSBOM},
		}}
	for i := range manifest.Artifacts {
		a := &manifest.Artifacts[i]
		a.ID = string(a.Kind) + string(a.Profile)
		a.File, a.Size, a.SHA256 = a.ID, 1, release.Digest([]byte("x"))
		if a.Kind == release.ArtifactNode {
			a.BusinessProtocol, a.MaintenanceProtocol = nodeproto.ProtocolBusinessV1, nodeproto.ProtocolMaintenanceV1
		}
	}
	importVersion := func(product string) (release.Imported, error) {
		t.Helper()
		manifest.ProductVersion, manifest.NodeVersion = product, product
		raw, signature, err := release.Sign(private, manifest)
		if err != nil {
			t.Fatal(err)
		}
		return tx.ImportRelease(ctx, raw, signature, trust.Sequence)
	}
	const installed, target = "0.0.1-alpha.9", "0.0.1-alpha.10"
	initial, err := importVersion(installed)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.InitializePlatformRelease(ctx, installed, initial.Digest); err != nil {
		t.Fatal(err)
	}
	if _, err := importVersion(installed); err != nil {
		t.Fatalf("retry: %v", err)
	}
	manifest.Artifacts[0].SHA256 = release.Digest([]byte("y"))
	for _, rejected := range []string{installed, installed + "+rebuild", "0.0.1-alpha.8"} {
		if _, err := importVersion(rejected); !errors.Is(err, ErrConflict) {
			t.Fatalf("import %s: %v", rejected, err)
		}
	}
	candidate, err := importVersion(target)
	if err != nil {
		t.Fatal(err)
	}
	update, err := tx.BeginReleaseUpdate(ctx, target, domain.PrincipalRef{Kind: domain.PrincipalKindUser, ID: "admin", Role: domain.RoleAdministrator})
	if err != nil {
		t.Fatal(err)
	}
	for _, phase := range []release.UpdatePhase{release.UpdateDraining, release.UpdatePanelStaging, release.UpdateSchemaMigration, release.UpdateCommitting} {
		update, err = tx.AdvanceReleaseUpdate(ctx, update.ID, update.Phase, phase)
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.CompleteReleaseUpdate(ctx, update.ID); err != nil {
		t.Fatal(err)
	}
	if current, digest, err := platform.CurrentRelease(ctx); err != nil || current != target || digest != candidate.Digest {
		t.Fatalf("installed %q, %q: %v", current, digest, err)
	}
	if _, err := tx.BeginReleaseUpdate(ctx, installed, update.Actor); !errors.Is(err, ErrConflict) {
		t.Fatalf("rollback to previously imported release: %v", err)
	}
}
