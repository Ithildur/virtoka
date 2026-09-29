// Package pbsrepo implements the Node-side Proxmox Backup Server boundary.
// PBS is a snapshot protocol, not an ObjectEndpoint and not an argv escape.
package pbsrepo

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Ithildur/virtoka/internal/contextio"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/hostexec"
	"github.com/Ithildur/virtoka/internal/node/objectstore"
	"github.com/Ithildur/virtoka/internal/node/transferfile"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"golang.org/x/sys/unix"
)

// ManifestArchive holds the provider manifest in a PBS snapshot.
const ManifestArchive = "manifest.conf"

const (
	executable       = "/usr/bin/proxmox-backup-client"
	maximumArchives  = 192
	maximumListBytes = 4 << 20
)

var (
	archivePattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}\.(img|conf|log)$`)
	tokenIDPattern  = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9._-]+![A-Za-z0-9._-]+$`)
	hostnamePattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*$`)
)

// Available reports whether the fixed, root-owned PBS client is installed.
// PBS remains an optional Host capability because its package repository is
// not part of every supported distribution's base trust configuration.
func Available() bool {
	return hostexec.Check(executable) == nil
}

// Archive binds one PBS archive name to exact immutable bytes.
type Archive struct {
	Name   string
	Source string
	Digest string
	Size   domain.Bytes
}

func runCommand(ctx context.Context, binary string, arguments, environment []string,
	stdout io.Writer) error {
	command := exec.CommandContext(ctx, binary, arguments...)
	command.Env = environment
	command.Stdout = stdout
	command.Stderr = io.Discard
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("PBS client command failed")
	}
	return nil
}

// Client owns one operation-scoped password file and isolated PBS client home.
type Client struct {
	target   domain.PBSRepository
	tokenID  string
	work     string
	password string
	run      func(context.Context, string, []string, []string, io.Writer) error
}

// New creates a protected PBS workspace. The token secret is written only to
// PBS_PASSWORD_FILE; it never enters argv, an environment value, or logs.
func New(root string, operationID domain.OperationID, target domain.PBSRepository,
	credential nodeproto.PBSRepositoryCredential) (*Client, error) {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root || root == "/" || operationID == "" ||
		!validTarget(target) || !validCredential(credential) {
		return nil, fmt.Errorf("PBS Repository client input is invalid")
	}
	if err := hostexec.Check(executable); err != nil {
		return nil, err
	}
	if err := ensureDirectory(root); err != nil {
		return nil, err
	}
	work, err := os.MkdirTemp(root, string(operationID)+"-")
	if err != nil {
		return nil, fmt.Errorf("create PBS workspace: %w", err)
	}
	if err := os.Chmod(work, 0o700); err != nil {
		_ = os.RemoveAll(work)
		return nil, err
	}
	client := &Client{target: target, tokenID: credential.TokenID, work: work,
		password: filepath.Join(work, "password"), run: runCommand}
	if err := writeProtected(client.password, []byte(credential.TokenSecret)); err != nil {
		_ = client.Close()
		return nil, err
	}
	return client, nil
}

// Snapshot returns the exact PBS host snapshot selected by a durable backup
// creation timestamp.
func Snapshot(serverID domain.ServerID, unix int64) (string, error) {
	if !identifier(string(serverID)) || unix <= 0 {
		return "", fmt.Errorf("PBS snapshot identity is invalid")
	}
	stamp := time.Unix(unix, 0).UTC().Format(time.RFC3339)
	return "host/" + string(serverID) + "/" + stamp, nil
}

// Publish creates one immutable snapshot or verifies an already completed
// exact retry. PBS receives fixed archive specs generated from typed inputs.
func (client *Client) Publish(ctx context.Context, serverID domain.ServerID, unix int64,
	archives []Archive, rate domain.Bytes) (string, error) {
	snapshot, err := Snapshot(serverID, unix)
	if err != nil {
		return "", err
	}
	if err := validateArchives(ctx, archives); err != nil {
		return "", err
	}
	exists, err := client.Exists(ctx, snapshot)
	if err != nil {
		return "", err
	}
	if exists {
		for _, archive := range archives {
			hash := sha256.New()
			if err := client.restore(ctx, snapshot, archive.Name, "-", rate, hash); err != nil {
				return "", err
			}
			if "sha256:"+hex.EncodeToString(hash.Sum(nil)) != archive.Digest {
				return "", objectstore.ErrCorrupt
			}
		}
		return snapshot, nil
	}
	arguments := []string{"backup"}
	for _, archive := range archives {
		arguments = append(arguments, archive.Name+":"+archive.Source)
	}
	arguments = append(arguments, "--backup-type", "host", "--backup-id", string(serverID),
		"--backup-time", strconv.FormatInt(unix, 10), "--crypt-mode", "none")
	arguments = append(arguments, client.commonArguments()...)
	if rate != 0 {
		arguments = append(arguments, "--rate", strconv.FormatUint(uint64(rate), 10))
	}
	if err := client.run(ctx, executable, arguments, client.environment(), nil); err != nil {
		return "", err
	}
	exists, err = client.Exists(ctx, snapshot)
	if err != nil || !exists {
		if err != nil {
			return "", err
		}
		return "", fmt.Errorf("PBS snapshot is not visible after backup")
	}
	return snapshot, nil
}

// Exists observes the group through a successful structured list. Network or
// authentication errors remain errors and are never interpreted as absence.
func (client *Client) Exists(ctx context.Context, snapshot string) (bool, error) {
	group, unix, err := parseSnapshot(snapshot)
	if err != nil {
		return false, err
	}
	var output limitedBuffer
	output.maximum = maximumListBytes
	arguments := []string{"snapshot", "list", group}
	arguments = append(arguments, client.commonArguments()...)
	arguments = append(arguments, "--output-format", "json")
	if err := client.run(ctx, executable, arguments, client.environment(), &output); err != nil {
		return false, err
	}
	var rows []map[string]json.RawMessage
	decoder := json.NewDecoder(bytes.NewReader(output.Bytes()))
	if decoder.Decode(&rows) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return false, fmt.Errorf("PBS snapshot list response is invalid")
	}
	for _, row := range rows {
		value, present := row["backup-time"]
		if !present {
			value = row["backup_time"]
		}
		if timestamp, ok := jsonInteger(value); ok && timestamp == unix {
			return true, nil
		}
	}
	return false, nil
}

// Fetch restores and verifies one exact PBS archive into a new local path.
func (client *Client) Fetch(ctx context.Context, snapshot, name, destination, digest string,
	size domain.Bytes, rate domain.Bytes) error {
	if size == 0 {
		return fmt.Errorf("PBS archive size is invalid")
	}
	return client.fetch(ctx, snapshot, name, destination, digest, size, size, rate)
}

// FetchBounded restores a small manifest whose exact encoded size is carried
// inside the manifest rather than the platform Backup row.
func (client *Client) FetchBounded(ctx context.Context, snapshot, name, destination, digest string,
	maximum, rate domain.Bytes) (domain.Bytes, error) {
	if maximum == 0 {
		return 0, fmt.Errorf("PBS archive bound is invalid")
	}
	if err := client.fetch(ctx, snapshot, name, destination, digest, 0, maximum, rate); err != nil {
		return 0, err
	}
	info, err := os.Stat(destination)
	if err != nil {
		return 0, err
	}
	return domain.Bytes(info.Size()), nil
}

func (client *Client) fetch(ctx context.Context, snapshot, name, destination, digest string,
	size, maximum, rate domain.Bytes) error {
	if _, _, err := parseSnapshot(snapshot); err != nil || !archivePattern.MatchString(name) ||
		!validDigest(digest) || maximum == 0 || !filepath.IsAbs(destination) {
		return fmt.Errorf("PBS restore input is invalid")
	}
	temporary := filepath.Join(client.work, "restore-"+archiveToken(name))
	_ = os.Remove(temporary)
	defer os.Remove(temporary)
	if err := client.restore(ctx, snapshot, name, temporary, rate, nil); err != nil {
		return err
	}
	actual, err := verifyFile(ctx, temporary, digest, maximum)
	if err != nil || size != 0 && actual != size {
		if err != nil {
			return err
		}
		return objectstore.ErrCorrupt
	}
	return installFile(ctx, temporary, destination)
}

func (client *Client) restore(ctx context.Context, snapshot, name, destination string, rate domain.Bytes, stdout io.Writer) error {
	arguments := []string{"restore", snapshot, name, destination, "--crypt-mode", "none"}
	arguments = append(arguments, client.commonArguments()...)
	if rate != 0 {
		arguments = append(arguments, "--rate", strconv.FormatUint(uint64(rate), 10))
	}
	return client.run(ctx, executable, arguments, client.environment(), stdout)
}

// Forget removes one exact snapshot and proves it is absent. A previously
// absent snapshot is idempotent success.
func (client *Client) Forget(ctx context.Context, snapshot string) error {
	exists, err := client.Exists(ctx, snapshot)
	if err != nil || !exists {
		return err
	}
	arguments := []string{"snapshot", "forget", snapshot}
	arguments = append(arguments, client.commonArguments()...)
	if err := client.run(ctx, executable, arguments, client.environment(), nil); err != nil {
		return err
	}
	exists, err = client.Exists(ctx, snapshot)
	if err != nil {
		return err
	}
	if exists {
		return fmt.Errorf("PBS snapshot still exists after forget")
	}
	return nil
}

func (client *Client) commonArguments() []string {
	arguments := []string{"--repository", client.tokenID + "@" + net.JoinHostPort(client.target.Host,
		strconv.Itoa(int(client.target.Port))) + ":" + client.target.Datastore}
	if client.target.Namespace != "" {
		arguments = append(arguments, "--ns", client.target.Namespace)
	}
	return arguments
}

func (client *Client) environment() []string {
	return []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C.UTF-8", "LC_ALL=C.UTF-8",
		"HOME=" + client.work, "XDG_CONFIG_HOME=" + filepath.Join(client.work, "config"),
		"XDG_CACHE_HOME=" + filepath.Join(client.work, "cache"), "PBS_LOG=error",
		"PBS_PASSWORD_FILE=" + client.password, "PBS_FINGERPRINT=" + pbsFingerprint(client.target.Fingerprint)}
}

func validateArchives(ctx context.Context, archives []Archive) error {
	if len(archives) == 0 || len(archives) > maximumArchives {
		return fmt.Errorf("PBS archive set is invalid")
	}
	seen := make(map[string]struct{}, len(archives))
	for _, archive := range archives {
		if !archivePattern.MatchString(archive.Name) || !validDigest(archive.Digest) || archive.Size == 0 {
			return fmt.Errorf("PBS archive is invalid")
		}
		if _, duplicate := seen[archive.Name]; duplicate {
			return fmt.Errorf("PBS archive name is duplicated")
		}
		seen[archive.Name] = struct{}{}
		if !filepath.IsAbs(archive.Source) {
			return fmt.Errorf("PBS archive source is invalid")
		}
		actual, err := verifyFile(ctx, archive.Source, archive.Digest, archive.Size)
		// A local manifest mismatch is not a remote snapshot collision.
		if errors.Is(err, objectstore.ErrCorrupt) {
			return fmt.Errorf("PBS archive source differs from its manifest")
		}
		if err != nil {
			return fmt.Errorf("read PBS archive source: %w", err)
		}
		if actual != archive.Size {
			return fmt.Errorf("PBS archive source differs from its manifest")
		}
	}
	return nil
}

// Close removes the operation password file and isolated client home.
func (client *Client) Close() error {
	if client == nil {
		return nil
	}
	client.tokenID = ""
	if client.work == "" {
		return nil
	}
	work := client.work
	client.work = ""
	client.password = ""
	return os.RemoveAll(work)
}

type limitedBuffer struct {
	bytes.Buffer
	maximum int
}

func (buffer *limitedBuffer) Write(payload []byte) (int, error) {
	if buffer.Len()+len(payload) > buffer.maximum {
		return 0, fmt.Errorf("PBS response exceeds limit")
	}
	return buffer.Buffer.Write(payload)
}

func parseSnapshot(snapshot string) (string, int64, error) {
	parts := strings.Split(snapshot, "/")
	if len(parts) != 3 || parts[0] != "host" || !identifier(parts[1]) {
		return "", 0, fmt.Errorf("PBS snapshot is invalid")
	}
	stamp, err := time.Parse(time.RFC3339, parts[2])
	if err != nil || stamp.Location() != time.UTC || stamp.Format(time.RFC3339) != parts[2] {
		return "", 0, fmt.Errorf("PBS snapshot is invalid")
	}
	return strings.Join(parts[:2], "/"), stamp.Unix(), nil
}

func jsonInteger(raw json.RawMessage) (int64, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	var number json.Number
	if json.Unmarshal(raw, &number) == nil {
		value, err := strconv.ParseInt(string(number), 10, 64)
		return value, err == nil
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		value, err := strconv.ParseInt(text, 10, 64)
		return value, err == nil
	}
	return 0, false
}

func validTarget(target domain.PBSRepository) bool {
	if target.Host == "" || target.Host != strings.ToLower(target.Host) || target.Port == 0 ||
		strings.ContainsAny(target.Host, "\x00/\\@[] \t\r\n") ||
		!identifier(target.Datastore) || !validDigest(target.Fingerprint) ||
		!domain.ValidObjectPrefix(target.Namespace) {
		return false
	}
	if _, err := netip.ParseAddr(target.Host); err != nil && !hostnamePattern.MatchString(target.Host) {
		return false
	}
	if target.Namespace == "" {
		return true
	}
	return len(strings.Split(target.Namespace, "/")) <= 8
}

func validCredential(credential nodeproto.PBSRepositoryCredential) bool {
	return tokenIDPattern.MatchString(credential.TokenID) && credential.TokenSecret != "" &&
		len(credential.TokenSecret) <= 4096 && !strings.ContainsAny(credential.TokenSecret, "\x00\r\n")
}

func identifier(value string) bool {
	if value == "" || len(value) > 160 {
		return false
	}
	for _, character := range value {
		if character != '_' && character != '-' && (character < '0' || character > '9') &&
			(character < 'A' || character > 'Z') && (character < 'a' || character > 'z') {
			return false
		}
	}
	return true
}

func validDigest(value string) bool {
	if len(value) != len("sha256:")+sha256.Size*2 || !strings.HasPrefix(value, "sha256:") {
		return false
	}
	_, err := hex.DecodeString(strings.TrimPrefix(value, "sha256:"))
	return err == nil
}

func pbsFingerprint(value string) string {
	hexValue := strings.TrimPrefix(value, "sha256:")
	pairs := make([]string, 0, len(hexValue)/2)
	for index := 0; index < len(hexValue); index += 2 {
		pairs = append(pairs, strings.ToUpper(hexValue[index:index+2]))
	}
	return strings.Join(pairs, ":")
}

func archiveToken(name string) string {
	digest := sha256.Sum256([]byte(name))
	return hex.EncodeToString(digest[:16])
}

func verifyFile(ctx context.Context, path, digest string, maximum domain.Bytes) (domain.Bytes, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return 0, err
	}
	stat, ok := infoSyscall(info)
	if !ok || !info.Mode().IsRegular() || info.Size() <= 0 ||
		uint64(info.Size()) > uint64(maximum) || stat.Uid != 0 || info.Mode().Perm()&0o022 != 0 {
		return 0, objectstore.ErrCorrupt
	}
	actual, err := transferfile.Digest(ctx, file)
	if err != nil {
		return 0, err
	}
	if actual != digest {
		return 0, objectstore.ErrCorrupt
	}
	return domain.Bytes(info.Size()), nil
}

func installFile(ctx context.Context, source, destination string) error {
	input, err := os.OpenFile(source, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.OpenFile(destination,
		os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	installed := false
	defer func() {
		_ = output.Close()
		if !installed {
			_ = os.Remove(destination)
		}
	}()
	if _, err := contextio.Copy(ctx, output, input); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("install PBS archive: %w", err)
	}
	if err := output.Sync(); err != nil {
		return fmt.Errorf("install PBS archive: %w", err)
	}
	if err := output.Close(); err != nil {
		return fmt.Errorf("install PBS archive: %w", err)
	}
	installed = true
	return nil
}

func ensureDirectory(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	stat, ok := infoSyscall(info)
	if err != nil || !ok || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 ||
		stat.Uid != 0 || info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("PBS workspace root is not protected")
	}
	return nil
}

func writeProtected(path string, value []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	written := false
	defer func() {
		_ = file.Close()
		if !written {
			_ = os.Remove(path)
		}
	}()
	if _, err := file.Write(value); err != nil {
		return fmt.Errorf("write protected PBS credential")
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("write protected PBS credential")
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("write protected PBS credential")
	}
	written = true
	return nil
}

func infoSyscall(info os.FileInfo) (*syscall.Stat_t, bool) {
	if info == nil {
		return nil, false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return stat, ok
}
