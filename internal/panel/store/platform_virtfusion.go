package store

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/netip"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// VFUserRelation links a WHMCS installation's customer to a Panel account.
type VFUserRelation struct {
	ExternalID int64
	String     string
}

// VFService reserves a WHMCS service once, even after operation keys expire.
func (tx *PlatformTx) VFService(ctx context.Context, ref string, numbers map[string]int64, create ProvisioningIntentCreate) (domain.Server, bool, error) {
	owner, err := vfUserID(ctx, tx.rw, numbers["userId"])
	if err != nil {
		return domain.Server{}, false, err
	}
	raw, err := json.Marshal(numbers)
	if err != nil {
		return domain.Server{}, false, err
	}
	var id domain.ServerID
	var matches bool
	err = tx.rw.QueryRowContext(ctx, `SELECT v.server_id, v.request_json = ?::jsonb
		AND s.lifecycle NOT IN ('deleted','destroying') AND EXISTS (
			SELECT 1 FROM server_assignments a WHERE a.server_id = s.id AND a.owner_id = ?
			AND a.cancelled_at IS NULL AND a.effective_from <= ? AND (a.effective_until IS NULL OR a.effective_until > ?)
		) FROM vf_services v JOIN servers s ON s.id = v.server_id WHERE v.service_ref = ?`,
		string(raw), owner, tx.now, tx.now, ref).Scan(&id, &matches)
	if err == nil {
		if !matches {
			return domain.Server{}, false, fmt.Errorf("%w: WHMCS service already provisioned", ErrConflict)
		}
		server, err := tx.GetServer(ctx, id)
		return server, true, err
	}
	if !errorsIsNoRows(err) {
		return domain.Server{}, false, err
	}

	options := maps.Clone(numbers)
	delete(options, "packageId")
	delete(options, "hypervisorId")
	delete(options, "userId")
	intent, err := tx.vfOffer(ctx, numbers["packageId"], numbers["hypervisorId"], options)
	if err != nil {
		return domain.Server{}, false, err
	}
	intent.OwnerID = owner
	server, err := tx.CreatePreallocation(ctx, intent, create.Actor, create.RequestID, create.Idempotency, create.CapacityFreshAfter)
	if err != nil {
		return domain.Server{}, false, err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO vf_services(service_ref,server_id,request_json) VALUES (?,?,?)`, ref, server.ID, string(raw))
	return server, false, dbError(err)
}

func (tx *PlatformTx) vfOffer(ctx context.Context, pkg, group int64, options map[string]int64) (domain.ProvisionServerIntent, error) {
	raw, err := json.Marshal(options)
	if err != nil {
		return domain.ProvisionServerIntent{}, err
	}
	var input domain.ProvisionServerIntent
	var specJSON, planJSON string
	var available bool
	err = tx.rw.QueryRowContext(ctx, `SELECT o.host_id,o.plan_revision_id,p.spec_json,revision.spec_json,
		profile.lifecycle = 'active' AND retired.revision_id IS NULL FROM vf_offers o
		JOIN provisioning_profile_revisions p ON p.id = o.profile_revision_id
		JOIN provisioning_profiles profile ON profile.id = p.profile_id
		LEFT JOIN provisioning_profile_revision_retirements retired ON retired.revision_id = p.id
		JOIN plan_revisions revision ON revision.id=o.plan_revision_id
		WHERE o.package_id = ? AND o.hypervisor_group_id = ? AND (o.options = ?::jsonb OR
		(o.options = '{}'::jsonb AND NOT jsonb_exists_any(?::jsonb, ARRAY['storageProfile','networkProfile'])))
		ORDER BY (o.options = ?::jsonb) DESC LIMIT 1`, pkg, group, string(raw), string(raw), string(raw)).
		Scan(&input.HostID, &input.PlanRevisionID, &specJSON, &planJSON, &available)
	if errorsIsNoRows(err) {
		return input, fmt.Errorf("%w: no matching WHMCS offer", ErrInvalid)
	}
	if err != nil {
		return input, err
	}
	// A retired exact match must never fall back to a different placement.
	if !available {
		return input, fmt.Errorf("%w: provisioning profile retired", ErrConflict)
	}
	var spec domain.ProvisioningProfileSpec
	if err := json.Unmarshal([]byte(specJSON), &spec); err != nil {
		return input, err
	}
	var plan domain.PlanSpec
	if err := json.Unmarshal([]byte(planJSON), &plan); err != nil {
		return input, err
	}
	if len(plan.Networks) == 0 {
		return input, fmt.Errorf("%w: package has no primary network", ErrConflict)
	}
	if allowance := plan.Traffic.IncludedBytes; allowance > 0 && allowance < domain.BytesPerGB {
		return input, fmt.Errorf("%w: traffic allowance cannot be represented as whole GB", ErrConflict)
	}
	expected := map[string]int64{
		"cpuCores":             int64(plan.Resources.VCPUs),
		"memory":               int64(plan.Resources.MemoryBytes >> 20),
		"storage":              int64(plan.Resources.StorageBytes >> 30),
		"traffic":              int64(plan.Traffic.IncludedBytes / domain.BytesPerGB),
		"ipv4":                 int64(plan.Networks[0].IPv4Addresses),
		"networkSpeedInbound":  int64(plan.QoS.NIC.Ingress.AverageBPS / 8_000),
		"networkSpeedOutbound": int64(plan.QoS.NIC.Egress.AverageBPS / 8_000),
	}
	for name, configured := range expected {
		if requested, ok := options[name]; ok && requested != configured {
			return input, fmt.Errorf("%w: %s differs from the mapped package", ErrConflict, name)
		}
	}
	input.ServerKind, input.StoragePool, input.StorageLocation, input.Networks = spec.Server.Kind, spec.StoragePool, spec.StorageLocation, spec.Networks
	return input, nil
}

// VFUserID reads the numeric Panel user returned to the WHMCS module.
func (s *Platform) VFUserID(ctx context.Context, number int64) (domain.UserID, error) {
	return vfUserID(ctx, s.db, number)
}

func vfUserID(ctx context.Context, q sqlQueryer, number int64) (domain.UserID, error) {
	var id domain.UserID
	err := q.QueryRowContext(ctx, `SELECT u.id FROM users u JOIN vf_user_relations r ON r.user_id = u.id
		WHERE u.number = ? AND u.role = 'user' AND u.lifecycle = 'active'`, number).Scan(&id)
	if errorsIsNoRows(err) {
		return "", ErrNotFound
	}
	return id, err
}

// IssueVFLogin verifies current ownership before recording a one-minute WHMCS login.
func (tx *PlatformTx) IssueVFLogin(ctx context.Context, digest []byte, userID domain.UserID, serverID domain.ServerID, expires time.Time) error {
	if _, err := tx.rw.ExecContext(ctx, `DELETE FROM vf_login_tickets WHERE expires_at <= ?`, tx.now); err != nil {
		return err
	}
	res, err := tx.rw.ExecContext(ctx, `INSERT INTO vf_login_tickets(digest,user_id,server_id,expires_at)
		SELECT ?, u.id, a.server_id, ? FROM users u JOIN server_assignments a ON a.owner_id = u.id
		JOIN servers s ON s.id = a.server_id WHERE u.id = ? AND a.server_id = ?
		AND u.role = 'user' AND u.lifecycle = 'active' AND s.lifecycle <> 'deleted'
		AND s.id NOT IN (`+terminatingServersSQL+`)
		AND a.effective_until IS NULL AND a.cancelled_at IS NULL AND a.effective_from <= ?`,
		digest, expires, userID, serverID, tx.now)
	if err != nil {
		return dbError(err)
	}
	return requireChanged(res)
}

// ConsumeVFLogin redeems the ticket once and rechecks the user's role and current assignment.
func (tx *PlatformTx) ConsumeVFLogin(ctx context.Context, digest []byte) (domain.UserID, domain.ServerID, error) {
	var user domain.UserID
	var server domain.ServerID
	err := tx.rw.QueryRowContext(ctx, `DELETE FROM vf_login_tickets t USING users u, servers s, server_assignments a
		WHERE t.digest = ? AND t.expires_at > ? AND u.id = t.user_id AND u.role = 'user' AND u.lifecycle = 'active'
		AND s.id = t.server_id AND s.lifecycle <> 'deleted' AND a.server_id = s.id AND a.owner_id = u.id
		AND s.id NOT IN (`+terminatingServersSQL+`)
		AND a.effective_until IS NULL AND a.cancelled_at IS NULL AND a.effective_from <= ?
		RETURNING t.user_id,t.server_id`, digest, tx.now, tx.now).Scan(&user, &server)
	if errorsIsNoRows(err) {
		return "", "", ErrNotFound
	}
	return user, server, err
}

// LinkVFUser is called in the same transaction that creates the account.
func (tx *PlatformTx) LinkVFUser(ctx context.Context, id domain.UserID, relation VFUserRelation) error {
	_, err := tx.rw.ExecContext(ctx, `INSERT INTO vf_user_relations(user_id, external_id, relation_string)
		VALUES (?, NULLIF(?, 0), NULLIF(?, ''))`, id, relation.ExternalID, relation.String)
	return dbError(err)
}

// VFUser resolves either form of the external reference. A Panel user number is never an external reference.
func (s *Platform) VFUser(ctx context.Context, relation VFUserRelation) (domain.User, error) {
	user, err := scanPlatformUser(s.db.QueryRowContext(ctx, userSelect+` WHERE role = 'user' AND id = (
		SELECT user_id FROM vf_user_relations WHERE external_id = ? OR relation_string = ?
	)`, relation.ExternalID, relation.String))
	if errorsIsNoRows(err) {
		return domain.User{}, ErrNotFound
	}
	return user, err
}

// VFServerID resolves the numeric identifier used by the billing module.
func (s *Platform) VFServerID(ctx context.Context, number int64) (domain.ServerID, error) {
	var id domain.ServerID
	err := s.db.QueryRowContext(ctx, `SELECT id FROM servers WHERE number = ? AND lifecycle <> 'deleted'`, number).Scan(&id)
	if errorsIsNoRows(err) {
		return "", ErrNotFound
	}
	return id, err
}

// VFServerInterfaces returns addresses and delegated prefixes in NIC order.
// WHMCS reads one flat list per interface, including individual leases from
// routed /24 blocks. A released lease leaves a hole in that block.
func (s *Platform) VFServerInterfaces(ctx context.Context, id domain.ServerID) ([][]netip.Prefix, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT ARRAY(
		SELECT ip::text FROM (
			SELECT address AS ip, false AS delegated FROM ip_assignments
			WHERE nic_id = nic.id AND lifecycle <> 'released'
			UNION ALL
			SELECT prefix::inet, true FROM prefix_delegations
			WHERE nic_id = nic.id AND lifecycle <> 'released'
		) assigned ORDER BY delegated, assigned.ip
	) FROM server_nics nic
	WHERE nic.server_id = ? AND nic.lifecycle <> 'released' ORDER BY nic.device_index`, id)
	if err != nil {
		return nil, err
	}
	return collectRows(rows, 0, func(row scanner) ([]netip.Prefix, error) {
		var raw []string
		if err := row.Scan(scanTextArray(&raw)); err != nil {
			return nil, err
		}
		addresses := make([]netip.Prefix, len(raw))
		for i, value := range raw {
			prefix, err := netip.ParsePrefix(value)
			if err != nil {
				return nil, fmt.Errorf("read VF interface address: %w", err)
			}
			addresses[i] = prefix
		}
		return addresses, nil
	})
}

// VFPackageRevision selects the base package for a WHMCS change, which has no option overrides.
func (s *Platform) VFPackageRevision(ctx context.Context, pkg int64) (domain.PlanRevisionID, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT plan_revision_id FROM vf_offers WHERE package_id = ?
		AND options = '{}'::jsonb LIMIT 2`, pkg)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var revision domain.PlanRevisionID
	for rows.Next() {
		if revision != "" {
			return "", ErrConflict
		}
		if err := rows.Scan(&revision); err != nil {
			return "", err
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if revision == "" {
		return "", ErrNotFound
	}
	return revision, nil
}
