// Package objectstore implements the Node-side byte-object boundary for
// administrator-published ObjectEndpoint revisions. It never accepts a remote
// name, URL, command, argv, or filesystem root from an operation request.
package objectstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Ithildur/virtoka/internal/contextio"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/hostexec"
	"github.com/Ithildur/virtoka/internal/node/transferfile"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const (
	rcloneExecutable             = "/usr/bin/rclone"
	rsyncExecutable              = "/usr/bin/rsync"
	sshExecutable                = "/usr/bin/ssh"
	credentialPreparationTimeout = 10 * time.Second
	processPipeDrainTimeout      = 5 * time.Second
)

var (
	ErrNotFound = errors.New("repository object not found")
	ErrCorrupt  = errors.New("repository object is corrupt")
)

// Support reports the remote object protocols usable by the installed,
// root-owned transfer tools. Missing tools narrow the Host fact; they never
// turn into an implicit fallback to another protocol or to Panel transfer.
func Support() domain.RepositorySupport {
	support := domain.RepositorySupport{}
	if hostexec.Check(rcloneExecutable) == nil {
		support.ObjectDrivers = append(support.ObjectDrivers,
			domain.ObjectEndpointWebDAV,
			domain.ObjectEndpointSFTP,
			domain.ObjectEndpointFTPS,
			domain.ObjectEndpointS3,
		)
		if hostexec.Check(rsyncExecutable) == nil && hostexec.Check(sshExecutable) == nil {
			support.ObjectDrivers = append(support.ObjectDrivers, domain.ObjectEndpointRsyncSSH)
		}
	}
	slices.Sort(support.ObjectDrivers)
	return support
}

func runCommand(ctx context.Context, executable string, arguments, environment []string,
	stdin io.Reader, stdout io.Writer) error {
	command := exec.CommandContext(ctx, executable, arguments...)
	command.Env = environment
	command.Stdin = stdin
	command.Stdout = stdout
	command.Stderr = io.Discard
	// rsync can spawn ssh. Bound pipe draining after cancellation so an
	// inherited descriptor cannot keep the Node operation goroutine alive.
	command.WaitDelay = processPipeDrainTimeout
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &commandError{err: err}
	}
	return nil
}

type commandError struct{ err error }

func (failure *commandError) Error() string { return "repository transfer command failed" }
func (failure *commandError) Unwrap() error { return failure.err }

func (failure *commandError) ExitCode() int {
	var exit *exec.ExitError
	if errors.As(failure.err, &exit) {
		return exit.ExitCode()
	}
	return -1
}

// Client owns one operation-scoped transfer workspace and generated backend
// configuration. Call Close after the Provider reaches a terminal result.
type Client struct {
	target     nodeproto.ObjectRepositoryTarget
	username   string
	work       string
	run        func(context.Context, string, []string, []string, io.Reader, io.Writer) error
	config     string
	remoteRoot string
	sshCommand string
}

// New creates a protected operation workspace. local_mount is intentionally
// handled by the Native StorageLocation implementation, not by subprocesses.
func New(ctx context.Context, root string, operationID domain.OperationID, target nodeproto.ObjectRepositoryTarget,
	credential *nodeproto.ObjectRepositoryCredential) (*Client, error) {
	if ctx == nil || !filepath.IsAbs(root) || filepath.Clean(root) != root || root == "/" ||
		operationID == "" || target.Spec.Driver == domain.ObjectEndpointLocalMount ||
		!validCredential(target.CredentialKind, credential) {
		return nil, fmt.Errorf("Object Repository client input is invalid")
	}
	if err := ensureDirectory(root); err != nil {
		return nil, err
	}
	work, err := os.MkdirTemp(root, string(operationID)+"-")
	if err != nil {
		return nil, fmt.Errorf("create Object Repository workspace: %w", err)
	}
	if err := os.Chmod(work, 0o700); err != nil {
		_ = os.RemoveAll(work)
		return nil, err
	}
	client := &Client{target: target, work: work, run: runCommand}
	prepareContext, cancelPrepare := context.WithTimeout(ctx, credentialPreparationTimeout)
	defer cancelPrepare()
	if err := client.prepare(prepareContext, credential); err != nil {
		_ = client.Close()
		return nil, err
	}
	return client, nil
}

func validCredential(kind domain.ObjectEndpointCredentialKind,
	credential *nodeproto.ObjectRepositoryCredential) bool {
	if kind == domain.ObjectEndpointCredentialNone {
		return credential == nil
	}
	if credential == nil || credential.Kind != kind {
		return false
	}
	noLines := func(value string, maximum int) bool {
		return value != "" && len(value) <= maximum && !strings.ContainsAny(value, "\x00\r\n")
	}
	switch kind {
	case domain.ObjectEndpointCredentialUsernamePassword:
		return noLines(credential.Username, 256) && noLines(credential.Password, 4096) &&
			credential.PrivateKey == "" && credential.AccessKeyID == "" &&
			credential.SecretAccessKey == "" && credential.SessionToken == ""
	case domain.ObjectEndpointCredentialSSHPrivateKey:
		return noLines(credential.Username, 64) && credential.PrivateKey != "" &&
			len(credential.PrivateKey) <= 64<<10 && !strings.ContainsRune(credential.PrivateKey, 0) &&
			credential.Password == "" && credential.AccessKeyID == "" &&
			credential.SecretAccessKey == "" && credential.SessionToken == ""
	case domain.ObjectEndpointCredentialS3AccessKey:
		return noLines(credential.AccessKeyID, 1024) && noLines(credential.SecretAccessKey, 4096) &&
			len(credential.SessionToken) <= 16<<10 && !strings.ContainsAny(credential.SessionToken, "\x00\r\n") &&
			credential.Username == "" && credential.Password == "" && credential.PrivateKey == ""
	default:
		return false
	}
}

func (client *Client) prepare(ctx context.Context, credential *nodeproto.ObjectRepositoryCredential) error {
	if err := hostexec.Check(rcloneExecutable); err != nil {
		return err
	}
	if client.target.Spec.Driver == domain.ObjectEndpointRsyncSSH {
		for _, executable := range []string{rsyncExecutable, sshExecutable} {
			if err := hostexec.Check(executable); err != nil {
				return err
			}
		}
		return client.prepareRsync(credential)
	}
	config, remoteRoot, err := client.rcloneConfig(ctx, credential)
	if err != nil {
		return err
	}
	client.config = filepath.Join(client.work, "rclone.conf")
	client.remoteRoot = remoteRoot
	return writeProtected(client.config, []byte(config))
}

func (client *Client) rcloneConfig(ctx context.Context, credential *nodeproto.ObjectRepositoryCredential) (string, string, error) {
	spec := client.target.Spec
	var values []string
	var remoteRoot string
	ca := func(value string) (string, error) {
		if value == "" || len(value) > 64<<10 {
			return "", fmt.Errorf("Object Repository CA is invalid")
		}
		file := filepath.Join(client.work, "ca.pem")
		if err := writeProtected(file, []byte(value)); err != nil {
			return "", err
		}
		return file, nil
	}
	switch spec.Driver {
	case domain.ObjectEndpointWebDAV:
		if spec.WebDAV == nil || credential == nil {
			return "", "", fmt.Errorf("WebDAV Repository is invalid")
		}
		certificate, err := ca(spec.WebDAV.CAPEM)
		if err != nil {
			return "", "", err
		}
		password, err := client.obscure(ctx, credential.Password)
		if err != nil {
			return "", "", err
		}
		values = []string{"type = webdav", "url = " + httpsURL(spec.WebDAV.Host, spec.WebDAV.Port, spec.WebDAV.Root),
			"vendor = other", "user = " + credential.Username, "pass = " + password,
			"override.ca_cert = " + certificate}
	case domain.ObjectEndpointSFTP:
		if spec.SFTP == nil || credential == nil {
			return "", "", fmt.Errorf("SFTP Repository is invalid")
		}
		keyFile := filepath.Join(client.work, "identity")
		knownHosts := filepath.Join(client.work, "known_hosts")
		if err := writeProtected(keyFile, []byte(credential.PrivateKey)); err != nil {
			return "", "", err
		}
		if err := writeProtected(knownHosts, []byte(knownHostLine(spec.SFTP.Host,
			spec.SFTP.Port, spec.SFTP.HostKey))); err != nil {
			return "", "", err
		}
		values = []string{"type = sftp", "host = " + spec.SFTP.Host,
			"port = " + strconv.Itoa(int(spec.SFTP.Port)), "user = " + credential.Username,
			"key_file = " + keyFile, "known_hosts_file = " + knownHosts, "key_use_agent = false",
			"shell_type = none", "disable_hashcheck = true"}
		remoteRoot = spec.SFTP.Root
	case domain.ObjectEndpointFTPS:
		if spec.FTPS == nil || credential == nil {
			return "", "", fmt.Errorf("FTPS Repository is invalid")
		}
		certificate, err := ca(spec.FTPS.CAPEM)
		if err != nil {
			return "", "", err
		}
		password, err := client.obscure(ctx, credential.Password)
		if err != nil {
			return "", "", err
		}
		values = []string{"type = ftp", "host = " + spec.FTPS.Host,
			"port = " + strconv.Itoa(int(spec.FTPS.Port)), "user = " + credential.Username,
			"pass = " + password, "override.ca_cert = " + certificate}
		if spec.FTPS.TLSMode == domain.FTPSTLSImplicit {
			values = append(values, "tls = true")
		} else {
			values = append(values, "explicit_tls = true")
		}
		remoteRoot = spec.FTPS.Root
	case domain.ObjectEndpointS3:
		if spec.S3 == nil || credential == nil {
			return "", "", fmt.Errorf("S3 Repository is invalid")
		}
		certificate, err := ca(spec.S3.CAPEM)
		if err != nil {
			return "", "", err
		}
		// S3 signs with the literal key; unlike FTP/WebDAV pass, this
		// rclone option does not decode an obscured password.
		values = []string{"type = s3", "provider = Other", "env_auth = false",
			"endpoint = " + httpsURL(spec.S3.Host, spec.S3.Port, ""), "region = " + spec.S3.Region,
			"access_key_id = " + credential.AccessKeyID, "secret_access_key = " + credential.SecretAccessKey,
			"force_path_style = " + strconv.FormatBool(spec.S3.PathStyle), "override.ca_cert = " + certificate}
		if credential.SessionToken != "" {
			values = append(values, "session_token = "+credential.SessionToken)
		}
		remoteRoot = path.Join(spec.S3.Bucket, spec.S3.Prefix)
	default:
		return "", "", fmt.Errorf("Object Repository driver is unsupported")
	}
	return "[repository]\n" + strings.Join(values, "\n") + "\n", remoteRoot, nil
}

func (client *Client) prepareRsync(credential *nodeproto.ObjectRepositoryCredential) error {
	spec := client.target.Spec.RsyncSSH
	if spec == nil || credential == nil {
		return fmt.Errorf("rsync-over-SSH Repository is invalid")
	}
	identity := filepath.Join(client.work, "identity")
	knownHosts := filepath.Join(client.work, "known_hosts")
	if err := writeProtected(identity, []byte(credential.PrivateKey)); err != nil {
		return err
	}
	if err := writeProtected(knownHosts, []byte(knownHostLine(spec.Host, spec.Port, spec.HostKey))); err != nil {
		return err
	}
	client.remoteRoot = spec.Root
	client.username = credential.Username
	client.sshCommand = strings.Join([]string{sshExecutable, "-F", "/dev/null", "-oBatchMode=yes",
		"-oConnectTimeout=" + strconv.Itoa(int(client.target.Spec.Policy.ConnectTimeoutSeconds)),
		"-oIdentitiesOnly=yes", "-oStrictHostKeyChecking=yes", "-oUserKnownHostsFile=" + knownHosts,
		"-i", identity, "-p", strconv.Itoa(int(spec.Port))}, " ")
	client.config = filepath.Join(client.work, "rclone.conf")
	config := strings.Join([]string{"[repository]", "type = sftp", "host = " + spec.Host,
		"port = " + strconv.Itoa(int(spec.Port)), "user = " + credential.Username,
		"key_file = " + identity, "known_hosts_file = " + knownHosts, "key_use_agent = false",
		"shell_type = none", "disable_hashcheck = true", ""}, "\n")
	return writeProtected(client.config, []byte(config))
}

func (client *Client) obscure(ctx context.Context, secret string) (string, error) {
	var output bytes.Buffer
	if err := client.run(ctx, rcloneExecutable, []string{"obscure", "-"},
		commandEnvironment(), strings.NewReader(secret+"\n"), &output); err != nil {
		return "", fmt.Errorf("prepare Object Repository credential: %w", err)
	}
	value := strings.TrimSpace(output.String())
	if value == "" || strings.ContainsAny(value, "\x00\r\n") {
		return "", fmt.Errorf("prepare Object Repository credential")
	}
	return value, nil
}

// Put uploads one already-digested immutable file and reads it back before
// reporting success. Existing mismatched objects are never accepted.
func (client *Client) Put(ctx context.Context, key, source, digest string, size domain.Bytes) error {
	if err := client.validateObject(key, digest, size); err != nil {
		return err
	}
	if err := verifyFile(ctx, source, digest, size); err != nil {
		return fmt.Errorf("verify upload source: %w", err)
	}
	health, err := client.Verify(ctx, key, digest, size)
	if err != nil {
		return err
	}
	switch health {
	case domain.BackupHealthHealthy:
		return nil
	case domain.BackupHealthCorrupt:
		return ErrCorrupt
	case domain.BackupHealthMissing:
	default:
		return fmt.Errorf("Object Repository returned an invalid health state")
	}
	if err := client.copy(ctx, source, client.remote(key), true, 0); err != nil {
		return err
	}
	health, err = client.Verify(ctx, key, digest, size)
	if err != nil {
		return err
	}
	if health != domain.BackupHealthHealthy {
		return ErrCorrupt
	}
	return nil
}

// Fetch downloads and verifies one immutable object before installing it at a
// new operation-owned local path.
func (client *Client) Fetch(ctx context.Context, key, destination, digest string, size domain.Bytes) error {
	if err := client.validateObject(key, digest, size); err != nil {
		return err
	}
	temporary := filepath.Join(client.work, "download-"+objectToken(key))
	_ = os.Remove(temporary)
	if err := client.download(ctx, key, temporary, size); err != nil {
		return err
	}
	defer os.Remove(temporary)
	if err := verifyFile(ctx, temporary, digest, size); err != nil {
		return err
	}
	return installFile(ctx, temporary, destination)
}

// FetchBounded downloads an object whose checksum is known but whose encoded
// length is carried inside the object itself (for example, a small backup
// manifest). The caller still supplies a strict upper bound.
func (client *Client) FetchBounded(ctx context.Context, key, destination, digest string,
	maximum domain.Bytes) (domain.Bytes, error) {
	if !domain.ValidObjectKey(key) || !validDigest(digest) || maximum == 0 ||
		maximum > client.target.Spec.Policy.MaxObjectBytes {
		return 0, fmt.Errorf("Object Repository manifest is invalid")
	}
	temporary := filepath.Join(client.work, "download-"+objectToken(key))
	_ = os.Remove(temporary)
	if err := client.download(ctx, key, temporary, maximum); err != nil {
		return 0, err
	}
	defer os.Remove(temporary)
	size, err := verifyBoundedFile(ctx, temporary, digest, maximum)
	if err != nil {
		return 0, err
	}
	if err := installFile(ctx, temporary, destination); err != nil {
		return 0, err
	}
	return size, nil
}

// Verify returns a repository fact. Transport/authentication failures remain
// errors; only a proven missing object becomes BackupHealthMissing.
func (client *Client) Verify(ctx context.Context, key, digest string,
	size domain.Bytes) (domain.BackupHealth, error) {
	if err := client.validateObject(key, digest, size); err != nil {
		return "", err
	}
	temporary := filepath.Join(client.work, "verify-"+objectToken(key))
	_ = os.Remove(temporary)
	defer os.Remove(temporary)
	err := client.download(ctx, key, temporary, size)
	if err == nil {
		err = verifyFile(ctx, temporary, digest, size)
	}
	switch {
	case err == nil:
		return domain.BackupHealthHealthy, nil
	case errors.Is(err, ErrNotFound):
		return domain.BackupHealthMissing, nil
	case errors.Is(err, ErrCorrupt):
		return domain.BackupHealthCorrupt, nil
	default:
		return "", err
	}
}

// Delete removes one exact object. Absence is idempotent success.
func (client *Client) Delete(ctx context.Context, key string) error {
	if !domain.ValidObjectKey(key) {
		return fmt.Errorf("Object Repository key is invalid")
	}
	err := client.run(ctx, rcloneExecutable,
		append(client.rcloneArguments(), "deletefile", client.repositoryRemote(key)),
		commandEnvironment(), nil, nil)
	if errors.Is(mapMissing(err), ErrNotFound) {
		return nil
	}
	return err
}

func (client *Client) download(ctx context.Context, key, destination string, maximum domain.Bytes) error {
	if client.target.Spec.Driver == domain.ObjectEndpointRsyncSSH {
		var output bytes.Buffer
		err := client.run(ctx, rcloneExecutable,
			append(client.rcloneArguments(), "lsjson", "--stat", client.repositoryRemote(key)), commandEnvironment(), nil, &output)
		if err != nil {
			return mapMissing(err)
		}
		var stat struct {
			Size  *int64
			IsDir bool
		}
		if err := json.Unmarshal(output.Bytes(), &stat); err != nil || stat.Size == nil || *stat.Size < 0 && !stat.IsDir {
			return fmt.Errorf("invalid rsync repository stat for %q", key)
		}
		if stat.IsDir || *stat.Size <= 0 || uint64(*stat.Size) > uint64(maximum) {
			return ErrCorrupt
		}
		// Only the SFTP stat proves absence. rsync exit codes 3 and 4 are transport errors.
		return client.copy(ctx, client.remote(key), destination, false, maximum)
	}
	return mapMissing(client.copy(ctx, client.remote(key), destination, false, maximum))
}

func (client *Client) copy(ctx context.Context, source, destination string,
	immutableDestination bool, maximum domain.Bytes) error {
	if client.target.Spec.Driver == domain.ObjectEndpointRsyncSSH {
		arguments := []string{"--archive", "--partial", "--protect-args", "--no-owner", "--no-group",
			"--no-links", "--chmod=F600,D700",
			"--timeout=" + strconv.Itoa(int(client.target.Spec.Policy.IOTimeoutSeconds)), "-e", client.sshCommand}
		if immutableDestination {
			arguments = append(arguments, "--ignore-existing", "--partial-dir=.virtoka-partial")
		}
		if maximum != 0 {
			arguments = append(arguments, "--max-size="+strconv.FormatUint(uint64(maximum), 10))
		}
		if limit := client.target.Spec.Policy.BandwidthLimitBPS; limit != 0 {
			arguments = append(arguments, "--bwlimit="+strconv.FormatUint(uint64(limit)/1024, 10))
		}
		arguments = append(arguments, source, destination)
		return client.run(ctx, rsyncExecutable, arguments, commandEnvironment(), nil, nil)
	}
	arguments := append(client.rcloneArguments(), "copyto")
	if immutableDestination {
		arguments = append(arguments, "--immutable")
	}
	if maximum != 0 {
		arguments = append(arguments, "--max-size", strconv.FormatUint(uint64(maximum), 10)+"b")
	}
	arguments = append(arguments, source, destination)
	return client.run(ctx, rcloneExecutable, arguments, commandEnvironment(), nil, nil)
}

func (client *Client) remote(key string) string {
	if client.target.Spec.Driver == domain.ObjectEndpointRsyncSSH {
		spec := client.target.Spec.RsyncSSH
		return client.username + "@" + sshRemoteHost(spec.Host) + ":" + path.Join(client.remoteRoot, key)
	}
	return client.repositoryRemote(key)
}

func (client *Client) repositoryRemote(key string) string {
	rooted := path.Join(client.remoteRoot, key)
	if strings.HasPrefix(client.remoteRoot, "/") && !strings.HasPrefix(rooted, "/") {
		rooted = "/" + rooted
	}
	return "repository:" + rooted
}

func (client *Client) rcloneArguments() []string {
	policy := client.target.Spec.Policy
	arguments := []string{"--config", client.config, "--cache-dir", client.work,
		"--contimeout", (time.Duration(policy.ConnectTimeoutSeconds) * time.Second).String(),
		"--timeout", (time.Duration(policy.IOTimeoutSeconds) * time.Second).String(),
		"--transfers", "1", "--checkers", "1", "--retries", "3", "--low-level-retries", "10",
		"--stats", "0", "--log-level", "ERROR"}
	if policy.BandwidthLimitBPS != 0 {
		arguments = append(arguments, "--bwlimit", strconv.FormatUint(uint64(policy.BandwidthLimitBPS), 10)+"b")
	}
	return arguments
}

func (client *Client) validateObject(key, digest string, size domain.Bytes) error {
	if !domain.ValidObjectKey(key) || size == 0 || size > client.target.Spec.Policy.MaxObjectBytes ||
		!validDigest(digest) {
		return fmt.Errorf("Object Repository manifest is invalid")
	}
	return nil
}

// Close removes the operation-scoped workspace, including protected credentials.
func (client *Client) Close() error {
	if client == nil {
		return nil
	}
	client.username = ""
	if client.work == "" {
		return nil
	}
	work := client.work
	client.work = ""
	return os.RemoveAll(work)
}

func verifyFile(ctx context.Context, filePath, digest string, size domain.Bytes) error {
	actual, err := verifyBoundedFile(ctx, filePath, digest, size)
	if err != nil {
		return err
	}
	if actual != size {
		return ErrCorrupt
	}
	return nil
}

func verifyBoundedFile(ctx context.Context, filePath, digest string,
	maximum domain.Bytes) (domain.Bytes, error) {
	file, err := os.OpenFile(filePath, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return 0, ErrCorrupt
		}
		return 0, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || uint64(info.Size()) > uint64(maximum) {
		return 0, ErrCorrupt
	}
	actual, err := transferfile.Digest(ctx, file)
	if err != nil {
		return 0, err
	}
	if actual != digest {
		return 0, ErrCorrupt
	}
	return domain.Bytes(info.Size()), nil
}

func installFile(ctx context.Context, source, destination string) error {
	input, err := os.OpenFile(source, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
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
		return err
	}
	if err := output.Sync(); err != nil {
		return err
	}
	if err := output.Close(); err != nil {
		return err
	}
	installed = true
	return nil
}

func mapMissing(err error) error {
	if err == nil {
		return nil
	}
	var failure interface{ ExitCode() int }
	if errors.As(err, &failure) && (failure.ExitCode() == 3 || failure.ExitCode() == 4) {
		return ErrNotFound
	}
	return err
}

func ensureDirectory(directory string) error {
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(directory)
	stat, ok := infoSyscall(info)
	if err != nil || !ok || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 ||
		stat.Uid != 0 || info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("Object Repository workspace is not protected")
	}
	return nil
}

func writeProtected(filePath string, value []byte) error {
	file, err := os.OpenFile(filePath,
		os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	written := false
	defer func() {
		_ = file.Close()
		if !written {
			_ = os.Remove(filePath)
		}
	}()
	if _, err := file.Write(value); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	written = true
	return nil
}

func validDigest(value string) bool {
	if len(value) != len("sha256:")+sha256.Size*2 || !strings.HasPrefix(value, "sha256:") {
		return false
	}
	_, err := hex.DecodeString(strings.TrimPrefix(value, "sha256:"))
	return err == nil
}

func objectToken(key string) string {
	digest := sha256.Sum256([]byte(key))
	return hex.EncodeToString(digest[:16])
}

func httpsURL(host string, port uint16, root string) string {
	return "https://" + net.JoinHostPort(host, strconv.Itoa(int(port))) + root
}

func sshRemoteHost(host string) string {
	if strings.ContainsRune(host, ':') {
		return "[" + host + "]"
	}
	return host
}

func knownHostLine(host string, port uint16, key string) string {
	name := host
	if port != 22 {
		name = "[" + host + "]:" + strconv.Itoa(int(port))
	}
	return name + " " + strings.TrimSpace(key) + "\n"
}

func commandEnvironment() []string {
	return []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C.UTF-8", "LC_ALL=C.UTF-8"}
}

func infoSyscall(info os.FileInfo) (*syscall.Stat_t, bool) {
	if info == nil {
		return nil, false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return stat, ok
}
