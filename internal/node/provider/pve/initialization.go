package pve

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/guestinit"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/kdomanski/iso9660"
)

// InitializationRunner accesses only the marked initialization disk attached to
// the local VM. The caller cannot supply a storage path or arbitrary volume.
type InitializationRunner interface {
	ReadInitialization(context.Context, string, uint32, string) ([]byte, error)
	WriteInitialization(context.Context, string, uint32, string, []byte) error
}

const initializationDisk = "scsi30"

func newInitializationDisk(storage string) string {
	return storage + ":0.00390625,format=raw,ro=1,serial=virtoka-init,backup=1"
}

func isInitializationDisk(value string) bool {
	_, options, ok := strings.Cut(value, ",")
	return ok && strings.Contains(","+options+",", ",serial=virtoka-init,") &&
		strings.Contains(","+options+",", ",ro=1,")
}

func (driver *Driver) initializationRunner(config guestConfigView) (InitializationRunner, bool) {
	value, exists := config.stringField(initializationDisk)
	runner, ok := driver.runner.(InitializationRunner)
	return runner, ok && exists && isInitializationDisk(value)
}

func (driver *Driver) initializeGuest(ctx context.Context, operation nodeproto.OperationMeta,
	target nodeproto.ServerTarget, config guestConfigView, name string, nics []nodeproto.PVEProvisionNIC,
	initialization domain.GuestInitialization, access *domain.GuestSSHAccess, credential *nodeproto.InitialCredential, timezone string) error {
	runner, ok := driver.initializationRunner(config)
	if !ok {
		return provider.ErrCapabilityMissing
	}
	seed, err := guestinit.BuildWithTimezone(operation, target, name, initializationNICs(nics), initialization, access, credential, timezone)
	if err != nil {
		return err
	}
	defer clear(seed)
	return runner.WriteInitialization(ctx, driver.nodeName, target.PVE.VMID, config.Digest, seed)
}

func initializationNICs(nics []nodeproto.PVEProvisionNIC) []nodeproto.NativeProvisionNIC {
	converted := make([]nodeproto.NativeProvisionNIC, len(nics))
	for index, nic := range nics {
		converted[index] = nodeproto.NativeProvisionNIC(nic)
	}
	return converted
}

// networkSeed is scoped to one NIC operation. Readback may reuse the preflight
// image only while the attached seed still has the same contents.
type networkSeed struct {
	source [sha256.Size]byte
	image  []byte
}

func (seed *networkSeed) clear() { clear(seed.image) }

func (driver *Driver) requireMigrationNetworkSeed(ctx context.Context, config guestConfigView, vmid uint32) error {
	runner, ok := driver.initializationRunner(config)
	if !ok {
		return provider.ErrCapabilityMissing
	}
	raw, err := runner.ReadInitialization(ctx, driver.nodeName, vmid, config.Digest)
	if err != nil {
		return err
	}
	defer clear(raw)
	var seed networkSeed
	defer seed.clear()
	return seed.prepare(raw, nil, 0)
}

func (driver *Driver) networkInitialization(ctx context.Context, config guestConfigView,
	request nodeproto.ServerNICChangeRequest, seed *networkSeed, apply bool) error {
	if request.Target.PVE.GuestType != domain.PVEGuestTypeQEMU || !request.Change.UpdatesGuestNetwork() {
		return nil
	}
	runner, ok := driver.initializationRunner(config)
	if !ok {
		return provider.ErrCapabilityMissing
	}
	raw, err := runner.ReadInitialization(ctx, driver.nodeName, request.Target.PVE.VMID, config.Digest)
	if err != nil {
		return err
	}
	defer clear(raw)
	identity := request.Before
	var nics []nodeproto.NativeProvisionNIC
	if request.After != nil {
		identity = request.After
		nics = []nodeproto.NativeProvisionNIC{nodeproto.NativeProvisionNIC(*request.After)}
	}
	if err := seed.prepare(raw, nics, identity.DeviceIndex); err != nil || !apply {
		return err
	}
	return runner.WriteInitialization(ctx, driver.nodeName, request.Target.PVE.VMID, config.Digest, seed.image)
}

func (seed *networkSeed) prepare(raw []byte, nics []nodeproto.NativeProvisionNIC, deviceIndex uint8) error {
	digest := sha256.Sum256(raw)
	if seed.image != nil && seed.source == digest {
		return nil
	}
	image, err := iso9660.OpenImage(bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("read PVE network initialization image")
	}
	updated, err := guestinit.Network(image, nics, false, deviceIndex)
	if errors.Is(err, guestinit.ErrUnsupported) {
		return provider.ErrCapabilityMissing
	}
	if err != nil {
		return fmt.Errorf("PVE network initialization: %w", err)
	}
	seed.clear()
	seed.source, seed.image = digest, updated
	return nil
}

type initializationRequest struct {
	Node   string `json:"node"`
	VMID   uint32 `json:"vmid"`
	Digest string `json:"digest"`
	Image  []byte `json:"image,omitempty"`
}

// ReadInitialization returns the bounded contents of the attached seed disk.
func (runner OSRunner) ReadInitialization(ctx context.Context, node string, vmid uint32, digest string) ([]byte, error) {
	return runner.initialization(ctx, initializationRequest{Node: node, VMID: vmid, Digest: digest})
}

// WriteInitialization writes the generated image through a protected descriptor.
func (runner OSRunner) WriteInitialization(ctx context.Context, node string, vmid uint32, digest string, image []byte) error {
	if len(image) == 0 {
		return provider.ErrInvalidTarget
	}
	_, err := runner.initialization(ctx, initializationRequest{Node: node, VMID: vmid, Digest: digest, Image: image})
	return err
}

func (runner OSRunner) initialization(ctx context.Context, request initializationRequest) ([]byte, error) {
	if !validPVEName(request.Node) || request.VMID < 100 || request.VMID > 999_999_999 ||
		!pveDigestPattern.MatchString(request.Digest) || len(request.Image) > guestinit.MaximumSeedSize {
		return nil, provider.ErrInvalidTarget
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	defer clear(payload)
	// Base64 travels only over fd 3 and stdout, with a separate bound from the
	// small password adapter. PVE/qemu-img diagnostics never cross this boundary.
	const limit = 24 << 20
	raw, err := runner.runProtectedProgram(ctx, payload, pveInitializationAdapter, limit, limit)
	if err != nil {
		return nil, err
	}
	defer clear(raw)
	var response struct {
		Accepted bool   `json:"accepted"`
		Image    []byte `json:"image"`
	}
	if json.Unmarshal(raw, &response) != nil || !response.Accepted || len(response.Image) > guestinit.MaximumSeedSize ||
		len(request.Image) == 0 && len(response.Image) == 0 {
		clear(response.Image)
		return nil, fmt.Errorf("PVE initialization response is invalid")
	}
	return response.Image, nil
}

const pveInitializationAdapter = `use strict;
use warnings;
use JSON qw(decode_json encode_json);
use MIME::Base64 qw(decode_base64 encode_base64);
use File::Temp qw(tempfile);
use PVE::INotify;
use PVE::RPCEnvironment;
use PVE::QemuConfig;
use PVE::QemuServer::Drive qw(parse_drive checked_volume_format);
use PVE::Storage;
use PVE::Tools qw(run_command);

$0 = 'virtoka-node-pve-initialization';
open(my $input, '<&=3') or die "input unavailable\n";
my $raw = '';
while (1) {
    my $count = sysread($input, my $chunk, 65536);
    die "input unreadable\n" if !defined($count);
    last if !$count;
    $raw .= $chunk;
    die "input exceeds limit\n" if length($raw) > 25165824;
}
close($input) or die "input close failed\n";
my $request = decode_json($raw);
$raw = undef;
die "invalid request\n" if ref($request) ne 'HASH';
my %allowed = map { $_ => 1 } qw(node vmid digest image);
die "invalid fields\n" if grep { !$allowed{$_} } keys %$request;
my ($node, $vmid, $digest) = @{$request}{qw(node vmid digest)};
die "invalid target\n" if !defined($node) || PVE::INotify::nodename() ne $node ||
    !defined($vmid) || $vmid !~ m/^[0-9]+$/ || $vmid < 100 || $vmid > 999999999 ||
    !defined($digest) || $digest !~ m/^[a-f0-9]{40,64}$/;
PVE::RPCEnvironment->setup_default_cli_env();
PVE::QemuConfig->lock_config($vmid, sub {
    my $conf = PVE::QemuConfig->load_config($vmid);
    die "configuration changed\n" if $conf->{digest} ne $digest || $conf->{template};
    PVE::QemuConfig->check_lock($conf);
    my $drive = parse_drive('scsi30', $conf->{scsi30} // '');
    die "initialization disk unavailable\n" if !$drive || !$drive->{ro} ||
        ($drive->{serial} // '') ne 'virtoka-init' || ($drive->{media} // '') eq 'cdrom';
    my $cfg = PVE::Storage::config();
    my ($type, undef, $owner, undef, undef, $base) = PVE::Storage::parse_volname($cfg, $drive->{file});
    die "initialization disk ownership changed\n" if $type ne 'images' || $owner != $vmid || $base;
    PVE::Storage::activate_volumes($cfg, [$drive->{file}]);
    my $size = PVE::Storage::volume_size_info($cfg, $drive->{file});
    die "initialization disk size invalid\n" if !$size || $size > 16777216;
    my $format = checked_volume_format($cfg, $drive->{file});
    my $path = PVE::Storage::path($cfg, $drive->{file});
    my ($file, $temporary) = tempfile('virtoka-init-XXXXXXXX', TMPDIR => 1, UNLINK => 1);
    chmod(0600, $temporary) or die "temporary mode failed\n";
    if (exists($request->{image})) {
        my $image = decode_base64($request->{image});
        die "initialization image invalid\n" if !length($image) || length($image) > $size;
        print {$file} $image or die "temporary write failed\n";
        $image = undef;
        truncate($file, $size) or die "temporary padding failed\n";
        close($file) or die "temporary close failed\n";
        run_command(['/usr/bin/qemu-img', 'dd', '-n', '-f', 'raw', '-O', $format,
            "if=$temporary", "of=$path", "osize=$size"], outfunc => sub {}, errfunc => sub {});
        print encode_json({ accepted => JSON::true });
    } else {
        close($file) or die "temporary close failed\n";
        run_command(['/usr/bin/qemu-img', 'convert', '-U', '-f', $format, '-O', 'raw', $path, $temporary],
            outfunc => sub {}, errfunc => sub {});
        open(my $read, '<', $temporary) or die "temporary read failed\n";
        local $/;
        my $image = <$read>;
        close($read);
        die "initialization image exceeds limit\n" if !defined($image) || length($image) > 16777216;
        print encode_json({ accepted => JSON::true, image => encode_base64($image, '') });
    }
});
`
