package pve

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// RestoreFirewallRunner preserves the current VM firewall across PVE's archive
// restore, which otherwise imports the policy stored in the backup.
type RestoreFirewallRunner interface {
	RestoreFirewall(context.Context, string, domain.PVEBindingRef, string, []byte, bool) ([]byte, error)
}

func restoreNetworkKey(key string) bool {
	if slices.Contains([]string{"nameserver", "searchdomain", "arch", "bios", "machine", "ostype", "scsihw", "boot", "bootdisk", "vga"}, key) {
		return true
	}
	for _, prefix := range []string{"net", "ipconfig"} {
		if index, err := strconv.Atoi(strings.TrimPrefix(key, prefix)); strings.HasPrefix(key, prefix) && err == nil && index >= 0 && index < 32 {
			return true
		}
	}
	return false
}

func (driver *Driver) captureRestorePolicy(ctx context.Context, request nodeproto.BackupRestoreRequest, config guestConfigView, spec domain.ServerSpec) (pveRestoreReceipt, error) {
	runner, ok := driver.runner.(RestoreFirewallRunner)
	if !ok {
		return pveRestoreReceipt{}, provider.ErrCapabilityMissing
	}
	policy := pveRestoreReceipt{Spec: spec, Network: make(map[string]string)}
	for key := range config.Fields {
		if !restoreNetworkKey(key) {
			continue
		}
		value, ok := config.stringField(key)
		if !ok {
			return pveRestoreReceipt{}, provider.ErrConfigChanged
		}
		policy.Network[key] = value
	}
	var err error
	policy.Firewall, err = runner.RestoreFirewall(ctx, driver.nodeName, *request.CurrentTarget.PVE, config.Digest, nil, false)
	if err != nil {
		return pveRestoreReceipt{}, err
	}
	if value, exists := config.stringField(initializationDisk); exists && isInitializationDisk(value) && request.CurrentTarget.PVE.GuestType == domain.PVEGuestTypeQEMU {
		init, ok := driver.initializationRunner(config)
		if !ok {
			return pveRestoreReceipt{}, provider.ErrCapabilityMissing
		}
		policy.Initialization, err = init.ReadInitialization(ctx, driver.nodeName, request.CurrentTarget.PVE.VMID, config.Digest)
	}
	return policy, err
}

func (driver *Driver) applyRestorePolicy(ctx context.Context, request nodeproto.BackupRestoreRequest, config guestConfigView, policy pveRestoreReceipt) error {
	base := "/nodes/" + driver.nodeName + "/" + string(request.CurrentTarget.PVE.GuestType) + "/" + strconv.FormatUint(uint64(request.CurrentTarget.PVE.VMID), 10) + "/config"
	arguments := []string{"set", base, "--digest", config.Digest}
	keys := make([]string, 0, len(policy.Network))
	for key := range policy.Network {
		if !restoreNetworkKey(key) {
			return provider.ErrInvalidTarget
		}
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		if value, ok := config.stringField(key); !ok || value != policy.Network[key] {
			arguments = append(arguments, "--"+key, policy.Network[key])
		}
	}
	var remove []string
	for key := range config.Fields {
		if restoreNetworkKey(key) {
			if _, keep := policy.Network[key]; !keep {
				remove = append(remove, key)
			}
		}
	}
	if len(remove) != 0 {
		slices.Sort(remove)
		arguments = append(arguments, "--delete", strings.Join(remove, ","))
	}
	if len(arguments) > 4 {
		arguments = append(arguments, "--output-format", "json")
		if _, err := driver.run(ctx, arguments, nil); err != nil {
			return err
		}
		var err error
		config, err = driver.readGuestConfig(ctx, base)
		if err != nil {
			return err
		}
	}
	for key := range config.Fields {
		if restoreNetworkKey(key) {
			value, ok := config.stringField(key)
			wanted, exists := policy.Network[key]
			if !ok || !exists || value != wanted {
				return provider.ErrConfigChanged
			}
		}
	}
	for key, wanted := range policy.Network {
		if value, ok := config.stringField(key); !ok || value != wanted {
			return provider.ErrConfigChanged
		}
	}
	runner, ok := driver.runner.(RestoreFirewallRunner)
	if !ok {
		return provider.ErrCapabilityMissing
	}
	if _, err := runner.RestoreFirewall(ctx, driver.nodeName, *request.CurrentTarget.PVE, config.Digest, policy.Firewall, true); err != nil {
		return err
	}
	if len(policy.Initialization) != 0 {
		init, ok := driver.initializationRunner(config)
		if !ok {
			return provider.ErrCapabilityMissing
		}
		if err := init.WriteInitialization(ctx, driver.nodeName, request.CurrentTarget.PVE.VMID, config.Digest, policy.Initialization); err != nil {
			return err
		}
	}
	return nil
}

// RestoreFirewall uses a fixed local program and protected descriptors; neither
// firewall contents nor guest secrets enter argv, environment or error text.
func (runner OSRunner) RestoreFirewall(ctx context.Context, node string, target domain.PVEBindingRef, digest string, content []byte, write bool) ([]byte, error) {
	payload, err := json.Marshal(struct {
		Node    string               `json:"node"`
		Target  domain.PVEBindingRef `json:"target"`
		Digest  string               `json:"digest"`
		Content []byte               `json:"content"`
		Write   bool                 `json:"write"`
	}{node, target, digest, content, write})
	if err != nil {
		return nil, err
	}
	raw, err := runner.runProtectedProgram(ctx, payload, pveRestoreFirewallAdapter, 2<<20, 2<<20)
	if err != nil {
		return nil, fmt.Errorf("PVE restore firewall access failed")
	}
	var result struct {
		Content []byte `json:"content"`
	}
	if json.Unmarshal(raw, &result) != nil || len(result.Content) > 1<<20 {
		return nil, fmt.Errorf("PVE restore firewall result is invalid")
	}
	return result.Content, nil
}

const pveRestoreFirewallAdapter = `
use strict; use warnings;
use JSON qw(decode_json encode_json);
use MIME::Base64 qw(encode_base64 decode_base64);
use PVE::INotify; use PVE::Cluster; use PVE::Firewall; use PVE::Tools;
open(my $input, '<&=3') or die "input unavailable\n";
my $request=decode_json(do {local $/; <$input>}); close($input);
my $vmid=$request->{target}->{vmid}; my $family=$request->{target}->{guest_type};
die "invalid target\n" if !defined($vmid) || $vmid !~ /^\d+$/ || $vmid < 100 || $vmid > 999999999;
die "invalid family\n" if $family ne 'qemu' && $family ne 'lxc';
PVE::INotify::inotify_init(); PVE::Cluster::cfs_update();
die "wrong node\n" if PVE::INotify::nodename() ne $request->{node};
my $class;
if ($family eq 'qemu') {require PVE::QemuConfig;require PVE::QemuServer;$class='PVE::QemuConfig';}
else {require PVE::LXC::Config;require PVE::LXC;$class='PVE::LXC::Config';}
$class->lock_config($vmid,sub {
  my $config=$class->load_config($vmid);
  $class->check_lock($config);
  die "revision changed\n" if ($config->{digest}//'') ne $request->{digest};
  die "guest running\n" if $family eq 'qemu' ? PVE::QemuServer::check_running($vmid) : PVE::LXC::check_running($vmid);
  PVE::Firewall::lock_vmfw_conf($vmid,10,sub {
    my $path="/etc/pve/firewall/$vmid.fw";
    if ($request->{write}) {
      my $content=decode_base64($request->{content}//'');
      die "policy too large\n" if length($content)>1048576;
      if (length($content)) {PVE::Tools::file_set_contents($path,$content);}
      elsif (-e $path) {unlink($path) or die "policy deletion failed\n";}
      my $actual=-e $path ? PVE::Tools::file_get_contents($path) : '';
      die "policy readback differs\n" if $actual ne $content;
    }
    my $content=-e $path ? PVE::Tools::file_get_contents($path) : '';
    die "policy too large\n" if length($content)>1048576;
    print encode_json({content=>encode_base64($content,'')});
  });
});
`
