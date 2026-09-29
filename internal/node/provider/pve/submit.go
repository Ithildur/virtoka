package pve

import (
	"context"
	"encoding/json/v2"
	"fmt"
)

// Submit uses PVE's privileged API environment. The CLI environment waits for
// fork_worker and cannot implement the submit/UPID/query contract.
func (runner OSRunner) Submit(ctx context.Context, arguments []string) ([]byte, error) {
	payload, err := json.Marshal(arguments)
	if err != nil {
		return nil, fmt.Errorf("encode PVE task submission: %w", err)
	}
	return runner.runProtectedProgram(ctx, payload, pveSubmitAdapter, 1<<20, maximumOutput)
}

func (driver *Driver) submit(ctx context.Context, arguments []string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, driver.timeout)
	defer cancel()
	return driver.runner.Submit(ctx, arguments)
}

const pveSubmitAdapter = `use strict;
use warnings;
use JSON qw(decode_json encode_json);
use PVE::API2;
use PVE::API2Tools;
use PVE::INotify;
use PVE::RPCEnvironment;

$0 = 'virtoka-node-pve-submit';
open(my $input, '<&=3') or die "task input unavailable\n";
my $raw = do { local $/; <$input> };
close($input) or die "task input close failed\n";
die "task input invalid\n" if !defined($raw) || length($raw) > 1048576;
my $args = decode_json($raw);
die "task arguments invalid\n" if ref($args) ne 'ARRAY' || @$args < 2;
my ($verb, $path) = splice(@$args, 0, 2);
my %methods = (create => 'POST', set => 'PUT', delete => 'DELETE');
my $method = $methods{$verb} or die "task method invalid\n";
die "task path invalid\n" if !defined($path) || $path !~ m!^/nodes/[^/]+/!;
my $param = {};
while (@$args) {
    die "task parameter missing\n" if @$args < 2;
    my ($key, $value) = splice(@$args, 0, 2);
    die "task parameter invalid\n" if $key !~ s/^--// || ref($value);
    if ($key eq 'output-format') {
        die "task format invalid\n" if $value ne 'json';
        next;
    }
    die "task parameter repeated\n" if exists($param->{$key});
    $param->{$key} = $value;
}
PVE::INotify::inotify_init();
my $rpcenv = PVE::RPCEnvironment->init('priv');
$rpcenv->init_request();
$rpcenv->set_user('root@pam');
my $uri = {};
my ($handler, $info) = PVE::API2->find_handler($method, $path, $uri);
die "task handler unavailable\n" if !$handler || !$info;
for my $key (keys %$uri) {
    die "task path parameter mismatch\n" if exists($param->{$key}) && "$param->{$key}" ne "$uri->{$key}";
    $param->{$key} = $uri->{$key};
}
my $local = PVE::INotify::nodename();
die "task node is not local\n" if !defined($param->{node}) || ($param->{node} ne $local && $param->{node} ne 'localhost');
if ($info->{proxyto} || $info->{proxyto_callback}) {
    my $node = PVE::API2Tools::resolve_proxyto($rpcenv, $info->{proxyto_callback}, $info->{proxyto}, $param);
    die "task proxy is not local\n" if $node ne $local && $node ne 'localhost';
}
my $result = eval { $handler->handle($info, $param) };
if (my $err = $@) {
    unlink $param->{tmpfilename} if $method eq 'POST' && $path =~ m!/storage/[^/]+/upload$!
        && ($param->{tmpfilename} // '') =~ m!^/var/tmp/pveupload-[0-9a-f]+$!;
    die $err;
}
print encode_json($result);
`
