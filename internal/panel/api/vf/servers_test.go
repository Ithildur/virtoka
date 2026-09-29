package vf

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	keys "github.com/Ithildur/virtoka/internal/credential"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/store"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func reservedServer(t *testing.T) (*gorm.DB, *store.Platform) {
	t.Helper()
	dsn := os.Getenv("VIRTOKA_TEST_DSN")
	if dsn == "" {
		t.Skip("VIRTOKA_TEST_DSN must point to an empty migrated test database")
	}
	db, err := gorm.Open(postgres.Open(dsn))
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	t.Cleanup(func() { tx.Rollback() })
	if err := tx.Exec(reservedServerSQL).Error; err != nil {
		t.Fatal(err)
	}
	keyring, err := keys.NewKeyring()
	if err != nil {
		t.Fatal(err)
	}
	platform, err := store.OpenPlatformTool(t.Context(), tx, keyring)
	if err != nil {
		t.Fatal(err)
	}
	return tx, platform
}

func TestTerminationGrace(t *testing.T) {
	tx, platform := reservedServer(t)
	ctx := t.Context()
	owner := domain.AuthPrincipal{Kind: domain.PrincipalKindUser, ID: "owner", Role: domain.RoleUser}
	admin := domain.AuthPrincipal{Kind: domain.PrincipalKindUser, ID: "admin", Role: domain.RoleAdministrator}
	if err := tx.Exec(`
		INSERT INTO users(id,email,last_name,first_name,role,lifecycle,created_at,updated_at)
			VALUES ('guest','guest@example.test','Guest','Test','user','active',now(),now());
		INSERT INTO groups(id,creator_user_id,name,lifecycle,created_at,updated_at)
			VALUES ('team','owner','Team','active',now(),now());
		INSERT INTO group_memberships(id,group_id,user_id,role,generation,effective_from) VALUES
			('grantor','team','owner','owner',1,now()), ('member','team','guest','member',1,now());
		INSERT INTO server_delegations(id,group_id,server_id,owner_assignment_id,grantor_user_id,
			grantee_membership_id,membership_generation,generation,actions_json,effective_from)
			VALUES ('grant','team','vm','assignment','owner','member',1,1,'["server.read"]',now());
		INSERT INTO operations(id,type,actor_kind,actor_id,actor_role,input_json,input_digest,state,phase,cancellation_allowed,created_at)
			VALUES ('terminate','server.destroy','system','billing','','{}','digest','queued','termination_grace',true,now());
		INSERT INTO operation_locks(operation_id,resource_kind,resource_id,acquired_at)
			VALUES ('terminate','server','vm',now());`).Error; err != nil {
		t.Fatal(err)
	}
	checkVisibility := func(userID domain.UserID, count int) {
		t.Helper()
		servers, err := platform.ListServerSummariesFiltered(ctx, userID, store.ServerSummaryFilter{}, "", 10)
		if err != nil || len(servers) != count {
			t.Fatalf("list for %q: got %d servers, want %d: %v", userID, len(servers), count, err)
		}
		summary, err := platform.GetDashboardSummary(ctx, userID)
		if err != nil || summary.Servers != uint64(count) {
			t.Fatalf("dashboard for %q: got %d servers, want %d: %v", userID, summary.Servers, count, err)
		}
	}
	checkVisibility("owner", 0)
	checkVisibility("guest", 0)
	checkVisibility("", 1)
	if grants, err := platform.ListGroupDelegations(ctx, "team", "", domain.RoleUser, "", 10); err != nil || len(grants) != 0 {
		t.Fatalf("delegations during grace: %v, %v", grants, err)
	}
	if _, err := platform.ServerAccessFacts(ctx, "vm", time.Now(), owner); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("owner access during grace: %v", err)
	}
	if facts, err := platform.ServerAccessFacts(ctx, "vm", time.Now(), admin); err != nil || !facts.ActiveOperationLock {
		t.Fatalf("management lost the pending termination: %v", err)
	}
	if err := tx.Exec(`
		UPDATE operations SET state='cancelled', finished_at=now() WHERE id='terminate';
		DELETE FROM operation_locks WHERE operation_id='terminate';`).Error; err != nil {
		t.Fatal(err)
	}
	checkVisibility("owner", 1)
	checkVisibility("guest", 1)
	guest := domain.AuthPrincipal{Kind: domain.PrincipalKindUser, ID: "guest", Role: domain.RoleUser}
	if facts, err := platform.ServerAccessFacts(ctx, "vm", time.Now(), guest); err != nil || len(facts.Delegations) != 1 || facts.Delegations[0].GroupName != "Team" {
		t.Fatalf("delegation not restored after cancellation: %v, %v", facts.Delegations, err)
	}
	if facts, err := platform.ServerAccessFacts(ctx, "vm", time.Now(), owner); err != nil || !facts.InstallationPending || facts.ActiveOperationLock {
		t.Fatalf("reservation not restored after cancellation: %v", err)
	}
}

// The WHMCS module reads the same server before and after the customer
// submits the first installation. Neither state has a current Binding.
func TestFirstInstallation(t *testing.T) {
	tx, platform := reservedServer(t)
	h := handler{db: platform}
	for _, pending := range []bool{true, false} {
		if !pending {
			if err := tx.Exec("UPDATE server_preallocations SET operation_id = 'install' WHERE server_id = 'vm'").Error; err != nil {
				t.Fatal(err)
			}
		}
		servers, err := platform.ListServerSummariesFiltered(t.Context(), "", store.ServerSummaryFilter{HostID: 7}, "", 10)
		if err != nil || len(servers) != 1 || servers[0].InstallationPending != pending {
			t.Fatalf("host list with installation_pending=%v: %+v, %v", pending, servers, err)
		}
		request := httptest.NewRequest(http.MethodGet, "/api/vf/v1/servers/42", nil)
		request.SetPathValue("id", "42")
		response := httptest.NewRecorder()
		h.server(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("GET server with installation_pending=%v: %d %s", pending, response.Code, response.Body)
		}
		var view data[serverView]
		if err := json.Unmarshal(response.Body.Bytes(), &view); err != nil {
			t.Fatal(err)
		}
		server := view.Data
		if server.HypervisorID != 7 || server.Settings.Resources.CPU != 2 || (server.Hostname == nil) != pending {
			t.Fatalf("incorrect placement or installation state: host=%d cpu=%d hostname=%v",
				server.HypervisorID, server.Settings.Resources.CPU, server.Hostname)
		}
		nics := server.Network.Interfaces
		if len(nics) != 1 || len(nics[0].IPv4) != 252 {
			t.Fatalf("expected one /24 with one released address, got %+v", nics)
		}
		ips := nics[0].IPv4
		if ips[0].Address != "192.0.2.2" || ips[1].Address != "192.0.2.4" || ips[251].Address != "192.0.2.254" {
			t.Fatalf("unexpected address order or released address: %v", ips)
		}
	}
}

const reservedServerSQL = `
INSERT INTO platform_state(singleton,mode,instance_id,controller_epoch,credential_key_version,updated_at)
	VALUES (1,'ready','test',1,1,now());
INSERT INTO availability_zones(id,name,default_zone,created_at,updated_at)
	VALUES ('availability_zone_default','Default',true,now(),now());
INSERT INTO users(id,email,last_name,first_name,role,lifecycle,created_at,updated_at)
	VALUES ('owner','owner@example.test','User','Test','user','active',now(),now());
INSERT INTO providers(id,kind,profile,name,state,capabilities,created_at,updated_at)
	VALUES ('pve','pve','pve','pve','active',ARRAY['server.provision'],now(),now());
INSERT INTO hosts(id,provider_id,name,ssh_address,ssh_port,profile,lifecycle,maintenance,created_at,updated_at)
	VALUES (7,'pve','node7','',0,'pve','pending',false,now(),now());
INSERT INTO storage_pools(id,provider_id,host_id,name,shared,backend_identity,capacity_bytes,lifecycle,created_at,updated_at)
	VALUES ('pool','pve',7,'pool',false,'pool',100000000000,'active',now(),now());
INSERT INTO plans(id,name,lifecycle,created_at,updated_at) VALUES ('plan','Plan','active',now(),now());
INSERT INTO plan_revisions(id,plan_id,revision_number,source_draft_revision,spec_json,published_at,published_by)
	VALUES ('revision','plan',1,1,'{"system_images":{"allowed_image_ids":["image"]},"resources":{"vcpus":2},"networks":[{"ipv4_24_units":1}]}',now(),'test');
INSERT INTO servers(id,number,name,kind,lifecycle,administrative_state,created_at,updated_at)
	VALUES ('vm',42,'test','pve_qemu','provisioning','enabled',now(),now());
INSERT INTO server_assignments(id,server_id,owner_id,effective_from,actor_id) VALUES ('assignment','vm','owner',now(),'test');
INSERT INTO operations(id,type,actor_kind,actor_id,actor_role,input_json,input_digest,state,created_at,finished_at) VALUES
	('reserve','server.preallocate','system','test','','{}','digest','succeeded',now(),now()),
	('install','server.provision','system','test','','{}','digest','queued',now(),null);
INSERT INTO server_preallocations(server_id,host_id,plan_revision_id,selection_json,storage_pool_id,storage_bytes,reservation_operation_id,created_at)
	VALUES ('vm',7,'revision','{}','pool',1024,'reserve',now());
INSERT INTO networks(id,provider_id,name,kind,topology,counts_toward_allowance,anti_spoofing,firewall,migration,metering,lifecycle,created_at,updated_at)
	VALUES ('net','pve','public','public','routed',true,true,true,true,true,'active',now(),now());
INSERT INTO network_prefixes(id,family,prefix,allocation_mode,created_at,address_assignment_mode)
	VALUES ('pool4',4,'192.0.2.0/24','address',now(),'whole_24');
INSERT INTO network_prefix_bindings(prefix_id,network_id) VALUES ('pool4','net');
INSERT INTO server_nics(id,server_id,network_id,device_index,mac,firewall_enabled,rate_policy_json,lifecycle,reservation_operation_id,created_at)
	VALUES ('nic','vm','net',0,'02:00:00:00:00:01',false,'{}','reserved','reserve',now());
INSERT INTO ipv4_block_allocations(id,network_id,prefix_id,nic_id,requested_units,lifecycle,reservation_operation_id,created_at)
	VALUES ('block','net','pool4','nic',1,'reserved','reserve',now());
INSERT INTO ipv4_block_allocation_units(allocation_id,prefix_id,unit_prefix) VALUES ('block','pool4','192.0.2.0/24');
INSERT INTO ip_assignments(id,network_id,prefix_id,nic_id,ipv4_block_allocation_id,address,lifecycle,reservation_operation_id,created_at,released_at)
	SELECT 'ip'||n,'net','pool4','nic','block',('192.0.2.'||n)::inet,
		CASE WHEN n=3 THEN 'released' ELSE 'reserved' END,'reserve',now(),CASE WHEN n=3 THEN now() END
	FROM generate_series(2,254) n;`
