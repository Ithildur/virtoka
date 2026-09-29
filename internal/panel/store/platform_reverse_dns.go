package store

import (
	"context"
	"database/sql"
	"encoding/base64"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/credential"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/miekg/dns"
)

const (
	reverseDNSCredentialDomain = "reverse-dns-rfc2136-v1"

	reverseDNSAssignmentSource = `
		FROM ip_assignments assignment
		JOIN server_nics nic ON nic.id = assignment.nic_id
		JOIN networks network ON network.id = assignment.network_id
		LEFT JOIN reverse_dns_providers provider ON provider.id = network.reverse_dns_provider_id
		  AND provider.lifecycle = 'active' AND network.lifecycle = 'active'
		  AND nic.lifecycle = 'active' AND assignment.lifecycle = 'active'`
)

type ReverseDNSProviderCreate struct {
	Name             string
	Server           string
	Zone             string
	KeyName          string
	Algorithm        string
	Secret           string
	TTL              uint32
	TimeoutSeconds   uint8
	ApprovalRequired bool
}

func (tx *PlatformTx) CreateReverseDNSProvider(ctx context.Context,
	input ReverseDNSProviderCreate) (domain.ReverseDNSProvider, error) {
	if err := validateDisplayName(input.Name, "reverse DNS provider name"); err != nil {
		return domain.ReverseDNSProvider{}, err
	}
	server, err := canonicalDNSServer(input.Server)
	if err != nil {
		return domain.ReverseDNSProvider{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	zone, err := canonicalDNSName(input.Zone)
	if err != nil {
		return domain.ReverseDNSProvider{}, fmt.Errorf("%w: reverse DNS zone is invalid", ErrInvalid)
	}
	keyName, err := canonicalDNSName(input.KeyName)
	if err != nil {
		return domain.ReverseDNSProvider{}, fmt.Errorf("%w: reverse DNS TSIG key name is invalid", ErrInvalid)
	}
	algorithm := strings.ToLower(strings.TrimSpace(input.Algorithm))
	if algorithm != "hmac-sha256." && algorithm != "hmac-sha512." {
		return domain.ReverseDNSProvider{}, fmt.Errorf("%w: reverse DNS TSIG algorithm is invalid", ErrInvalid)
	}
	decoded, err := base64.StdEncoding.DecodeString(input.Secret)
	if err != nil || len(decoded) < 16 || len(decoded) > 4096 {
		clear(decoded)
		return domain.ReverseDNSProvider{}, fmt.Errorf("%w: reverse DNS TSIG secret is invalid", ErrInvalid)
	}
	clear(decoded)
	if input.TTL < 60 || input.TTL > 86400 || input.TimeoutSeconds < 1 || input.TimeoutSeconds > 30 {
		return domain.ReverseDNSProvider{}, fmt.Errorf("%w: reverse DNS provider limits are invalid", ErrInvalid)
	}
	id, err := newID("reverse-dns-provider")
	if err != nil {
		return domain.ReverseDNSProvider{}, err
	}
	envelope, err := tx.keyring.Seal(reverseDNSCredentialDomain, []string{id, server, zone, keyName, algorithm},
		[]byte(input.Secret))
	if err != nil {
		return domain.ReverseDNSProvider{}, err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO reverse_dns_providers (
		id, name, driver, server, zone, key_name, algorithm, ttl, timeout_seconds,
		approval_required, secret_ciphertext, cipher_version, key_version,
		lifecycle, created_at, updated_at
	) VALUES (?, ?, 'rfc2136', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'active', ?, ?)`, id,
		strings.TrimSpace(input.Name), server, zone, keyName, algorithm, input.TTL,
		input.TimeoutSeconds, input.ApprovalRequired, envelope.Ciphertext,
		envelope.CipherVersion, envelope.KeyVersion, databaseTime(tx.now), databaseTime(tx.now))
	clear(envelope.Ciphertext)
	if err != nil {
		return domain.ReverseDNSProvider{}, dbError(err)
	}
	return domain.ReverseDNSProvider{ID: domain.ReverseDNSProviderID(id),
		Name: strings.TrimSpace(input.Name), Server: server, Zone: zone, KeyName: keyName,
		Algorithm: algorithm, TTL: input.TTL, TimeoutSeconds: input.TimeoutSeconds,
		ApprovalRequired: input.ApprovalRequired, CredentialPresent: true,
		Lifecycle: "active", CreatedAt: tx.now, UpdatedAt: tx.now}, nil
}

// ListReverseDNSProviders returns a name-ordered page, or all choices when limit is zero.
func (s *Platform) ListReverseDNSProviders(ctx context.Context, after string, limit int) ([]domain.ReverseDNSProvider, error) {
	if limit < 0 || limit > 200 {
		return nil, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, server, zone, key_name, algorithm,
		ttl, timeout_seconds, approval_required, octet_length(secret_ciphertext) > 0,
		lifecycle, created_at, updated_at FROM reverse_dns_providers
		WHERE ? = '' OR (name, id) > (SELECT name, id FROM reverse_dns_providers WHERE id = ?)
		ORDER BY name, id LIMIT NULLIF(?, 0)`, after, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.ReverseDNSProvider, 0, 8)
	for rows.Next() {
		item, err := scanReverseDNSProvider(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}

	return items, rows.Err()
}

func (s *Platform) GetReverseDNSRuntime(ctx context.Context,
	id domain.ReverseDNSProviderID) (domain.ReverseDNSRuntime, error) {
	var result domain.ReverseDNSRuntime
	var ciphertext []byte
	var cipherVersion, keyVersion uint32
	var createdAt, updatedAt time.Time
	err := s.db.QueryRowContext(ctx, `SELECT id, name, server, zone, key_name, algorithm,
		ttl, timeout_seconds, approval_required, lifecycle, created_at, updated_at,
		secret_ciphertext, cipher_version, key_version
		FROM reverse_dns_providers WHERE id = ? AND lifecycle = 'active'`, id).Scan(
		&result.Provider.ID, &result.Provider.Name, &result.Provider.Server, &result.Provider.Zone,
		&result.Provider.KeyName, &result.Provider.Algorithm, &result.Provider.TTL,
		&result.Provider.TimeoutSeconds, &result.Provider.ApprovalRequired,
		&result.Provider.Lifecycle, &createdAt, &updatedAt, &ciphertext, &cipherVersion, &keyVersion)
	if errorsIsNoRows(err) {
		return domain.ReverseDNSRuntime{}, ErrNotFound
	}
	if err != nil {
		return domain.ReverseDNSRuntime{}, err
	}
	result.Provider.CredentialPresent = len(ciphertext) != 0
	result.Provider.CreatedAt, err = readTime(createdAt)
	if err == nil {
		result.Provider.UpdatedAt, err = readTime(updatedAt)
	}
	if err != nil {
		return domain.ReverseDNSRuntime{}, err
	}
	result.Secret, err = s.keyring.Open(credential.Envelope{CipherVersion: cipherVersion,
		KeyVersion: keyVersion, Ciphertext: ciphertext}, reverseDNSCredentialDomain,
		[]string{string(id), result.Provider.Server, result.Provider.Zone,
			result.Provider.KeyName, result.Provider.Algorithm})
	if err != nil {
		return domain.ReverseDNSRuntime{}, err
	}
	return result, nil
}

func (tx *PlatformTx) RequestReverseDNS(ctx context.Context, serverID domain.ServerID,
	assignmentID, hostname, actorID string) (domain.ReverseDNSRecord, error) {
	hostname, err := canonicalDNSName(hostname)
	if err != nil || serverID == "" || assignmentID == "" || actorID == "" {
		return domain.ReverseDNSRecord{}, fmt.Errorf("%w: reverse DNS request is invalid", ErrInvalid)
	}
	var nicID domain.NICID
	var providerID domain.ReverseDNSProviderID
	var addressRaw []byte
	var zone string
	var approvalRequired bool
	err = tx.rw.QueryRowContext(ctx, `SELECT assignment.nic_id, assignment.address,
		provider.id, provider.zone, provider.approval_required`+reverseDNSAssignmentSource+`
		WHERE nic.server_id = ? AND assignment.id = ? AND provider.id IS NOT NULL
		FOR UPDATE OF assignment`, serverID, assignmentID).Scan(
		&nicID, &addressRaw, &providerID, &zone, &approvalRequired)
	if errorsIsNoRows(err) {
		return domain.ReverseDNSRecord{}, fmt.Errorf("%w: address has no active reverse DNS Provider", ErrConflict)
	}
	if err != nil {
		return domain.ReverseDNSRecord{}, err
	}
	address, valid := parseDBAddress(addressRaw)
	if !valid || !reverseDNSAddressInZone(address, zone) {
		return domain.ReverseDNSRecord{}, fmt.Errorf("%w: address is outside the reverse DNS Provider zone", ErrConflict)
	}
	var currentID, currentHostname string
	var currentState domain.ReverseDNSState
	err = tx.rw.QueryRowContext(ctx, `SELECT id, hostname, state FROM reverse_dns_requests
		WHERE assignment_id = ? AND state IN ('pending', 'applying', 'applied', 'failed')`, assignmentID).Scan(
		&currentID, &currentHostname, &currentState)
	if err != nil && !errorsIsNoRows(err) {
		return domain.ReverseDNSRecord{}, err
	}
	if err == nil {
		if currentState == domain.ReverseDNSApplying {
			return domain.ReverseDNSRecord{}, fmt.Errorf("%w: reverse DNS update is applying", ErrConflict)
		}
		if currentHostname == hostname && currentState == domain.ReverseDNSApplied {
			return domain.ReverseDNSRecord{}, fmt.Errorf("%w: reverse DNS hostname is already applied", ErrConflict)
		}
		if _, err := tx.rw.ExecContext(ctx, `UPDATE reverse_dns_requests SET state = 'superseded'
			WHERE id = ? AND state = ?`, currentID, currentState); err != nil {
			return domain.ReverseDNSRecord{}, dbError(err)
		}
	}
	var generation uint64
	if err := tx.rw.QueryRowContext(ctx, `SELECT COALESCE(MAX(generation), 0) + 1
		FROM reverse_dns_requests WHERE assignment_id = ?`, assignmentID).Scan(&generation); err != nil {
		return domain.ReverseDNSRecord{}, err
	}
	id, err := newID("reverse-dns")
	if err != nil {
		return domain.ReverseDNSRecord{}, err
	}
	state := domain.ReverseDNSPending
	var attempted any
	if !approvalRequired {
		state = domain.ReverseDNSApplying
		attempted = databaseTime(tx.now)
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO reverse_dns_requests (
		id, server_id, nic_id, assignment_id, provider_id, address, hostname,
		generation, state, requested_by, requested_at, attempted_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, serverID, nicID, assignmentID,
		providerID, address.String(), hostname, generation, state, actorID,
		databaseTime(tx.now), attempted)
	if err != nil {
		return domain.ReverseDNSRecord{}, dbError(err)
	}
	record := domain.ReverseDNSRecord{ID: id, ServerID: serverID, NICID: nicID,
		AssignmentID: assignmentID, ProviderID: providerID, Address: address.Unmap(),
		Hostname: hostname, Generation: generation, State: state, RequestedBy: actorID,
		RequestedAt: tx.now}
	if attempted != nil {
		attemptedAt := tx.now
		record.AttemptedAt = &attemptedAt
	}
	return record, nil
}

func reverseDNSAddressInZone(address netip.Addr, zone string) bool {
	if zone == "" {
		return false
	}
	owner, err := dns.ReverseAddr(address.Unmap().String())
	return err == nil && dns.IsSubDomain(zone, owner)
}

func (tx *PlatformTx) ReviewReverseDNS(ctx context.Context, id, actorID string,
	approve bool, reason string) (domain.ReverseDNSRecord, error) {
	reason = strings.TrimSpace(reason)
	if id == "" || actorID == "" || len(reason) > 240 || !approve && reason == "" {
		return domain.ReverseDNSRecord{}, fmt.Errorf("%w: reverse DNS review is invalid", ErrInvalid)
	}
	state := domain.ReverseDNSRejected
	var attempted any
	if approve {
		state = domain.ReverseDNSApplying
		attempted = databaseTime(tx.now)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE reverse_dns_requests SET state = ?,
		reviewed_by = ?, reviewed_at = ?, review_reason = ?, attempted_at = ?
		WHERE id = ? AND state = 'pending'`, state, actorID, databaseTime(tx.now), reason, attempted, id)
	if err != nil {
		return domain.ReverseDNSRecord{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.ReverseDNSRecord{}, fmt.Errorf("%w: reverse DNS request is no longer pending", ErrConflict)
	}
	return tx.getReverseDNSRecord(ctx, id)
}

func (tx *PlatformTx) RetryReverseDNS(ctx context.Context, id, actorID string) (domain.ReverseDNSRecord, error) {
	var state domain.ReverseDNSState
	var attemptedAt sql.NullTime
	var timeoutSeconds uint8
	if err := tx.rw.QueryRowContext(ctx, `SELECT request.state, request.attempted_at, provider.timeout_seconds
		FROM reverse_dns_requests request
		JOIN reverse_dns_providers provider ON provider.id = request.provider_id
		WHERE request.id = ?`, id).Scan(&state, &attemptedAt, &timeoutSeconds); err != nil {
		if errorsIsNoRows(err) {
			return domain.ReverseDNSRecord{}, ErrNotFound
		}
		return domain.ReverseDNSRecord{}, err
	}
	if state == domain.ReverseDNSApplying {
		attempted, err := timePtr(attemptedAt)
		if err != nil || attempted == nil || tx.now.Before(attempted.Add(time.Duration(timeoutSeconds+5)*time.Second)) {
			return domain.ReverseDNSRecord{}, fmt.Errorf("%w: reverse DNS update is still within its execution lease", ErrConflict)
		}
	} else if state != domain.ReverseDNSFailed {
		return domain.ReverseDNSRecord{}, fmt.Errorf("%w: reverse DNS request is not retryable", ErrConflict)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE reverse_dns_requests SET state = 'applying',
		reviewed_by = ?, reviewed_at = ?, review_reason = 'retry', attempted_at = ?, error_code = ''
		WHERE id = ? AND state = ?`, actorID, databaseTime(tx.now), databaseTime(tx.now), id, state)
	if err != nil {
		return domain.ReverseDNSRecord{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.ReverseDNSRecord{}, fmt.Errorf("%w: reverse DNS request is not retryable", ErrConflict)
	}
	return tx.getReverseDNSRecord(ctx, id)
}

func (tx *PlatformTx) FinishReverseDNS(ctx context.Context, id string, attemptedAt *time.Time, applied bool,
	errorCode string) (domain.ReverseDNSRecord, error) {
	state := domain.ReverseDNSFailed
	var appliedAt any
	if applied {
		state = domain.ReverseDNSApplied
		appliedAt = databaseTime(tx.now)
		errorCode = ""
	} else if errorCode == "" || len(errorCode) > 80 {
		return domain.ReverseDNSRecord{}, fmt.Errorf("%w: reverse DNS failure code is invalid", ErrInvalid)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE reverse_dns_requests
		SET state = ?, applied_at = ?, error_code = ? WHERE id = ? AND state = 'applying'
		AND attempted_at = ?`, state, appliedAt, errorCode, id, attemptedAt)
	if err != nil {
		return domain.ReverseDNSRecord{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.ReverseDNSRecord{}, fmt.Errorf("%w: reverse DNS apply state changed", ErrConflict)
	}
	return tx.getReverseDNSRecord(ctx, id)
}

func (s *Platform) GetReverseDNSRecord(ctx context.Context, id string) (domain.ReverseDNSRecord, error) {
	return getReverseDNSRecord(ctx, s.db, id)
}

func (tx *PlatformTx) GetReverseDNSRecord(ctx context.Context, id string) (domain.ReverseDNSRecord, error) {
	return getReverseDNSRecord(ctx, tx.rw, id)
}

func (tx *PlatformTx) getReverseDNSRecord(ctx context.Context, id string) (domain.ReverseDNSRecord, error) {
	return getReverseDNSRecord(ctx, tx.rw, id)
}

func getReverseDNSRecord(ctx context.Context, queryer sqlReadWriter, id string) (domain.ReverseDNSRecord, error) {
	item, err := scanReverseDNSRecord(queryer.QueryRowContext(ctx, `SELECT id, server_id, nic_id,
		assignment_id, provider_id, address, hostname, generation, state, requested_by,
		requested_at, reviewed_by, reviewed_at, review_reason, attempted_at, applied_at, error_code,
		COALESCE((SELECT name FROM servers WHERE id = reverse_dns_requests.server_id), ''),
		COALESCE((SELECT last_name FROM users WHERE id = reverse_dns_requests.requested_by), requested_by)
		FROM reverse_dns_requests WHERE id = ?`, id))
	if errorsIsNoRows(err) {
		return domain.ReverseDNSRecord{}, ErrNotFound
	}
	return item, err
}

func (s *Platform) ListServerReverseDNS(ctx context.Context,
	serverID domain.ServerID) ([]domain.ReverseDNSRecord, error) {
	if serverID == "" {
		return nil, fmt.Errorf("%w: Server ID is required", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT request.id, request.server_id, request.nic_id,
		request.assignment_id, request.provider_id, request.address, request.hostname,
		request.generation, request.state, request.requested_by, request.requested_at,
		request.reviewed_by, request.reviewed_at, request.review_reason, request.attempted_at,
		request.applied_at, request.error_code,
		COALESCE((SELECT name FROM servers WHERE id = request.server_id), ''),
		COALESCE((SELECT last_name FROM users WHERE id = request.requested_by), request.requested_by)
		FROM reverse_dns_requests request
		JOIN ip_assignments assignment ON assignment.id = request.assignment_id
		  AND assignment.lifecycle = 'active'
		WHERE request.server_id = ?
		  AND NOT EXISTS (SELECT 1 FROM reverse_dns_requests newer
			WHERE newer.assignment_id = request.assignment_id AND newer.generation > request.generation)
		ORDER BY request.requested_at DESC, request.id DESC`, serverID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.ReverseDNSRecord, 0, 8)
	for rows.Next() {
		item, err := scanReverseDNSRecord(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Platform) ListReverseDNSReview(ctx context.Context, after ListCursor,
	limit int) ([]domain.ReverseDNSRecord, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: reverse DNS review page size is invalid", ErrInvalid)
	}
	afterAt, afterID, err := listCursorValues(after)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, server_id, nic_id, assignment_id,
		provider_id, address, hostname, generation, state, requested_by, requested_at,
		reviewed_by, reviewed_at, review_reason, attempted_at, applied_at, error_code,
		COALESCE((SELECT name FROM servers WHERE id = reverse_dns_requests.server_id), ''),
		COALESCE((SELECT last_name FROM users WHERE id = reverse_dns_requests.requested_by), requested_by)
		FROM reverse_dns_requests
		WHERE state IN ('pending', 'applying', 'failed')
		  AND (?::timestamptz IS NULL OR requested_at < ? OR (requested_at = ? AND id < ?))
		ORDER BY requested_at DESC, id DESC LIMIT ?`, afterAt, afterAt, afterAt, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.ReverseDNSRecord, 0, limit)
	for rows.Next() {
		item, err := scanReverseDNSRecord(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func scanReverseDNSProvider(row scanner) (domain.ReverseDNSProvider, error) {
	var item domain.ReverseDNSProvider
	var createdAt, updatedAt time.Time
	if err := row.Scan(&item.ID, &item.Name, &item.Server, &item.Zone, &item.KeyName,
		&item.Algorithm, &item.TTL, &item.TimeoutSeconds, &item.ApprovalRequired,
		&item.CredentialPresent, &item.Lifecycle, &createdAt, &updatedAt); err != nil {
		return domain.ReverseDNSProvider{}, err
	}
	var err error
	item.CreatedAt, err = readTime(createdAt)
	if err == nil {
		item.UpdatedAt, err = readTime(updatedAt)
	}
	return item, err
}

func scanReverseDNSRecord(row scanner) (domain.ReverseDNSRecord, error) {
	var item domain.ReverseDNSRecord
	var address []byte
	var requestedAt time.Time
	var reviewedBy sql.NullString
	var reviewedAt, attemptedAt, appliedAt sql.NullTime
	if err := row.Scan(&item.ID, &item.ServerID, &item.NICID, &item.AssignmentID,
		&item.ProviderID, &address, &item.Hostname, &item.Generation, &item.State,
		&item.RequestedBy, &requestedAt, &reviewedBy, &reviewedAt, &item.ReviewReason,
		&attemptedAt, &appliedAt, &item.ErrorCode, &item.ServerName, &item.RequestedByName); err != nil {
		return domain.ReverseDNSRecord{}, err
	}
	parsed, valid := parseDBAddress(address)
	if !valid {
		return domain.ReverseDNSRecord{}, fmt.Errorf("stored reverse DNS address is invalid")
	}
	item.Address = parsed.Unmap()
	var err error
	item.RequestedAt, err = readTime(requestedAt)
	if reviewedBy.Valid {
		item.ReviewedBy = reviewedBy.String
	}
	if err == nil {
		item.ReviewedAt, err = timePtr(reviewedAt)
	}
	if err == nil {
		item.AttemptedAt, err = timePtr(attemptedAt)
	}
	if err == nil {
		item.AppliedAt, err = timePtr(appliedAt)
	}
	return item, err
}

func canonicalDNSServer(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	host, port, err := net.SplitHostPort(raw)
	if err != nil || host == "" || len(host) > 253 {
		return "", fmt.Errorf("DNS update server must be host:port")
	}
	value, err := strconv.ParseUint(port, 10, 16)
	if err != nil || value == 0 {
		return "", fmt.Errorf("DNS update server port is invalid")
	}
	if address, err := netip.ParseAddr(host); err == nil {
		return net.JoinHostPort(address.Unmap().String(), port), nil
	}
	canonical, err := canonicalDNSName(host)
	if err != nil {
		return "", fmt.Errorf("DNS update server name is invalid")
	}
	return net.JoinHostPort(strings.TrimSuffix(canonical, "."), port), nil
}

func canonicalDNSName(raw string) (string, error) {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" || strings.ContainsAny(raw, "\x00\r\n\t /:@") {
		return "", fmt.Errorf("DNS name is invalid")
	}
	if !strings.HasSuffix(raw, ".") {
		raw += "."
	}
	if len(raw) > 254 {
		return "", fmt.Errorf("DNS name is too long")
	}
	labels := strings.Split(strings.TrimSuffix(raw, "."), ".")
	for _, label := range labels {
		if len(label) < 1 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", fmt.Errorf("DNS label is invalid")
		}
		for _, character := range label {
			if character != '-' && (character < 'a' || character > 'z') &&
				(character < '0' || character > '9') {
				return "", fmt.Errorf("DNS label is invalid")
			}
		}
	}
	return raw, nil
}
