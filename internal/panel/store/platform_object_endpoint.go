package store

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/netip"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/credential"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"golang.org/x/crypto/ssh"
)

const (
	objectEndpointCredentialDomain = "object-endpoint-credential-v1"
	legacySSHDSAKeyType            = "ssh-dss"
)

var endpointHostnamePattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*$`)
var s3BucketPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
var sshUsernamePattern = regexp.MustCompile(`^[a-z_][a-z0-9._-]{0,63}$`)

// ObjectEndpointCredentialCreate is the one-time secret input for an endpoint
// revision. Driver selects the exact fields; unused fields are rejected.
type ObjectEndpointCredentialCreate struct {
	Username        string
	Password        string
	PrivateKey      string
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
}

type ObjectEndpointCreate struct {
	Name       string
	Spec       domain.ObjectEndpointSpec
	Credential ObjectEndpointCredentialCreate
	ActorID    string
}

type ObjectEndpointRevisionCreate struct {
	EndpointID domain.ObjectEndpointID
	Spec       domain.ObjectEndpointSpec
	Credential ObjectEndpointCredentialCreate
	ActorID    string
}

// CreateObjectEndpoint creates a stable identity and its first immutable revision.
func (tx *PlatformTx) CreateObjectEndpoint(ctx context.Context,
	input ObjectEndpointCreate) (domain.ObjectEndpointView, error) {
	if err := validateDisplayName(input.Name, "object endpoint name"); err != nil {
		return domain.ObjectEndpointView{}, err
	}
	if input.ActorID == "" {
		return domain.ObjectEndpointView{}, fmt.Errorf("%w: actor is required", ErrInvalid)
	}
	spec, rawSpec, err := tx.canonicalObjectEndpointSpec(ctx, input.Spec)
	if err != nil {
		return domain.ObjectEndpointView{}, err
	}
	kind, plaintext, err := canonicalObjectEndpointCredential(spec.Driver, input.Credential)
	if err != nil {
		return domain.ObjectEndpointView{}, err
	}
	defer clear(plaintext)
	endpointID, err := newID("object_endpoint")
	if err != nil {
		return domain.ObjectEndpointView{}, err
	}
	revisionID, err := newID("object_endpoint_revision")
	if err != nil {
		return domain.ObjectEndpointView{}, err
	}
	envelope, err := tx.sealObjectEndpointCredential(endpointID, revisionID, spec.Driver, 1, plaintext)
	if err != nil {
		return domain.ObjectEndpointView{}, err
	}
	now := databaseTime(tx.now)
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO object_endpoints (
		id, name, lifecycle, created_at, updated_at
	) VALUES (?, ?, 'active', ?, ?)`, endpointID, strings.TrimSpace(input.Name), now, now); err != nil {
		return domain.ObjectEndpointView{}, dbError(err)
	}
	if err := tx.insertObjectEndpointRevision(ctx, revisionID, endpointID, 1, spec.Driver,
		rawSpec, kind, envelope, input.ActorID); err != nil {
		return domain.ObjectEndpointView{}, err
	}
	return domain.ObjectEndpointView{ObjectEndpoint: domain.ObjectEndpoint{
		ID: domain.ObjectEndpointID(endpointID), Name: strings.TrimSpace(input.Name),
		Lifecycle: domain.ResourceLifecycleActive, CreatedAt: tx.now, UpdatedAt: tx.now,
	}, LatestRevision: domain.ObjectEndpointRevision{
		ID: domain.ObjectEndpointRevisionID(revisionID), EndpointID: domain.ObjectEndpointID(endpointID),
		Number: 1, Spec: spec, CredentialKind: kind, CredentialPresent: len(plaintext) != 0,
		PublishedAt: tx.now, PublishedBy: input.ActorID,
	}}, nil
}

// PublishObjectEndpointRevision adds one complete immutable configuration.
// Existing repositories remain pinned to their prior revision.
func (tx *PlatformTx) PublishObjectEndpointRevision(ctx context.Context,
	input ObjectEndpointRevisionCreate) (domain.ObjectEndpointRevision, error) {
	if input.EndpointID == "" || input.ActorID == "" {
		return domain.ObjectEndpointRevision{}, fmt.Errorf("%w: endpoint and actor are required", ErrInvalid)
	}
	spec, rawSpec, err := tx.canonicalObjectEndpointSpec(ctx, input.Spec)
	if err != nil {
		return domain.ObjectEndpointRevision{}, err
	}
	kind, plaintext, err := canonicalObjectEndpointCredential(spec.Driver, input.Credential)
	if err != nil {
		return domain.ObjectEndpointRevision{}, err
	}
	defer clear(plaintext)
	var number uint64
	if err := tx.rw.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision.revision_number), 0) + 1
		FROM object_endpoints endpoint
		LEFT JOIN object_endpoint_revisions revision ON revision.endpoint_id = endpoint.id
		WHERE endpoint.id = ? AND endpoint.lifecycle = 'active'`, input.EndpointID).Scan(&number); err != nil {
		return domain.ObjectEndpointRevision{}, err
	}
	if number <= 1 {
		return domain.ObjectEndpointRevision{}, fmt.Errorf("%w: ObjectEndpoint is unavailable", ErrNotFound)
	}
	revisionID, err := newID("object_endpoint_revision")
	if err != nil {
		return domain.ObjectEndpointRevision{}, err
	}
	envelope, err := tx.sealObjectEndpointCredential(string(input.EndpointID), revisionID,
		spec.Driver, number, plaintext)
	if err != nil {
		return domain.ObjectEndpointRevision{}, err
	}
	if err := tx.insertObjectEndpointRevision(ctx, revisionID, string(input.EndpointID), number,
		spec.Driver, rawSpec, kind, envelope, input.ActorID); err != nil {
		return domain.ObjectEndpointRevision{}, err
	}
	return domain.ObjectEndpointRevision{ID: domain.ObjectEndpointRevisionID(revisionID),
		EndpointID: input.EndpointID, Number: number, Spec: spec, CredentialKind: kind,
		CredentialPresent: len(plaintext) != 0, PublishedAt: tx.now, PublishedBy: input.ActorID}, nil
}

func (tx *PlatformTx) insertObjectEndpointRevision(ctx context.Context, revisionID, endpointID string,
	number uint64, driver domain.ObjectEndpointDriver, rawSpec []byte,
	kind domain.ObjectEndpointCredentialKind, envelope credential.Envelope, actorID string) error {
	ciphertext := envelope.Ciphertext
	if ciphertext == nil {
		ciphertext = []byte{}
	}
	_, err := tx.rw.ExecContext(ctx, `INSERT INTO object_endpoint_revisions (
		id, endpoint_id, revision_number, driver, spec_json, credential_kind,
		credential_ciphertext, cipher_version, key_version, published_at, published_by
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, revisionID, endpointID, number, driver,
		string(rawSpec), kind, ciphertext, envelope.CipherVersion, envelope.KeyVersion,
		databaseTime(tx.now), actorID)
	return dbError(err)
}

func (tx *PlatformTx) sealObjectEndpointCredential(endpointID, revisionID string,
	driver domain.ObjectEndpointDriver, number uint64, plaintext []byte) (credential.Envelope, error) {
	if len(plaintext) == 0 {
		return credential.Envelope{}, nil
	}
	return tx.keyring.Seal(objectEndpointCredentialDomain,
		objectEndpointCredentialAAD(endpointID, revisionID, driver, number), plaintext)
}

func objectEndpointCredentialAAD(endpointID, revisionID string,
	driver domain.ObjectEndpointDriver, number uint64) []string {
	return []string{endpointID, revisionID, string(driver), fmt.Sprint(number)}
}

// ListObjectEndpoints returns public endpoint facts with the latest revision.
func (s *Platform) ListObjectEndpoints(ctx context.Context, after domain.ObjectEndpointID,
	limit int) ([]domain.ObjectEndpointView, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: endpoint page size must be between 1 and 200", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT endpoint.id, endpoint.name, endpoint.lifecycle,
		endpoint.created_at, endpoint.updated_at, revision.id, revision.revision_number,
		revision.driver, revision.spec_json, revision.credential_kind,
		octet_length(revision.credential_ciphertext) > 0, revision.published_at, revision.published_by
		FROM object_endpoints endpoint
		JOIN object_endpoint_revisions revision ON revision.endpoint_id = endpoint.id
		 AND revision.revision_number = (SELECT MAX(latest.revision_number)
			FROM object_endpoint_revisions latest WHERE latest.endpoint_id = endpoint.id)
		WHERE endpoint.id > ? ORDER BY endpoint.id LIMIT ?`, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.ObjectEndpointView, 0, limit)
	for rows.Next() {
		item, err := scanObjectEndpointView(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Platform) GetObjectEndpoint(ctx context.Context,
	id domain.ObjectEndpointID) (domain.ObjectEndpointView, error) {
	if id == "" {
		return domain.ObjectEndpointView{}, fmt.Errorf("%w: ObjectEndpoint ID is required", ErrInvalid)
	}
	item, err := scanObjectEndpointView(s.db.QueryRowContext(ctx, `SELECT endpoint.id,
		endpoint.name, endpoint.lifecycle, endpoint.created_at, endpoint.updated_at,
		revision.id, revision.revision_number, revision.driver, revision.spec_json,
		revision.credential_kind, octet_length(revision.credential_ciphertext) > 0,
		revision.published_at, revision.published_by
		FROM object_endpoints endpoint
		JOIN object_endpoint_revisions revision ON revision.endpoint_id = endpoint.id
		 AND revision.revision_number = (SELECT MAX(latest.revision_number)
			FROM object_endpoint_revisions latest WHERE latest.endpoint_id = endpoint.id)
		WHERE endpoint.id = ?`, id))
	if errorsIsNoRows(err) {
		return domain.ObjectEndpointView{}, ErrNotFound
	}
	return item, err
}

func (s *Platform) ListObjectEndpointRevisions(ctx context.Context,
	endpointID domain.ObjectEndpointID, after uint64, limit int) ([]domain.ObjectEndpointRevision, error) {
	if endpointID == "" || limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: endpoint revision query is invalid", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, endpoint_id, revision_number, driver,
		spec_json, credential_kind, octet_length(credential_ciphertext) > 0, published_at, published_by
		FROM object_endpoint_revisions WHERE endpoint_id = ? AND revision_number > ?
		ORDER BY revision_number LIMIT ?`, endpointID, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.ObjectEndpointRevision, 0, limit)
	for rows.Next() {
		item, err := scanObjectEndpointRevision(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func scanObjectEndpointView(row scanner) (domain.ObjectEndpointView, error) {
	var item domain.ObjectEndpointView
	var rawSpec string
	var createdAt, updatedAt, publishedAt time.Time
	if err := row.Scan(&item.ID, &item.Name, &item.Lifecycle, &createdAt, &updatedAt,
		&item.LatestRevision.ID, &item.LatestRevision.Number, &item.LatestRevision.Spec.Driver,
		&rawSpec, &item.LatestRevision.CredentialKind, &item.LatestRevision.CredentialPresent,
		&publishedAt, &item.LatestRevision.PublishedBy); err != nil {
		return domain.ObjectEndpointView{}, err
	}
	item.LatestRevision.EndpointID = item.ID
	if err := decodeStoredObjectEndpointSpec(rawSpec, &item.LatestRevision.Spec); err != nil {
		return domain.ObjectEndpointView{}, err
	}
	var err error
	item.CreatedAt, err = readTime(createdAt)
	if err != nil {
		return domain.ObjectEndpointView{}, err
	}
	item.UpdatedAt, err = readTime(updatedAt)
	if err != nil {
		return domain.ObjectEndpointView{}, err
	}
	item.LatestRevision.PublishedAt, err = readTime(publishedAt)
	return item, err
}

func scanObjectEndpointRevision(row scanner) (domain.ObjectEndpointRevision, error) {
	var item domain.ObjectEndpointRevision
	var rawSpec string
	var publishedAt time.Time
	if err := row.Scan(&item.ID, &item.EndpointID, &item.Number, &item.Spec.Driver, &rawSpec,
		&item.CredentialKind, &item.CredentialPresent, &publishedAt, &item.PublishedBy); err != nil {
		return domain.ObjectEndpointRevision{}, err
	}
	if err := decodeStoredObjectEndpointSpec(rawSpec, &item.Spec); err != nil {
		return domain.ObjectEndpointRevision{}, err
	}
	var err error
	item.PublishedAt, err = readTime(publishedAt)
	return item, err
}

func decodeStoredObjectEndpointSpec(raw string, target *domain.ObjectEndpointSpec) error {
	if json.Unmarshal([]byte(raw), target) != nil {
		return fmt.Errorf("stored ObjectEndpoint spec is invalid")
	}
	canonical, _, err := canonicalObjectEndpointSpecValue(*target)
	if err != nil || !reflect.DeepEqual(canonical, *target) {
		return fmt.Errorf("stored ObjectEndpoint spec is not canonical")
	}
	return nil
}

func (tx *PlatformTx) canonicalObjectEndpointSpec(ctx context.Context,
	spec domain.ObjectEndpointSpec) (domain.ObjectEndpointSpec, []byte, error) {
	canonical, raw, err := canonicalObjectEndpointSpecValue(spec)
	if err != nil {
		return domain.ObjectEndpointSpec{}, nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if canonical.Driver == domain.ObjectEndpointLocalMount {
		var matches int
		if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM storage_locations
			WHERE id = ? AND host_id = ? AND lifecycle = 'active'`,
			canonical.LocalMount.StorageLocationID, canonical.LocalMount.HostID).Scan(&matches); err != nil {
			return domain.ObjectEndpointSpec{}, nil, err
		}
		if matches != 1 {
			return domain.ObjectEndpointSpec{}, nil, fmt.Errorf("%w: local mount StorageLocation is unavailable", ErrConflict)
		}
	}
	return canonical, raw, nil
}

func canonicalObjectEndpointSpecValue(spec domain.ObjectEndpointSpec) (domain.ObjectEndpointSpec, []byte, error) {
	if spec.LocalMount != nil {
		value := *spec.LocalMount
		spec.LocalMount = &value
	}
	if spec.WebDAV != nil {
		value := *spec.WebDAV
		spec.WebDAV = &value
	}
	if spec.SFTP != nil {
		value := *spec.SFTP
		spec.SFTP = &value
	}
	if spec.FTPS != nil {
		value := *spec.FTPS
		spec.FTPS = &value
	}
	if spec.S3 != nil {
		value := *spec.S3
		spec.S3 = &value
	}
	if spec.RsyncSSH != nil {
		value := *spec.RsyncSSH
		spec.RsyncSSH = &value
	}
	if spec.Policy.ConnectTimeoutSeconds < 5 || spec.Policy.ConnectTimeoutSeconds > 300 ||
		spec.Policy.IOTimeoutSeconds < 5 || spec.Policy.IOTimeoutSeconds > 3600 ||
		spec.Policy.MaxConcurrent == 0 || spec.Policy.MaxConcurrent > 32 ||
		spec.Policy.MaxObjectBytes < 1<<20 || spec.Policy.MaxObjectBytes > 1<<50 ||
		spec.Policy.BandwidthLimitBPS != 0 && spec.Policy.BandwidthLimitBPS < 64<<10 {
		return domain.ObjectEndpointSpec{}, nil, fmt.Errorf("object transfer policy is invalid")
	}
	variants := []bool{spec.LocalMount != nil, spec.WebDAV != nil, spec.SFTP != nil,
		spec.FTPS != nil, spec.S3 != nil, spec.RsyncSSH != nil}
	if countTrue(variants) != 1 {
		return domain.ObjectEndpointSpec{}, nil, fmt.Errorf("exactly one endpoint driver configuration is required")
	}
	switch spec.Driver {
	case domain.ObjectEndpointLocalMount:
		if spec.LocalMount == nil || spec.LocalMount.HostID <= 0 || spec.LocalMount.StorageLocationID == "" {
			return domain.ObjectEndpointSpec{}, nil, fmt.Errorf("local mount configuration is invalid")
		}
	case domain.ObjectEndpointWebDAV:
		if spec.WebDAV == nil || canonicalNetworkEndpoint(&spec.WebDAV.Host, spec.WebDAV.Port,
			&spec.WebDAV.Root) != nil || canonicalCAPEM(&spec.WebDAV.CAPEM) != nil {
			return domain.ObjectEndpointSpec{}, nil, fmt.Errorf("HTTPS WebDAV configuration is invalid")
		}
	case domain.ObjectEndpointSFTP:
		if spec.SFTP == nil || canonicalNetworkEndpoint(&spec.SFTP.Host, spec.SFTP.Port,
			&spec.SFTP.Root) != nil || canonicalSSHHostKey(&spec.SFTP.HostKey) != nil {
			return domain.ObjectEndpointSpec{}, nil, fmt.Errorf("SFTP configuration is invalid")
		}
	case domain.ObjectEndpointFTPS:
		if spec.FTPS == nil || !slices.Contains([]domain.FTPSTLSMode{domain.FTPSTLSExplicit,
			domain.FTPSTLSImplicit}, spec.FTPS.TLSMode) || canonicalNetworkEndpoint(
			&spec.FTPS.Host, spec.FTPS.Port, &spec.FTPS.Root) != nil || canonicalCAPEM(&spec.FTPS.CAPEM) != nil {
			return domain.ObjectEndpointSpec{}, nil, fmt.Errorf("FTPS configuration is invalid")
		}
	case domain.ObjectEndpointS3:
		if spec.S3 == nil || canonicalHost(&spec.S3.Host) != nil || spec.S3.Port == 0 ||
			canonicalCAPEM(&spec.S3.CAPEM) != nil || !s3BucketPattern.MatchString(spec.S3.Bucket) ||
			strings.Contains(spec.S3.Bucket, "..") || !validToken(spec.S3.Region, 64) {
			return domain.ObjectEndpointSpec{}, nil, fmt.Errorf("S3-compatible configuration is invalid")
		}
		prefix, err := canonicalObjectPrefix(spec.S3.Prefix)
		if err != nil {
			return domain.ObjectEndpointSpec{}, nil, fmt.Errorf("S3-compatible prefix is invalid")
		}
		spec.S3.Prefix = prefix
	case domain.ObjectEndpointRsyncSSH:
		if spec.RsyncSSH == nil || canonicalNetworkEndpoint(&spec.RsyncSSH.Host,
			spec.RsyncSSH.Port, &spec.RsyncSSH.Root) != nil || spec.RsyncSSH.Root == "/" ||
			canonicalSSHHostKey(&spec.RsyncSSH.HostKey) != nil {
			return domain.ObjectEndpointSpec{}, nil, fmt.Errorf("rsync-over-SSH configuration is invalid")
		}
	default:
		return domain.ObjectEndpointSpec{}, nil, fmt.Errorf("object endpoint driver is invalid")
	}
	raw, err := json.Marshal(spec)
	if err != nil || len(raw) > 64<<10 {
		return domain.ObjectEndpointSpec{}, nil, fmt.Errorf("object endpoint spec is too large")
	}
	return spec, raw, nil
}

func canonicalObjectEndpointCredential(driver domain.ObjectEndpointDriver,
	input ObjectEndpointCredentialCreate) (domain.ObjectEndpointCredentialKind, []byte, error) {
	unused := func(values ...string) bool {
		for _, value := range values {
			if value != "" {
				return false
			}
		}
		return true
	}
	var kind domain.ObjectEndpointCredentialKind
	var value any
	switch driver {
	case domain.ObjectEndpointLocalMount:
		if !unused(input.Username, input.Password, input.PrivateKey, input.AccessKeyID,
			input.SecretAccessKey, input.SessionToken) {
			return "", nil, fmt.Errorf("%w: local mount cannot have a credential", ErrInvalid)
		}
		return domain.ObjectEndpointCredentialNone, nil, nil
	case domain.ObjectEndpointWebDAV, domain.ObjectEndpointFTPS:
		if !validCredentialText(input.Username, 256) || !validSecret(input.Password, 4096) ||
			!unused(input.PrivateKey, input.AccessKeyID, input.SecretAccessKey, input.SessionToken) {
			return "", nil, fmt.Errorf("%w: username/password credential is invalid", ErrInvalid)
		}
		kind = domain.ObjectEndpointCredentialUsernamePassword
		value = nodeproto.ObjectRepositoryCredential{Kind: kind,
			Username: input.Username, Password: input.Password}
	case domain.ObjectEndpointSFTP, domain.ObjectEndpointRsyncSSH:
		if !sshUsernamePattern.MatchString(input.Username) || input.PrivateKey == "" ||
			len(input.PrivateKey) > 64<<10 || !unused(input.Password, input.AccessKeyID,
			input.SecretAccessKey, input.SessionToken) {
			return "", nil, fmt.Errorf("%w: SSH credential is invalid", ErrInvalid)
		}
		parsed, err := ssh.ParseRawPrivateKey([]byte(input.PrivateKey))
		if err != nil {
			return "", nil, fmt.Errorf("%w: SSH private key is invalid", ErrInvalid)
		}
		signer, err := ssh.NewSignerFromKey(parsed)
		if err != nil || signer.PublicKey().Type() != ssh.KeyAlgoED25519 {
			return "", nil, fmt.Errorf("%w: SSH private key must use Ed25519", ErrInvalid)
		}
		kind = domain.ObjectEndpointCredentialSSHPrivateKey
		value = nodeproto.ObjectRepositoryCredential{Kind: kind,
			Username: input.Username, PrivateKey: input.PrivateKey}
	case domain.ObjectEndpointS3:
		if !validCredentialText(input.AccessKeyID, 1024) || !validSecret(input.SecretAccessKey, 4096) ||
			input.SessionToken != "" && !validSecret(input.SessionToken, 16<<10) ||
			!unused(input.Username, input.Password, input.PrivateKey) {
			return "", nil, fmt.Errorf("%w: S3 access credential is invalid", ErrInvalid)
		}
		kind = domain.ObjectEndpointCredentialS3AccessKey
		value = nodeproto.ObjectRepositoryCredential{Kind: kind, AccessKeyID: input.AccessKeyID,
			SecretAccessKey: input.SecretAccessKey, SessionToken: input.SessionToken}
	default:
		return "", nil, fmt.Errorf("%w: object endpoint driver is invalid", ErrInvalid)
	}
	raw, err := json.Marshal(value)
	if err != nil || len(raw) > 64<<10 {
		return "", nil, fmt.Errorf("%w: object endpoint credential is invalid", ErrInvalid)
	}
	return kind, raw, nil
}

func canonicalNetworkEndpoint(host *string, port uint16, root *string) error {
	if canonicalHost(host) != nil || port == 0 {
		return fmt.Errorf("network endpoint is invalid")
	}
	canonical, err := canonicalRemoteRoot(*root)
	if err != nil {
		return err
	}
	*root = canonical
	return nil
}

func canonicalCAPEM(value *string) error {
	if value == nil || len(*value) == 0 || len(*value) > 64<<10 {
		return fmt.Errorf("CA bundle is invalid")
	}
	rest := []byte(*value)
	var output bytes.Buffer
	seen := make(map[string]struct{})
	for len(bytes.TrimSpace(rest)) != 0 {
		block, remaining := pem.Decode(rest)
		if block == nil || block.Type != "CERTIFICATE" || len(block.Headers) != 0 {
			return fmt.Errorf("CA bundle is invalid")
		}
		certificate, err := x509.ParseCertificate(block.Bytes)
		if err != nil || !certificate.IsCA {
			return fmt.Errorf("CA bundle contains a non-CA certificate")
		}
		key := string(certificate.Raw)
		if _, duplicate := seen[key]; duplicate {
			return fmt.Errorf("CA bundle contains a duplicate certificate")
		}
		seen[key] = struct{}{}
		if err := pem.Encode(&output, &pem.Block{Type: "CERTIFICATE", Bytes: certificate.Raw}); err != nil {
			return err
		}
		rest = remaining
	}
	if len(seen) == 0 {
		return fmt.Errorf("CA bundle is empty")
	}
	*value = output.String()
	return nil
}

func canonicalSSHHostKey(value *string) error {
	if value == nil || len(*value) == 0 || len(*value) > 16<<10 {
		return fmt.Errorf("SSH host key is invalid")
	}
	key, _, _, rest, err := ssh.ParseAuthorizedKey([]byte(*value))
	if err != nil || len(bytes.TrimSpace(rest)) != 0 || key.Type() == legacySSHDSAKeyType {
		return fmt.Errorf("SSH host key is invalid")
	}
	*value = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
	return nil
}

func canonicalHost(host *string) error {
	value := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(*host), "."))
	if len(value) == 0 || len(value) > 253 || strings.ContainsAny(value, "\x00/\\@[] \t\r\n") {
		return fmt.Errorf("host is invalid")
	}
	if _, err := netip.ParseAddr(value); err != nil && !endpointHostnamePattern.MatchString(value) {
		return fmt.Errorf("host is invalid")
	}
	*host = value
	return nil
}

func canonicalRemoteRoot(value string) (string, error) {
	if value == "" || len(value) > 1024 || !strings.HasPrefix(value, "/") ||
		!domain.ValidObjectPrefix(strings.TrimPrefix(value, "/")) || path.Clean(value) != value {
		return "", fmt.Errorf("root is invalid")
	}
	return value, nil
}

func canonicalObjectPrefix(value string) (string, error) {
	value = strings.TrimSuffix(value, "/")
	if !domain.ValidObjectPrefix(value) {
		return "", fmt.Errorf("object prefix is invalid")
	}
	return value, nil
}

func validCredentialText(value string, maximum int) bool {
	return value != "" && len(value) <= maximum && !strings.ContainsAny(value, "\x00\r\n")
}

func validSecret(value string, maximum int) bool {
	return value != "" && len(value) <= maximum && !strings.ContainsAny(value, "\x00\r\n")
}

func validToken(value string, maximum int) bool {
	return value != "" && len(value) <= maximum && !strings.ContainsAny(value, "\x00/\\@ \t\r\n")
}

func countTrue(values []bool) int {
	count := 0
	for _, value := range values {
		if value {
			count++
		}
	}
	return count
}
