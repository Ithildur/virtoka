package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const rescueLifetime = 4 * time.Hour

const rescueExpiryActorID = "rescue-expiry"

// ListRescueImageOptions returns a stable page of image revisions that are
// usable by the current Native Host and exactly preserve the Guest firmware boundary.
func (s *Platform) ListRescueImageOptions(ctx context.Context,
	serverID domain.ServerID, after domain.ImageRevisionID,
	limit int) ([]domain.RescueImageOption, error) {
	if serverID == "" || limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: rescue Image option page is invalid", ErrInvalid)
	}
	binding, err := s.CurrentBinding(ctx, serverID)
	if err != nil {
		return nil, err
	}
	if binding.Native == nil {
		return nil, fmt.Errorf("%w: Native Server Binding is required", ErrConflict)
	}
	state, err := s.NativeConfigState(ctx, serverID)
	if err != nil {
		return nil, err
	}
	if state.Committed.BindingGeneration != binding.Generation {
		return nil, fmt.Errorf("%w: committed Native configuration is unavailable", ErrConflict)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT revision.id, image.id, image.name,
		revision.revision_number, revision.format, revision.contract_json
		FROM image_revisions revision
		JOIN catalog_images image ON image.id = revision.image_id
		  AND image.lifecycle = 'active' AND image.enabled = TRUE
		WHERE revision.retired_at IS NULL AND (image.subscription_id IS NULL OR image.current_revision_id = revision.id)
		  AND revision.id > ?
		  AND revision.contract_json ->> 'purpose' = 'rescue'
		  AND (EXISTS (SELECT 1 FROM image_revision_sources source
			WHERE source.revision_id = revision.id)
		  OR EXISTS (
			SELECT 1 FROM image_copies copy
			JOIN storage_locations location ON location.id = copy.storage_location_id
			WHERE copy.revision_id = revision.id AND copy.backend_kind = 'native_base'
			  AND copy.state = 'ready' AND location.host_id = ? AND location.provider_id = ?
			  AND location.lifecycle = 'active'
		  ))
		ORDER BY revision.id`, after, binding.HostID, binding.ProviderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	options := make([]domain.RescueImageOption, 0, limit)
	availableAfter := time.Now().UTC().Add(5 * time.Minute)
	for rows.Next() {
		var option domain.RescueImageOption
		var format, rawContract string
		if err := rows.Scan(&option.RevisionID, &option.ImageID, &option.ImageName,
			&option.Revision, &format, &rawContract); err != nil {
			return nil, err
		}
		var contract domain.ImageContract
		if json.Unmarshal([]byte(rawContract), &contract) != nil || contract.Validate(format) != nil ||
			contract.Purpose != domain.ImagePurposeRescue || contract.Guest == nil ||
			contract.ExpiresAt == nil {
			return nil, fmt.Errorf("stored rescue Image contract is invalid")
		}
		guest, current := contract.Guest, state.Committed.Config
		if !contract.ExpiresAt.After(availableAfter) || !guest.GuestAgent ||
			guest.Architecture != current.Machine.Architecture ||
			guest.Firmware.Type != current.Firmware.Type ||
			guest.Firmware.SecureBoot != current.Firmware.SecureBoot ||
			guest.Firmware.TPMModel != current.Firmware.TPMModel ||
			guest.Firmware.TPMVersion != current.Firmware.TPMVersion {
			continue
		}
		option.Family, option.ExpiresAt = guest.Family, contract.ExpiresAt.UTC()
		options = append(options, option)
		if len(options) == limit {
			break
		}
	}
	return options, rows.Err()
}

// CreateRescueEnterIntent fixes the image, current Native revision, temporary
// objects, expiry, and one-time credential before Node-side work starts.
func (s *Platform) CreateRescueEnterIntent(ctx context.Context, create domain.OperationCreate,
	at time.Time) (domain.Operation, bool, error) {
	var operation domain.Operation
	var reused bool
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		operation, reused, err = tx.createRescueEnterIntent(ctx, create, at.UTC())
		return err
	})
	return operation, reused, err
}

func (tx *PlatformTx) createRescueEnterIntent(ctx context.Context, create domain.OperationCreate,
	at time.Time) (domain.Operation, bool, error) {
	if create.Type != domain.OperationTypeServerRescueEnter || at.IsZero() {
		return domain.Operation{}, false, fmt.Errorf("%w: rescue enter intent is invalid", ErrInvalid)
	}
	serverID, err := singleServerResource(create.Resources)
	if err != nil {
		return domain.Operation{}, false, err
	}
	var selected domain.EnterRescueIntent
	if json.Unmarshal(create.Input, &selected) != nil || selected.ImageRevisionID == "" {
		return domain.Operation{}, false, fmt.Errorf("%w: rescue Image revision is required", ErrInvalid)
	}
	_, requestDigest, err := canonicalOperationInput(create.Input)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if existingID, existingDigest, found, err := tx.idempotentOperation(ctx, create.Actor.ID,
		create.Idempotency); err != nil {
		return domain.Operation{}, false, err
	} else if found {
		if existingDigest != requestDigest {
			return domain.Operation{}, false, fmt.Errorf("%w: idempotency key was already used with different input", ErrConflict)
		}
		existing, err := tx.GetOperation(ctx, existingID)
		if err != nil {
			return domain.Operation{}, false, err
		}
		if existing.Type != domain.OperationTypeServerRescueEnter {
			return domain.Operation{}, false, fmt.Errorf("stored rescue idempotency record is invalid")
		}
		return existing, true, nil
	}
	server, err := tx.GetServer(ctx, serverID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if server.Lifecycle != domain.ServerLifecycleActive ||
		server.AdministrativeState != domain.AdministrativeStateEnabled || server.Suspended {
		return domain.Operation{}, false, fmt.Errorf("%w: Server cannot accept rescue entry", ErrConflict)
	}
	binding, err := tx.CurrentBinding(ctx, serverID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if binding.Native == nil || binding.Generation != create.BindingGeneration {
		return domain.Operation{}, false, fmt.Errorf("%w: rescue requires the current Native Binding", ErrConflict)
	}
	if _, err := currentRescueSession(ctx, tx.rw, serverID); err == nil {
		return domain.Operation{}, false, fmt.Errorf("%w: Server already has a RescueSession", ErrConflict)
	} else if !errors.Is(err, ErrNotFound) {
		return domain.Operation{}, false, err
	}
	state, err := tx.NativeConfigState(ctx, serverID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if state.Committed.BindingGeneration != binding.Generation ||
		state.Committed.Config.Validate() != nil || !state.Committed.Config.CanReplaceDefinition() ||
		!state.Committed.Config.GuestAgent.Enabled {
		return domain.Operation{}, false, fmt.Errorf("%w: current Native configuration cannot enter rescue", ErrConflict)
	}
	var observedPower domain.PowerState
	var observedGeneration uint64
	var observedStale bool
	if err := tx.rw.QueryRowContext(ctx, `SELECT power_state, binding_generation, stale
		FROM observed_servers WHERE server_id = ?`, serverID).Scan(
		&observedPower, &observedGeneration, &observedStale); err != nil {
		return domain.Operation{}, false, err
	}
	if observedPower != domain.PowerStateStopped || observedStale || observedGeneration != binding.Generation {
		return domain.Operation{}, false, fmt.Errorf("%w: Server must be freshly observed as stopped", ErrConflict)
	}

	var contractRaw, sourceFormat string
	var copyID, sourceObject, sourceLocation sql.NullString
	var hasSource bool
	var retired sql.NullTime
	if err := tx.rw.QueryRowContext(ctx, `SELECT revision.contract_json, revision.format,
		revision.retired_at, copy.id, copy.native_object_path, copy.storage_location_id,
		source.revision_id IS NOT NULL
		FROM image_revisions revision
		JOIN catalog_images image ON image.id = revision.image_id
		  AND image.lifecycle = 'active' AND image.enabled = TRUE
		LEFT JOIN image_revision_sources source ON source.revision_id = revision.id
		LEFT JOIN image_copies copy ON copy.revision_id = revision.id
		  AND copy.backend_kind = 'native_base' AND copy.state = 'ready'
		  AND EXISTS (SELECT 1 FROM storage_locations copy_location
		    WHERE copy_location.id = copy.storage_location_id AND copy_location.host_id = ?
		      AND copy_location.provider_id = ? AND copy_location.lifecycle = 'active')
		LEFT JOIN storage_locations location ON location.id = copy.storage_location_id
		WHERE revision.id = ? AND (image.subscription_id IS NULL OR image.current_revision_id = revision.id)
		  AND (source.revision_id IS NOT NULL OR location.id IS NOT NULL)
		ORDER BY copy.id LIMIT 1 FOR SHARE OF image`, binding.HostID, binding.ProviderID, selected.ImageRevisionID).Scan(
		&contractRaw, &sourceFormat, &retired, &copyID, &sourceObject, &sourceLocation,
		&hasSource); err != nil {
		if errorsIsNoRows(err) {
			return domain.Operation{}, false, fmt.Errorf("%w: rescue image source is unavailable", ErrConflict)
		}
		return domain.Operation{}, false, err
	}
	if !copyID.Valid && !hasSource {
		return domain.Operation{}, false, fmt.Errorf("%w: rescue image source is unavailable", ErrConflict)
	}
	var contract domain.ImageContract
	if json.Unmarshal([]byte(contractRaw), &contract) != nil || contract.Validate(sourceFormat) != nil ||
		contract.Purpose != domain.ImagePurposeRescue || contract.Guest == nil || contract.ExpiresAt == nil || retired.Valid ||
		!contract.ExpiresAt.After(at) || contract.Guest.Architecture != state.Committed.Config.Machine.Architecture ||
		contract.Guest.Firmware.Type != state.Committed.Config.Firmware.Type ||
		contract.Guest.Firmware.SecureBoot != state.Committed.Config.Firmware.SecureBoot ||
		contract.Guest.Firmware.TPMModel != state.Committed.Config.Firmware.TPMModel ||
		contract.Guest.Firmware.TPMVersion != state.Committed.Config.Firmware.TPMVersion {
		return domain.Operation{}, false, fmt.Errorf("%w: rescue image does not match the current Guest ABI", ErrConflict)
	}
	expiresAt := at.Add(rescueLifetime)
	if contract.ExpiresAt.Before(expiresAt) {
		expiresAt = contract.ExpiresAt.UTC()
	}
	if !expiresAt.After(at.Add(5 * time.Minute)) {
		return domain.Operation{}, false, fmt.Errorf("%w: rescue image expires too soon", ErrConflict)
	}

	var targetLocation domain.StorageLocationID
	if err := tx.rw.QueryRowContext(ctx, `SELECT volume.storage_location_id FROM volumes volume
		JOIN storage_locations location ON location.id = volume.storage_location_id
		WHERE volume.server_id = ? AND volume.binding_generation = ? AND volume.role = 'system'
		  AND volume.lifecycle = 'active' AND location.host_id = ? AND location.provider_id = ?
		  AND location.lifecycle = 'active'`, serverID, binding.Generation, binding.HostID,
		binding.ProviderID).Scan(&targetLocation); err != nil {
		if errorsIsNoRows(err) {
			return domain.Operation{}, false, fmt.Errorf("%w: current system Volume location is unavailable", ErrConflict)
		}
		return domain.Operation{}, false, err
	}
	sessionID, err := newID("rescue")
	if err != nil {
		return domain.Operation{}, false, err
	}
	rescueVolumeID, err := newID("volume")
	if err != nil {
		return domain.Operation{}, false, err
	}
	rescueMarker, err := newID("volume-marker")
	if err != nil {
		return domain.Operation{}, false, err
	}
	seedVolumeID, err := newID("volume")
	if err != nil {
		return domain.Operation{}, false, err
	}
	seedMarker, err := newID("volume-marker")
	if err != nil {
		return domain.Operation{}, false, err
	}
	rescueObject := rescueVolumeID + "." + rescueMarker + ".qcow2"
	seedObject := seedVolumeID + "." + seedMarker + ".iso"
	create.Resources = append(create.Resources,
		domain.ResourceRef{Kind: domain.ResourceKindImageRevision, ID: string(selected.ImageRevisionID)},
		domain.ResourceRef{Kind: domain.ResourceKindRescueSession, ID: sessionID})
	create.Locks = append(create.Locks, domain.OperationLock{Resource: domain.ResourceRef{
		Kind: domain.ResourceKindRescueSession, ID: sessionID}})
	operation, reused, err := tx.CreateOperation(ctx, create)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if reused {
		return operation, true, nil
	}
	if !copyID.Valid {
		copy, err := tx.ensureImageCopy(ctx, operation, selected.ImageRevisionID,
			domain.StorageRef{LocationID: targetLocation}, binding.ProviderID, binding.HostID)
		if err != nil {
			return domain.Operation{}, false, err
		}
		copyID = sql.NullString{String: copy.ID, Valid: true}
		sourceObject = sql.NullString{String: copy.NativeObjectPath, Valid: true}
		sourceLocation = sql.NullString{String: string(targetLocation), Valid: true}
	}
	username := contract.Guest.CredentialUser
	if err := tx.createGuestCredential(ctx, operation.ID, serverID, binding.Generation,
		domain.OperationSecretRescueCredential, username, at, expiresAt, nil); err != nil {
		return domain.Operation{}, false, err
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO rescue_sessions (
		id, server_id, binding_generation, image_revision_id, image_copy_id, enter_operation_id,
		state, original_config_revision_id, original_provider_digest,
		source_location_id, source_object_path, source_format, target_location_id,
		rescue_volume_id, rescue_volume_marker, rescue_object_path,
		seed_volume_id, seed_volume_marker, seed_object_path, created_at, expires_at
	) VALUES (?, ?, ?, ?, ?, ?, 'entering', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sessionID, serverID, binding.Generation, selected.ImageRevisionID, copyID.String, operation.ID,
		state.Committed.ID, state.CommittedProviderRev, sourceLocation.String, sourceObject.String, sourceFormat,
		targetLocation, rescueVolumeID, rescueMarker, rescueObject, seedVolumeID, seedMarker,
		seedObject, databaseTime(at), databaseTime(expiresAt)); err != nil {
		return domain.Operation{}, false, dbError(err)
	}
	return operation, false, nil
}

// CreateRescueExitIntent locks the current session and prevents another
// mutation from racing the restoration of the original persistent boot.
func (s *Platform) CreateRescueExitIntent(ctx context.Context,
	create domain.OperationCreate) (domain.Operation, bool, error) {
	var operation domain.Operation
	var reused bool
	err := s.Write(ctx, func(tx *PlatformTx) error {
		serverID, err := singleServerResource(create.Resources)
		if err != nil {
			return err
		}
		_, requestDigest, err := canonicalOperationInput(create.Input)
		if err != nil {
			return err
		}
		if existingID, existingDigest, found, lookupErr := tx.idempotentOperation(ctx,
			create.Actor.ID, create.Idempotency); lookupErr != nil {
			return lookupErr
		} else if found {
			if existingDigest != requestDigest {
				return fmt.Errorf("%w: idempotency key was already used with different input", ErrConflict)
			}
			operation, err = tx.GetOperation(ctx, existingID)
			if err != nil {
				return err
			}
			if operation.Type != domain.OperationTypeServerRescueExit {
				return fmt.Errorf("stored rescue idempotency record is invalid")
			}
			reused = true
			return nil
		}
		server, err := tx.GetServer(ctx, serverID)
		if err != nil {
			return err
		}
		if server.Lifecycle != domain.ServerLifecycleActive ||
			server.AdministrativeState != domain.AdministrativeStateEnabled || server.Suspended {
			return fmt.Errorf("%w: Server cannot accept rescue exit", ErrConflict)
		}
		session, err := currentRescueSession(ctx, tx.rw, serverID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return fmt.Errorf("%w: active RescueSession is required", ErrConflict)
			}
			return err
		}
		if session.State != domain.RescueStateActive ||
			session.BindingGeneration != create.BindingGeneration {
			return fmt.Errorf("%w: active RescueSession is required", ErrConflict)
		}
		create.Resources = append(create.Resources, domain.ResourceRef{
			Kind: domain.ResourceKindRescueSession, ID: session.ID})
		create.Locks = append(create.Locks, domain.OperationLock{Resource: domain.ResourceRef{
			Kind: domain.ResourceKindRescueSession, ID: session.ID}})
		operation, reused, err = tx.CreateOperation(ctx, create)
		if err != nil || reused {
			return err
		}
		updated, err := tx.rw.ExecContext(ctx, `UPDATE rescue_sessions SET state = 'exiting',
			exit_operation_id = ? WHERE id = ? AND state = 'active' AND exit_operation_id IS NULL`,
			operation.ID, session.ID)
		if err != nil {
			return dbError(err)
		}
		return requireChanged(updated)
	})
	return operation, reused, err
}

func currentRescueSession(ctx context.Context, queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, serverID domain.ServerID) (domain.RescueSession, error) {
	var session domain.RescueSession
	var exitID sql.NullString
	var created, expires time.Time
	var activated, closed sql.NullTime
	err := queryer.QueryRowContext(ctx, `SELECT id, server_id, binding_generation, image_revision_id,
		enter_operation_id, exit_operation_id, state, created_at, expires_at, activated_at, closed_at
		FROM rescue_sessions WHERE server_id = ?
		  AND state IN ('entering', 'active', 'exiting', 'uncertain')`, serverID).Scan(
		&session.ID, &session.ServerID, &session.BindingGeneration, &session.ImageRevisionID,
		&session.EnterOperationID, &exitID, &session.State, &created, &expires, &activated, &closed)
	if err != nil {
		if errorsIsNoRows(err) {
			return domain.RescueSession{}, ErrNotFound
		}
		return domain.RescueSession{}, err
	}
	session.ExitOperationID = domain.OperationID(exitID.String)
	session.CreatedAt, err = readTime(created)
	if err == nil {
		session.ExpiresAt, err = readTime(expires)
	}
	if err == nil {
		session.ActivatedAt, err = timePtr(activated)
	}
	if err == nil {
		session.ClosedAt, err = timePtr(closed)
	}
	if err != nil {
		return domain.RescueSession{}, fmt.Errorf("decode stored RescueSession: %w", err)
	}
	if session.ID == "" || session.BindingGeneration == 0 {
		return domain.RescueSession{}, fmt.Errorf("stored RescueSession is invalid")
	}
	return session, nil
}

// releaseFailedRescue closes a confirmed-not-started entry or restores an
// exit intent to the still-active session. The caller must already have a
// Node fact proving that the Provider transition was not applied.
func (tx *PlatformTx) releaseFailedRescue(ctx context.Context, operation domain.Operation) error {
	switch operation.Type {
	case domain.OperationTypeServerRescueEnter:
		result, err := tx.rw.ExecContext(ctx, `UPDATE rescue_sessions SET
			state = 'failed', closed_at = ?
			WHERE enter_operation_id = ? AND state = 'entering'`, databaseTime(tx.now), operation.ID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return err
		}
		return tx.expirePendingGuestCredential(ctx, operation.ID)
	case domain.OperationTypeServerRescueExit:
		result, err := tx.rw.ExecContext(ctx, `UPDATE rescue_sessions SET
			state = 'active', exit_operation_id = NULL
			WHERE exit_operation_id = ? AND state = 'exiting'`, operation.ID)
		if err != nil {
			return dbError(err)
		}
		return requireChanged(result)
	default:
		return fmt.Errorf("%w: rescue Operation is required", ErrInvalid)
	}
}

// AdvanceExpiredRescues turns each due active session into the same typed exit
// Operation used by the public API. Node-local expiry remains authoritative
// while Panel is offline; this scheduler only converges Manager facts later.
// The limit counts scheduled exits; blocked sessions do not consume the batch.
func (s *Platform) AdvanceExpiredRescues(ctx context.Context, limit int) error {
	if limit < 1 || limit > 100 {
		return fmt.Errorf("%w: rescue expiry batch must be between 1 and 100", ErrInvalid)
	}
	advanced := 0
	at := time.Now().UTC()
	var after expiredRescue
	for {
		sessions, err := s.expiredRescues(ctx, at, after, limit)
		if err != nil {
			return err
		}
		for _, session := range sessions {
			after = session
			changed := false
			err := s.Write(ctx, func(tx *PlatformTx) error {
				var err error
				changed, err = tx.advanceExpiredRescue(ctx, session.id)
				return err
			})
			if errors.Is(err, ErrConflict) || errors.Is(err, ErrNotFound) {
				continue
			}
			if errors.Is(err, ErrMaintenance) {
				return nil
			}
			if err != nil {
				return err
			}
			if changed {
				advanced++
				if advanced == limit {
					return nil
				}
			}
		}
		if len(sessions) < limit {
			return nil
		}
	}
}

type expiredRescue struct {
	id        string
	expiresAt time.Time
}

func (s *Platform) expiredRescues(ctx context.Context, at time.Time, after expiredRescue, limit int) ([]expiredRescue, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, expires_at FROM rescue_sessions
		WHERE state = 'active' AND expires_at <= ? AND (expires_at, id) > (?, ?)
		ORDER BY expires_at, id LIMIT ?`, databaseTime(at), databaseTime(after.expiresAt), after.id, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var sessions []expiredRescue
	for rows.Next() {
		var session expiredRescue
		if err := rows.Scan(&session.id, &session.expiresAt); err != nil {
			return nil, err
		}
		sessions = append(sessions, session)
	}
	return sessions, rows.Err()
}

func (tx *PlatformTx) advanceExpiredRescue(ctx context.Context, sessionID string) (bool, error) {
	var serverID domain.ServerID
	var generation uint64
	var expiresText time.Time
	if err := tx.rw.QueryRowContext(ctx, `SELECT server_id, binding_generation, expires_at
		FROM rescue_sessions WHERE id = ? AND state = 'active'`, sessionID).Scan(
		&serverID, &generation, &expiresText); err != nil {
		if errorsIsNoRows(err) {
			return false, nil
		}
		return false, err
	}
	expiresAt, err := readTime(expiresText)
	if err != nil {
		return false, err
	}
	if tx.now.Before(expiresAt) {
		return false, nil
	}
	binding, err := tx.CurrentBinding(ctx, serverID)
	if err != nil {
		return false, err
	}
	if binding.Generation != generation || binding.Native == nil {
		return false, fmt.Errorf("%w: expired rescue Binding changed", ErrConflict)
	}
	requestID, err := newID("rescue-expiry")
	if err != nil {
		return false, err
	}
	keyHash := sha256.Sum256([]byte("virtoka:rescue-expiry:v1\x00" + sessionID + "\x00" + requestID))
	serverResource := domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(serverID)}
	operation, reused, err := tx.CreateOperation(ctx, domain.OperationCreate{
		Type:  domain.OperationTypeServerRescueExit,
		Actor: domain.PrincipalRef{Kind: domain.PrincipalKindSystem, ID: rescueExpiryActorID},
		Input: json.RawMessage(`{}`), BindingGeneration: generation,
		Resources: []domain.ResourceRef{serverResource,
			{Kind: domain.ResourceKindProvider, ID: string(binding.ProviderID)},
			{Kind: domain.ResourceKindHost, ID: fmt.Sprint(binding.HostID)},
			{Kind: domain.ResourceKindRescueSession, ID: sessionID}},
		Locks: []domain.OperationLock{
			{Resource: serverResource, Generation: generation},
			{Resource: domain.ResourceRef{Kind: domain.ResourceKindRescueSession, ID: sessionID}},
		},
		Idempotency: domain.OperationIdempotency{Method: "POST",
			ResourceScope: "/internal/rescue-sessions/" + sessionID + "/expire",
			KeyHash:       keyHash, ExpiresAt: tx.now.Add(7 * 24 * time.Hour)},
		RequestID: requestID,
	})
	if err != nil || reused {
		return false, err
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE rescue_sessions SET
		state = 'exiting', exit_operation_id = ? WHERE id = ? AND state = 'active'`,
		operation.ID, sessionID)
	if err != nil {
		return false, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return false, err
	}
	return true, nil
}

func loadCurrentNativeNICs(ctx context.Context, queryer sqlReadWriter, serverID domain.ServerID,
	generation uint64, config domain.NativeConfig) ([]nodeproto.NativeProvisionNIC, error) {
	result := make([]nodeproto.NativeProvisionNIC, 0, len(config.NICs))
	for _, attached := range config.NICs {
		var networkID domain.NetworkID
		var rawMAC databaseMAC
		var rawRate string
		var firewall bool
		if err := queryer.QueryRowContext(ctx, `SELECT network_id, mac, firewall_enabled, rate_policy_json
			FROM server_nics WHERE id = ? AND server_id = ? AND device_index = ? AND lifecycle = 'active'`,
			attached.NICID, serverID, attached.DeviceIndex).Scan(&networkID, &rawMAC, &firewall, &rawRate); err != nil {
			return nil, err
		}
		if rawMAC.String() != attached.MAC {
			return nil, fmt.Errorf("%w: current Native NIC identity changed", ErrConflict)
		}
		rate, err := decodeNICRatePolicy(rawRate)
		if err != nil {
			return nil, err
		}
		if rate != attached.Rate {
			return nil, fmt.Errorf("%w: current Native NIC policy changed", ErrConflict)
		}
		nic := nodeproto.NativeProvisionNIC{NICID: attached.NICID,
			DeviceIndex: attached.DeviceIndex, MAC: attached.MAC, Bridge: attached.Bridge,
			VLANID: attached.VLANID, Firewall: firewall, Rate: rate}
		addresses, err := readNICIPConfigs(ctx, queryer, attached.NICID, networkID, "active", "")
		if err != nil {
			return nil, err
		}
		addresses.apply((*nodeproto.PVEProvisionNIC)(&nic))
		result = append(result, nic)
	}
	if len(result) == 0 || generation == 0 {
		return nil, fmt.Errorf("%w: current Native NIC set is unavailable", ErrConflict)
	}
	return result, nil
}

// PrepareRescueDispatch derives one exact reversible Node request from the
// current session and immutable Native configuration.
func (s *Platform) PrepareRescueDispatch(ctx context.Context,
	operationID domain.OperationID) (OperationDispatch, error) {
	var dispatch OperationDispatch
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		dispatch, err = tx.prepareRescueDispatch(ctx, operationID)
		return err
	})
	return dispatch, err
}

// FailRescueBeforeDispatch closes an intent whose immutable Provider facts no
// longer match. It is valid only before a Node dispatch exists, so no Provider
// reconciliation is necessary.
func (s *Platform) FailRescueBeforeDispatch(ctx context.Context,
	operationID domain.OperationID, code string) (domain.Operation, error) {
	if code == "" || len(code) > 128 {
		return domain.Operation{}, fmt.Errorf("%w: bounded rescue failure code is required", ErrInvalid)
	}
	var failed domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		operation, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		if operation.State.Terminal() {
			failed = operation
			return nil
		}
		if operation.State != domain.OperationStateQueued ||
			(operation.Type != domain.OperationTypeServerRescueEnter &&
				operation.Type != domain.OperationTypeServerRescueExit) {
			return fmt.Errorf("%w: queued rescue Operation is required", ErrConflict)
		}
		if _, err := getOperationDispatch(ctx, tx.rw, operationID); !errors.Is(err, ErrNotFound) {
			if err == nil {
				return fmt.Errorf("%w: rescue dispatch already exists", ErrConflict)
			}
			return err
		}
		if err := tx.releaseFailedRescue(ctx, operation); err != nil {
			return err
		}
		if err := tx.AppendOperationStep(ctx, operationID, "dispatch_preflight", "failed",
			json.RawMessage(`{"error_code":"rescue_intent_invalidated"}`)); err != nil {
			return err
		}
		failed, err = tx.FinishOperation(ctx, operationID, domain.OperationStateQueued, OperationFinish{
			State: domain.OperationStateFailed, Phase: "configuration_rejected", ErrorCode: code,
		})
		return err
	})
	return failed, err
}

func (tx *PlatformTx) prepareRescueDispatch(ctx context.Context,
	operationID domain.OperationID) (OperationDispatch, error) {
	if dispatch, err := getOperationDispatch(ctx, tx.rw, operationID); err == nil {
		return dispatch, nil
	} else if !errors.Is(err, ErrNotFound) {
		return OperationDispatch{}, err
	}
	operation, err := tx.GetOperation(ctx, operationID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if operation.State != domain.OperationStateQueued ||
		(operation.Type != domain.OperationTypeServerRescueEnter &&
			operation.Type != domain.OperationTypeServerRescueExit) {
		return OperationDispatch{}, fmt.Errorf("%w: queued rescue Operation is required", ErrConflict)
	}
	serverID, err := singleServerResource(operation.Resources)
	if err != nil {
		return OperationDispatch{}, err
	}
	binding, err := tx.CurrentBinding(ctx, serverID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if binding.Native == nil || binding.Generation != operation.BindingGeneration {
		return OperationDispatch{}, fmt.Errorf("%w: rescue Binding changed", ErrConflict)
	}
	host, err := tx.GetHost(ctx, binding.HostID)
	if err != nil {
		return OperationDispatch{}, err
	}
	providerValue, err := tx.GetProvider(ctx, binding.ProviderID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if host.ProviderID != binding.ProviderID || host.Lifecycle != domain.HostLifecycleEnrolled ||
		host.Maintenance || host.InstallationID == "" || providerValue.State != domain.ProviderStateActive ||
		!host.Capabilities.Has(domain.CapabilityServerRescue) ||
		!providerValue.Capabilities.Has(domain.CapabilityServerRescue) {
		return OperationDispatch{}, fmt.Errorf("%w: current Native Host cannot run rescue", ErrConflict)
	}
	var sessionID, enterOperationID string
	var exitOperationID sql.NullString
	var sessionState domain.RescueState
	var imageRevision domain.ImageRevisionID
	var originalRevision domain.NativeConfigRevisionID
	var originalProviderDigest string
	var sourceLocationID, targetLocationID domain.StorageLocationID
	var sourceObject, sourceFormat string
	var rescueVolumeID, rescueMarker, rescueObject string
	var seedVolumeID, seedMarker, seedObject string
	var expiresText time.Time
	if err := tx.rw.QueryRowContext(ctx, `SELECT id, enter_operation_id, exit_operation_id,
		state, image_revision_id, original_config_revision_id, original_provider_digest,
		source_location_id, source_object_path, source_format, target_location_id,
		rescue_volume_id, rescue_volume_marker, rescue_object_path,
		seed_volume_id, seed_volume_marker, seed_object_path, expires_at
		FROM rescue_sessions WHERE server_id = ? AND binding_generation = ?
		  AND (enter_operation_id = ? OR exit_operation_id = ?)`, serverID, binding.Generation,
		operation.ID, operation.ID).Scan(&sessionID, &enterOperationID, &exitOperationID,
		&sessionState, &imageRevision, &originalRevision, &originalProviderDigest,
		&sourceLocationID, &sourceObject, &sourceFormat, &targetLocationID,
		&rescueVolumeID, &rescueMarker, &rescueObject,
		&seedVolumeID, &seedMarker, &seedObject, &expiresText); err != nil {
		return OperationDispatch{}, err
	}
	action := nodeproto.RescueEnter
	if operation.Type == domain.OperationTypeServerRescueExit {
		action = nodeproto.RescueExit
		if !exitOperationID.Valid || exitOperationID.String != string(operation.ID) ||
			sessionState != domain.RescueStateExiting {
			return OperationDispatch{}, fmt.Errorf("%w: RescueSession is not exiting", ErrConflict)
		}
	} else if enterOperationID != string(operation.ID) || sessionState != domain.RescueStateEntering {
		return OperationDispatch{}, fmt.Errorf("%w: RescueSession is not entering", ErrConflict)
	}
	expiresAt, err := readTime(expiresText)
	if err != nil {
		return OperationDispatch{}, err
	}
	configState, err := tx.NativeConfigState(ctx, serverID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if configState.Committed.ID != originalRevision ||
		configState.CommittedProviderRev != originalProviderDigest ||
		configState.Committed.BindingGeneration != binding.Generation {
		return OperationDispatch{}, fmt.Errorf("%w: normal Native configuration changed during rescue", ErrConflict)
	}
	var contractRaw string
	if err := tx.rw.QueryRowContext(ctx, `SELECT contract_json FROM image_revisions
		WHERE id = ? AND retired_at IS NULL`, imageRevision).Scan(&contractRaw); err != nil {
		if errorsIsNoRows(err) {
			return OperationDispatch{}, fmt.Errorf("%w: rescue Image revision is unavailable", ErrConflict)
		}
		return OperationDispatch{}, err
	}
	var contract domain.ImageContract
	if json.Unmarshal([]byte(contractRaw), &contract) != nil || contract.Validate(sourceFormat) != nil ||
		contract.Purpose != domain.ImagePurposeRescue || contract.Guest == nil {
		return OperationDispatch{}, fmt.Errorf("stored rescue Image contract is invalid")
	}
	loadLocation := func(id domain.StorageLocationID) (nodeproto.NativeStorageTarget, error) {
		var target nodeproto.NativeStorageTarget
		err := tx.rw.QueryRowContext(ctx, `SELECT id, root_path, mount_identity
			FROM storage_locations WHERE id = ? AND provider_id = ? AND host_id = ?
			  AND lifecycle = 'active'`, id, binding.ProviderID, binding.HostID).Scan(
			&target.LocationID, &target.RootPath, &target.MountIdentity)
		if err != nil {
			if errorsIsNoRows(err) {
				return nodeproto.NativeStorageTarget{}, fmt.Errorf("%w: rescue StorageLocation is unavailable", ErrConflict)
			}
			return nodeproto.NativeStorageTarget{}, err
		}
		if target.Validate() != nil {
			return nodeproto.NativeStorageTarget{}, fmt.Errorf("%w: rescue StorageLocation is unavailable", ErrConflict)
		}
		return target, nil
	}
	sourceLocation, err := loadLocation(sourceLocationID)
	if err != nil {
		return OperationDispatch{}, err
	}
	targetLocation, err := loadLocation(targetLocationID)
	if err != nil {
		return OperationDispatch{}, err
	}
	nics, err := loadCurrentNativeNICs(ctx, tx.rw, serverID, binding.Generation,
		configState.Committed.Config)
	if err != nil {
		return OperationDispatch{}, err
	}
	var credential *nodeproto.InitialCredential
	if action == nodeproto.RescueEnter {
		var username string
		if err := tx.rw.QueryRowContext(ctx, `SELECT username FROM guest_credentials
			WHERE source_operation_id = ? AND purpose = 'rescue_credential' AND state = 'pending'`,
			operation.ID).Scan(&username); err != nil {
			if errorsIsNoRows(err) {
				return OperationDispatch{}, fmt.Errorf("%w: rescue credential is unavailable", ErrConflict)
			}
			return OperationDispatch{}, err
		}
		credential = &nodeproto.InitialCredential{Username: username}
	}
	request := nodeproto.NativeRescueRequest{
		Operation: nodeproto.OperationMeta{OperationID: operation.ID,
			BindingGeneration: binding.Generation},
		Action: action, SessionID: sessionID, ExpiresAt: expiresAt,
		Target: nodeproto.ServerTarget{ServerID: serverID, IncarnationID: binding.IncarnationID,
			Native: binding.Native},
		OriginalRevisionID: originalRevision, OriginalProviderDigest: originalProviderDigest,
		Configuration: configState.Committed.Config,
		Source: nodeproto.NativeProvisionSource{Location: sourceLocation,
			ObjectPath: sourceObject, Format: sourceFormat},
		RescueVolume: nodeproto.NativeRescueObject{VolumeID: rescueVolumeID,
			OwnershipToken: rescueMarker, ObjectPath: rescueObject, Location: targetLocation, Kind: "system"},
		SeedVolume: nodeproto.NativeRescueObject{VolumeID: seedVolumeID,
			OwnershipToken: seedMarker, ObjectPath: seedObject, Location: targetLocation, Kind: "seed"},
		Image: *contract.Guest, InitialCredential: credential, NICs: nics,
	}
	digest, err := nodeproto.NativeRescueInputDigest(request)
	if err != nil {
		return OperationDispatch{}, err
	}
	request.Operation.InputDigest = digest
	payload, err := json.Marshal(request)
	if err != nil {
		return OperationDispatch{}, fmt.Errorf("encode rescue dispatch: %w", err)
	}
	if len(payload) > 1<<20 {
		return OperationDispatch{}, fmt.Errorf("encode rescue dispatch")
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO operation_dispatches (
		operation_id, host_id, installation_id, protocol, method, payload_json,
		input_digest, state, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, 'prepared', ?)`, operation.ID, binding.HostID,
		host.InstallationID, nodeproto.ProtocolBusinessV1, nodeproto.MethodServerRescue,
		string(payload), digest, databaseTime(tx.now)); err != nil {
		return OperationDispatch{}, dbError(err)
	}
	return getOperationDispatch(ctx, tx.rw, operation.ID)
}

// ReconcileAndCompleteRescue commits a successful Node transition against
// fresh Binding inventory. Exit also requires the Guest to remain stopped.
func (s *Platform) ReconcileAndCompleteRescue(ctx context.Context,
	dispatch OperationDispatch, inventory InventorySnapshot) (domain.Operation, error) {
	var completed domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		current, err := getOperationDispatch(ctx, tx.rw, dispatch.OperationID)
		if err != nil {
			return err
		}
		if current.State != OperationDispatchAcknowledged ||
			current.NodeState != domain.OperationStateSucceeded ||
			inventory.CapturedAt.IsZero() || inventory.CapturedAt.Before(current.CreatedAt.Add(-time.Minute)) ||
			inventory.CapturedAt.After(tx.now.Add(time.Minute)) {
			return fmt.Errorf("%w: successful rescue dispatch and fresh inventory are required", ErrConflict)
		}
		request, err := nodeproto.DecodePayload[nodeproto.NativeRescueRequest](current.Payload, 1<<20)
		if err != nil || request.ValidateIntent() != nil {
			return fmt.Errorf("stored rescue dispatch is invalid")
		}
		result, err := nodeproto.DecodePayload[nodeproto.NativeRescueResult](current.NodeResult, 64<<10)
		if err != nil || !result.Matches(request) {
			return fmt.Errorf("stored rescue result is invalid")
		}
		operation, err := tx.GetOperation(ctx, dispatch.OperationID)
		if err != nil {
			return err
		}
		if operation.State != domain.OperationStateRunning &&
			operation.State != domain.OperationStateCancelRequested {
			return fmt.Errorf("%w: rescue Operation is not awaiting completion", ErrConflict)
		}
		binding, err := tx.CurrentBinding(ctx, request.Target.ServerID)
		if err != nil {
			return err
		}
		if binding.Generation != request.Operation.BindingGeneration ||
			binding.HostID != current.HostID {
			return fmt.Errorf("%w: rescue Binding changed", ErrConflict)
		}
		if err := tx.reconcileBindingInventory(ctx, binding, current, inventory); err != nil {
			return err
		}
		var power domain.PowerState
		var generation uint64
		var stale bool
		if err := tx.rw.QueryRowContext(ctx, `SELECT power_state, binding_generation, stale
			FROM observed_servers WHERE server_id = ?`, request.Target.ServerID).Scan(
			&power, &generation, &stale); err != nil {
			return err
		}
		// Enter's receipt proves it ran. The Guest may have shut down itself,
		// or Node-local expiry may have stopped it before Panel reconnects.
		if generation != binding.Generation || stale ||
			request.Action == nodeproto.RescueExit && power != domain.PowerStateStopped {
			return fmt.Errorf("%w: rescue power state is not confirmed", ErrConflict)
		}
		if request.Action == nodeproto.RescueEnter {
			updated, err := tx.rw.ExecContext(ctx, `UPDATE rescue_sessions SET
				state = 'active', activated_at = ? WHERE id = ? AND state = 'entering'
				AND enter_operation_id = ?`, databaseTime(tx.now), request.SessionID, operation.ID)
			if err != nil {
				return dbError(err)
			}
			if err := requireChanged(updated); err != nil {
				return err
			}
			if err := tx.completeGuestCredential(ctx, operation); err != nil {
				return err
			}
		} else {
			state := domain.RescueStateClosed
			if !tx.now.Before(request.ExpiresAt) {
				state = domain.RescueStateExpired
			}
			updated, err := tx.rw.ExecContext(ctx, `UPDATE rescue_sessions SET
				state = ?, closed_at = ? WHERE id = ? AND state = 'exiting'
				AND exit_operation_id = ?`, state, databaseTime(tx.now), request.SessionID, operation.ID)
			if err != nil {
				return dbError(err)
			}
			if err := requireChanged(updated); err != nil {
				return err
			}
		}
		completed, err = tx.FinishOperation(ctx, operation.ID, operation.State, OperationFinish{
			State: domain.OperationStateSucceeded, Phase: "provider_succeeded",
			ProviderTaskRef: current.ProviderTaskRef})
		return err
	})
	return completed, err
}
