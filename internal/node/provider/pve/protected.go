package pve

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/hostexec"
)

const maximumProtectedPayload = 16 << 10

// ProtectedSecretKind is the complete allowlist of PVE handlers that may
// receive a secret outside argv and environment.
type ProtectedSecretKind string

const (
	ProtectedQEMUGuestPassword    ProtectedSecretKind = "qemu_guest_password"
	ProtectedLXCGuestPassword     ProtectedSecretKind = "lxc_guest_password"
	ProtectedLXCInitialCredential ProtectedSecretKind = "lxc_initial_credential"
)

// ProtectedCapabilities are derived from the local PVE handlers and tools.
type ProtectedCapabilities struct {
	QEMUGuestPassword    bool `json:"qemu_guest_password"`
	LXCGuestPassword     bool `json:"lxc_guest_password"`
	Initialization       bool `json:"initialization"`
	LXCInitialCredential bool `json:"lxc_initial_credential"`
}

// ProtectedRequest contains only the non-secret selector and optimistic
// revision for one allowlisted local PVE API handler.
type ProtectedRequest struct {
	Kind     ProtectedSecretKind `json:"kind"`
	Node     string              `json:"node"`
	VMID     uint32              `json:"vmid"`
	Username string              `json:"username,omitempty"`
	Crypted  bool                `json:"crypted,omitempty"`
	Digest   string              `json:"digest,omitempty"`
}

// ProtectedRunner is deliberately separate from pvesh. Implementations must
// pass secret bytes over an inherited descriptor, never argv or environment.
type ProtectedRunner interface {
	ProbeProtected(context.Context, string) (ProtectedCapabilities, error)
	ApplyProtected(context.Context, ProtectedRequest, []byte) error
}

func (request ProtectedRequest) validate(secret []byte) error {
	if !validPVEName(request.Node) || request.VMID < 100 || request.VMID > 999_999_999 ||
		len(secret) < 5 || len(secret) > 1024 || !utf8.Valid(secret) || bytes.IndexByte(secret, 0) >= 0 {
		return fmt.Errorf("protected PVE request is invalid")
	}
	switch request.Kind {
	case ProtectedQEMUGuestPassword:
		if len(request.Username) == 0 || len(request.Username) > 128 ||
			strings.IndexFunc(request.Username, func(character rune) bool {
				return character < 0x21 || character == 0x7f
			}) >= 0 {
			return fmt.Errorf("protected guest password request is invalid")
		}
		if request.Digest != "" {
			return fmt.Errorf("protected guest password request is invalid")
		}
	case ProtectedLXCGuestPassword, ProtectedLXCInitialCredential:
		if !domain.ValidLinuxUsername(request.Username) || request.Crypted || bytes.ContainsAny(secret, "\r\n") {
			return fmt.Errorf("protected LXC password request is invalid")
		}
		if request.Kind == ProtectedLXCInitialCredential {
			if request.Username != "root" || !pveDigestPattern.MatchString(request.Digest) {
				return fmt.Errorf("protected LXC initial credential request is invalid")
			}
		} else if request.Digest != "" {
			return fmt.Errorf("protected LXC password request is invalid")
		}
	default:
		return fmt.Errorf("protected PVE request kind is invalid")
	}
	return nil
}

// ProbeProtected resolves the exact local handlers and required secret fields.
func (runner OSRunner) ProbeProtected(ctx context.Context, node string) (ProtectedCapabilities, error) {
	if !validPVEName(node) {
		return ProtectedCapabilities{}, fmt.Errorf("protected PVE probe node is invalid")
	}
	payload, err := json.Marshal(struct {
		Kind string `json:"kind"`
		Node string `json:"node"`
	}{Kind: "probe", Node: node})
	if err != nil {
		return ProtectedCapabilities{}, err
	}
	defer clear(payload)
	raw, err := runner.runProtected(ctx, payload)
	if err != nil {
		return ProtectedCapabilities{}, err
	}
	var capabilities ProtectedCapabilities
	if err := json.Unmarshal(raw, &capabilities); err != nil {
		return ProtectedCapabilities{}, fmt.Errorf("protected PVE probe response is invalid")
	}
	return capabilities, nil
}

// ApplyProtected sends the secret only through descriptor 3 to the embedded,
// fixed Perl adapter. The child command line and environment contain no
// request data.
func (runner OSRunner) ApplyProtected(ctx context.Context, request ProtectedRequest, secret []byte) error {
	if err := request.validate(secret); err != nil {
		return err
	}
	payload, err := json.Marshal(struct {
		ProtectedRequest
		Secret string `json:"secret"`
	}{ProtectedRequest: request, Secret: string(secret)})
	if err != nil {
		return fmt.Errorf("encode protected PVE request")
	}
	defer clear(payload)
	raw, err := runner.runProtected(ctx, payload)
	if err != nil {
		return err
	}
	var response struct {
		Accepted bool `json:"accepted"`
	}
	if json.Unmarshal(raw, &response) != nil || !response.Accepted {
		return fmt.Errorf("protected PVE response is invalid")
	}
	return nil
}

func (runner OSRunner) runProtected(ctx context.Context, payload []byte) ([]byte, error) {
	return runner.runProtectedProgram(ctx, payload, pveProtectedAdapter, maximumProtectedPayload, maximumOutput)
}

func (runner OSRunner) runProtectedProgram(ctx context.Context, payload []byte, program string, inputLimit, outputLimit int) ([]byte, error) {
	if len(payload) == 0 || len(payload) > inputLimit {
		return nil, fmt.Errorf("protected PVE payload is invalid")
	}
	path := runner.protectedPath
	if path == "" {
		path = perlPath
		if err := hostexec.Check(path); err != nil {
			return nil, err
		}
	}
	arguments := slices.Clone(runner.protectedArgs)
	if arguments == nil {
		arguments = []string{"-"}
	}
	script := runner.protectedScript
	if script == "" {
		script = program
	}
	secretReader, secretWriter, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("open protected PVE descriptor")
	}
	command := exec.CommandContext(ctx, path, arguments...)
	command.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C.UTF-8", "LC_ALL=C.UTF-8"}
	command.Stdin = strings.NewReader(script)
	command.ExtraFiles = []*os.File{secretReader}
	stdout := &boundedBuffer{maximum: outputLimit}
	stderr := &boundedBuffer{maximum: maximumDiagnostic}
	command.Stdout = stdout
	command.Stderr = stderr
	command.WaitDelay = pveProcessWaitDelay
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error {
		if command.Process == nil {
			return os.ErrProcessDone
		}
		return syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
	}
	if err := command.Start(); err != nil {
		_ = secretReader.Close()
		_ = secretWriter.Close()
		return nil, fmt.Errorf("start protected PVE adapter")
	}
	// The child owns its duplicated descriptor after Start. Keeping the parent
	// read end open would prevent a cancelled child from unblocking a writer.
	if err := secretReader.Close(); err != nil {
		_ = secretWriter.Close()
		_ = command.Process.Kill()
		_ = command.Wait()
		return nil, fmt.Errorf("close protected PVE descriptor")
	}
	writeErr := writeAllAndClose(secretWriter, payload)
	waitErr := command.Wait()
	if writeErr != nil {
		return nil, fmt.Errorf("write protected PVE request")
	}
	if waitErr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// Adapter and PVE errors may contain the submitted secret. Neither stderr
		// nor the original error crosses this boundary.
		return nil, fmt.Errorf("protected PVE request failed")
	}
	if stdout.overflow {
		return nil, fmt.Errorf("protected PVE response exceeds %d bytes", outputLimit)
	}
	return bytes.Clone(stdout.Bytes()), nil
}

func writeAllAndClose(writer *os.File, payload []byte) error {
	_, err := io.Copy(writer, bytes.NewReader(payload))
	closeErr := writer.Close()
	if err != nil {
		return err
	}
	return closeErr
}

// The program itself arrives on stdin; request JSON arrives only on fd 3.
// Method and path are selected here and cannot be supplied by the caller.
const pveProtectedAdapter = `use strict;
use warnings;
use JSON qw(decode_json encode_json);
use POSIX ();
use PVE::API2;
use PVE::INotify;
use PVE::LXC;
use PVE::LXC::Config;
use PVE::LXC::Setup;
use PVE::ProcFSTools;
use PVE::RPCEnvironment;
use PVE::Storage;
use PVE::Tools qw(CLONE_NEWNS);

$0 = 'virtoka-node-pve-secret-adapter';
open(my $input, '<&=3') or die "protected input unavailable\n";
my $raw = do { local $/; <$input> };
die "protected input invalid\n" if !defined($raw) || length($raw) == 0 || length($raw) > 16384;
close($input) or die "protected input close failed\n";
my $request = decode_json($raw);
$raw = undef;
die "protected input invalid\n" if ref($request) ne 'HASH';
my $kind = $request->{kind} // '';
my $node = $request->{node} // '';
die "protected node invalid\n" if $node !~ m/^[A-Za-z0-9][A-Za-z0-9.-]{0,62}$/;
die "protected node is not local\n" if PVE::INotify::nodename() ne $node;
PVE::RPCEnvironment->setup_default_cli_env();

sub has_property {
    my ($schema, $name) = @_;
    return 0 if ref($schema) ne 'HASH';
    return 1 if ref($schema->{properties}) eq 'HASH' && exists($schema->{properties}->{$name});
    for my $branch_name ('allOf', 'oneOf') {
        next if ref($schema->{$branch_name}) ne 'ARRAY';
        for my $branch (@{$schema->{$branch_name}}) {
            return 1 if has_property($branch, $name);
        }
    }
    return 0;
}

sub handler_for {
    my ($method, $path, @required) = @_;
    my $uri = {};
    my ($handler, $info) = PVE::API2->find_handler($method, $path, $uri);
    return if !$handler || !$info || !$info->{protected};
    for my $field (@required) {
        return if !has_property($info->{parameters}, $field);
    }
    return ($handler, $info, $uri);
}

sub trusted_executable {
    my ($path) = @_;
    my @metadata = stat($path);
    return scalar(@metadata) && -f $path && -x $path && $metadata[4] == 0 && ($metadata[2] & 0022) == 0;
}

sub lxc_initial_credential_available {
    return PVE::LXC->can('mount_all') && PVE::LXC->can('umount_all') &&
        PVE::LXC->can('check_running') && PVE::LXC::Config->can('lock_config') &&
        PVE::LXC::Setup->can('set_user_password') && PVE::ProcFSTools->can('is_mounted') &&
        PVE::Tools->can('unshare') && trusted_executable('/usr/bin/mount');
}

if ($kind eq 'probe') {
    die "protected probe fields invalid\n" if scalar(keys %$request) != 2;
    my @guest = handler_for('POST', "/nodes/$node/qemu/100/agent/set-user-password", 'node', 'vmid', 'username', 'password');
    my $initialization = eval { require PVE::QemuConfig; require PVE::QemuServer::Drive; require PVE::Storage; 1 };
    print encode_json({
        qemu_guest_password => scalar(@guest) ? JSON::true : JSON::false,
        lxc_guest_password => trusted_executable('/usr/sbin/pct') ? JSON::true : JSON::false,
        initialization => $initialization && trusted_executable('/usr/bin/qemu-img') ? JSON::true : JSON::false,
        lxc_initial_credential => lxc_initial_credential_available() ? JSON::true : JSON::false,
    });
    exit 0;
}

my %allowed = map { $_ => 1 } qw(kind node vmid username crypted digest secret);
die "protected fields invalid\n" if grep { !$allowed{$_} } keys %$request;
my $vmid = $request->{vmid};
my $secret = $request->{secret};
die "protected VMID invalid\n" if !defined($vmid) || $vmid !~ m/^[0-9]+$/ || $vmid < 100 || $vmid > 999999999;
die "protected secret invalid\n" if !defined($secret) || length($secret) < 5 || length($secret) > 1024 || index($secret, "\0") >= 0;

my ($handler, $info, $uri, $param);
if ($kind eq 'qemu_guest_password') {
    die "protected fields invalid\n" if scalar(keys %$request) < 5 || scalar(keys %$request) > 6;
    my $username = $request->{username} // '';
    die "protected username invalid\n" if $username !~ m/^[^\x00-\x20\x7f]{1,128}$/;
    ($handler, $info, $uri) = handler_for('POST', "/nodes/$node/qemu/$vmid/agent/set-user-password", 'node', 'vmid', 'username', 'password');
    $param = { node => $node, vmid => $vmid, username => $username, password => $secret, crypted => $request->{crypted} ? 1 : 0 };
} elsif ($kind eq 'lxc_initial_credential') {
    die "protected fields invalid\n" if scalar(keys %$request) < 6 || scalar(keys %$request) > 7 || $request->{crypted};
    my $username = $request->{username} // '';
    my $digest = $request->{digest} // '';
    die "protected username invalid\n" if $username ne 'root';
    die "protected digest invalid\n" if $digest !~ m/^[a-f0-9]{40,64}$/;
    die "protected secret invalid\n" if $secret =~ m/[\r\n]/;
    die "protected LXC setup unavailable\n" if !lxc_initial_credential_available();
    # PVE storage helpers may print progress. Reserve the reply descriptor for JSON.
    open(my $reply, '>&', STDOUT) or die "protected LXC output unavailable\n";
    open(STDOUT, '>&', STDERR) or die "protected LXC output unavailable\n";
    # Reuse PVE's guest setup for the stopped clone. Keep its mounts local to
    # this process so cancellation cannot leave a host-visible mount behind.
    PVE::LXC::Config->lock_config($vmid, sub {
        my $conf = PVE::LXC::Config->load_config($vmid);
        die "protected LXC config changed\n" if $conf->{digest} ne $digest || $conf->{template} ||
            ($conf->{ostype} // '') eq 'unmanaged' || PVE::LXC::check_running($vmid);
        PVE::LXC::Config->check_lock($conf);
        die "protected LXC root filesystem is mounted\n"
            if PVE::ProcFSTools::is_mounted("/var/lib/lxc/$vmid/rootfs");
        PVE::Tools::unshare(CLONE_NEWNS) or die "protected LXC mount namespace failed\n";
        PVE::Tools::run_command(['/usr/bin/mount', '--make-rprivate', '/']);
        my $storage = PVE::Storage::config();
        my $rootdir = PVE::LXC::mount_all($vmid, $storage, $conf);
        my $updated = eval {
            PVE::LXC::Setup->new($conf, $rootdir)->set_user_password('root', $secret);
            1;
        };
        my $unmounted = PVE::LXC::umount_all($vmid, $storage, $conf, 1);
        die "protected LXC password initialization failed\n" if !$updated || !$unmounted;
    });
    $secret = undef;
    $request->{secret} = undef;
    print {$reply} encode_json({ accepted => JSON::true });
    exit 0;
} elsif ($kind eq 'lxc_guest_password') {
    die "protected fields invalid\n" if scalar(keys %$request) < 5 || scalar(keys %$request) > 6 || $request->{crypted};
    my $username = $request->{username} // '';
    die "protected username invalid\n" if $username !~ m/^[a-z_][a-z0-9_-]{0,31}$/;
    die "protected secret invalid\n" if $secret =~ m/[\r\n]/ || !trusted_executable('/usr/sbin/pct');
    pipe(my $child_input, my $parent_input) or die "protected LXC pipe unavailable\n";
    my $pid = fork();
    die "protected LXC fork failed\n" if !defined($pid);
    if ($pid == 0) {
        close($parent_input);
        open(STDIN, '<&', $child_input) or POSIX::_exit(126);
        close($child_input);
        open(STDOUT, '>', '/dev/null') or POSIX::_exit(126);
        open(STDERR, '>&', STDOUT) or POSIX::_exit(126);
        exec { '/usr/sbin/pct' } '/usr/sbin/pct', 'exec', "$vmid", '--', '/usr/sbin/chpasswd';
        POSIX::_exit(127);
    }
    close($child_input);
    my $line = "$username:$secret\n";
    $secret = undef;
    $request->{secret} = undef;
    local $SIG{PIPE} = 'IGNORE';
    my $written = print {$parent_input} $line;
    $line = undef;
    my $closed = close($parent_input);
    my $waited = waitpid($pid, 0);
    die "protected LXC password failed\n" if !$written || !$closed || $waited != $pid || $? != 0;
    print encode_json({ accepted => JSON::true });
    exit 0;
} else {
    die "protected kind invalid\n";
}
die "protected handler unavailable\n" if !$handler || !$info;
for my $field (keys %$uri) {
    die "protected path mismatch\n" if !exists($param->{$field}) || "$param->{$field}" ne "$uri->{$field}";
}
$handler->handle($info, $param, 1);
$secret = undef;
$request->{secret} = undef;
print encode_json({ accepted => JSON::true });
`
