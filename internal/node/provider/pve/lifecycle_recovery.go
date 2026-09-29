package pve

import (
	"context"
	"encoding/json/v2"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// LifecycleRequest selects a fixed, Node-local PVE configuration operation.
type LifecycleRequest struct {
	Kind             string              `json:"kind"`
	Node             string              `json:"node"`
	GuestType        domain.PVEGuestType `json:"guest_type"`
	VMID             uint32              `json:"vmid"`
	ExpectedRevision string              `json:"expected_revision,omitempty"`
	ExpectedLock     string              `json:"expected_lock,omitempty"`
}

// LifecycleRunner inspects PVE workers and modifies only an explicitly pinned lock.
type LifecycleRunner interface {
	Lifecycle(context.Context, LifecycleRequest) (nodeproto.LifecycleObservation, error)
}

// Lifecycle runs the fixed local adapter, with no caller-supplied executable or script.
func (runner OSRunner) Lifecycle(ctx context.Context, request LifecycleRequest) (nodeproto.LifecycleObservation, error) {
	var observation nodeproto.LifecycleObservation
	if !validPVEName(request.Node) || request.VMID < 100 || request.VMID > 999_999_999 ||
		(request.GuestType != domain.PVEGuestTypeQEMU && request.GuestType != domain.PVEGuestTypeLXC) ||
		(request.Kind != "inspect" && request.Kind != "unlock" && request.Kind != "probe") {
		return observation, provider.ErrInvalidTarget
	}
	if request.Kind == "unlock" && (!pveDigestPattern.MatchString(request.ExpectedRevision) || !validPVEName(request.ExpectedLock)) {
		return observation, provider.ErrInvalidTarget
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return observation, err
	}
	if runner.protectedScript == "" {
		runner.protectedScript = pveLifecycleAdapter
	}
	raw, err := runner.runProtected(ctx, payload)
	if err != nil {
		return observation, err
	}
	var response struct {
		Complete    bool                           `json:"complete"`
		Observation nodeproto.LifecycleObservation `json:"observation"`
		Error       string                         `json:"error"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return observation, fmt.Errorf("invalid PVE lifecycle observation")
	}
	switch response.Error {
	case "":
		if !response.Complete || (request.Kind != "probe" &&
			(response.Observation.Power != domain.PowerStateUnknown && response.Observation.Power != domain.PowerStateRunning &&
				response.Observation.Power != domain.PowerStateStopped && response.Observation.Power != domain.PowerStatePaused)) {
			return observation, fmt.Errorf("incomplete PVE lifecycle observation")
		}
		return response.Observation, nil
	case "execution_active":
		return observation, provider.ErrProviderBusy
	case "config_changed":
		return observation, provider.ErrConfigChanged
	default:
		return observation, provider.ErrProviderUnavailable
	}
}

// ObserveLifecycle reports PVE evidence without guessing which UPID belongs to an operation.
func (driver *Driver) ObserveLifecycle(ctx context.Context, request nodeproto.LifecycleRequest) (nodeproto.LifecycleObservation, error) {
	runner, ok := driver.runner.(LifecycleRunner)
	if !ok {
		return nodeproto.LifecycleObservation{}, provider.ErrCapabilityMissing
	}
	if request.Target.Validate() != nil || request.Target.PVE == nil || request.Operation.BindingGeneration == 0 {
		return nodeproto.LifecycleObservation{}, provider.ErrInvalidTarget
	}
	return runner.Lifecycle(ctx, LifecycleRequest{Kind: "inspect", Node: driver.nodeName,
		GuestType: request.Target.PVE.GuestType, VMID: request.Target.PVE.VMID})
}

// UnlockGuest removes the same persisted configuration lock as qm/pct unlock,
// after checking the configuration revision and active workers under the PVE lock.
func (driver *Driver) UnlockGuest(ctx context.Context, request nodeproto.PVEGuestUnlockRequest) (nodeproto.LifecycleObservation, error) {
	runner, ok := driver.runner.(LifecycleRunner)
	if !ok {
		return nodeproto.LifecycleObservation{}, provider.ErrCapabilityMissing
	}
	if request.Target.Validate() != nil || request.Target.PVE == nil || request.Operation.Validate() != nil {
		return nodeproto.LifecycleObservation{}, provider.ErrInvalidTarget
	}
	if err := driver.requireWriteReady(ctx); err != nil {
		return nodeproto.LifecycleObservation{}, err
	}
	return runner.Lifecycle(ctx, LifecycleRequest{Kind: "unlock", Node: driver.nodeName,
		GuestType: request.Target.PVE.GuestType, VMID: request.Target.PVE.VMID,
		ExpectedRevision: request.ExpectedRevision, ExpectedLock: request.ExpectedLock})
}

const pveLifecycleAdapter = `
use strict;
use warnings;
use JSON qw(decode_json encode_json);
use PVE::INotify;
use PVE::Cluster;
use PVE::RPCEnvironment;
use PVE::ProcFSTools;
use PVE::Storage;
open(my $input, '<&=3') or die "request unavailable\n";
my $request = decode_json(do { local $/; <$input> });
close($input);
my $vmid = $request->{vmid};
my $kind = $request->{kind};
my $family = $request->{guest_type};
die "invalid request\n" if !defined($vmid) || $vmid !~ /^\d+$/ || $vmid < 100 || $vmid > 999999999;
die "invalid operation\n" if $kind ne 'inspect' && $kind ne 'unlock' && $kind ne 'probe';
die "invalid family\n" if $family ne 'qemu' && $family ne 'lxc';
PVE::INotify::inotify_init();
die "wrong node\n" if PVE::INotify::nodename() ne $request->{node};
PVE::Cluster::cfs_update();
my $rpcenv = PVE::RPCEnvironment->init('priv');
$rpcenv->init_request();
$rpcenv->set_user('root@pam');
my $class;
if ($family eq 'qemu') { require PVE::QemuConfig; require PVE::QemuServer; $class = 'PVE::QemuConfig'; }
else { require PVE::LXC::Config; require PVE::LXC; $class = 'PVE::LXC::Config'; }
if ($kind eq 'probe') {
    die "unlock unavailable\n" if !$class->can('lock_config_full') || !$class->can('remove_lock')
        || !$class->can('write_config') || !$rpcenv->can('active_workers');
    print encode_json({ complete => JSON::true, observation => { tasks => [], remaining_volumes => [] }, error => '' });
    exit 0;
}
my $observation = { exists => JSON::false, power => 'unknown', active => JSON::false,
    pending => JSON::false, tasks => [], remaining_volumes => [] };
my $inspect_workers = sub {
    my $tasks = $rpcenv->active_workers();
    $observation->{tasks} = [];
    $observation->{active} = JSON::false;
    foreach my $task (@$tasks) {
        my $upid = $task->{upid};
        next if $upid !~ /^UPID:([^:]+):([0-9A-Fa-f]+):([0-9A-Fa-f]+):([0-9A-Fa-f]+):([^:]*):([^:]*):/;
        my ($node, $pid, $start, $type, $id) = ($1, hex($2), hex($3), $5, $6);
        next if $node ne $request->{node} || ($id ne "$vmid" && $id ne "vm:$vmid" && $id ne "ct:$vmid");
        my $active = PVE::ProcFSTools::check_process_running($pid, $start) ? JSON::true : JSON::false;
        $observation->{active} = JSON::true if $active;
        push @{$observation->{tasks}}, { reference => $upid, type => $type, active => $active };
    }
    $observation->{pending} = JSON::true if $family eq 'qemu' && -e "/run/qemu-server/$vmid.reboot";
};
my $error = '';
eval {
    $inspect_workers->();
    if ($kind eq 'inspect' && ($observation->{active} || $observation->{pending})) {
        # The owning worker may hold the configuration flock. Do not wait for it.
    } else {
        $class->lock_config_full($vmid, 2, sub {
            $inspect_workers->();
            my $path = $class->config_file($vmid);
            if (-e $path) {
                my $conf = $class->load_config($vmid);
                $observation->{exists} = JSON::true;
                $observation->{lock} = $conf->{lock} // '';
                $observation->{revision} = $conf->{digest};
				$observation->{suspended} = scalar(grep { $_ eq 'virtoka-suspended' } split(/;/, $conf->{tags} // '')) ? JSON::true : JSON::false;
                my $running = $family eq 'qemu' ? PVE::QemuServer::check_running($vmid) : PVE::LXC::check_running($vmid);
                $observation->{power} = $running ? 'running' : 'stopped';
                if ($running && $family eq 'qemu') {
                    my $status = PVE::QemuServer::vmstatus($vmid)->{$vmid};
                    $observation->{power} = 'paused' if ($status->{qmpstatus} // '') eq 'paused';
                }
                if ($kind eq 'unlock') {
                    die "execution_active\n" if $observation->{active} || $observation->{pending};
                    die "config_changed\n" if !$request->{expected_lock} || !$request->{expected_revision}
                        || ($conf->{lock} // '') ne $request->{expected_lock} || $conf->{digest} ne $request->{expected_revision};
                    delete $conf->{lock};
                    $class->write_config($vmid, $conf);
                    my $updated = $class->load_config($vmid);
                    die "config_changed\n" if $updated->{lock};
                    $observation->{lock} = '';
                    $observation->{revision} = $updated->{digest};
                }
            } else {
                die "config_changed\n" if $kind eq 'unlock';
                my $storage = PVE::Storage::config();
                my $volumes = PVE::Storage::vdisk_list($storage, undef, $vmid, undef, $family eq 'qemu' ? 'images' : 'rootdir');
                PVE::Storage::foreach_volid($volumes, sub { push @{$observation->{remaining_volumes}}, $_[0]; });
            }
        });
    }
};
if (my $failure = $@) {
    $error = $failure =~ /^execution_active/ ? 'execution_active'
        : $failure =~ /^config_changed/ ? 'config_changed' : 'inspection_unavailable';
}
print encode_json({ complete => JSON::true, observation => $observation, error => $error });
`
