package pve

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"

	"github.com/Ithildur/virtoka/internal/node/hostexec"
)

const maximumPVESchemaRoutes = 16_384

// ProbeAPISchema loads PVE's JSON-schema registry once and returns only its
// method/path index. This is the same registry used to generate PVE's API
// viewer; no API handler is executed.
func (runner OSRunner) ProbeAPISchema(ctx context.Context) ([]pveSchema, error) {
	path := runner.schemaPath
	if path == "" {
		path = perlPath
		if err := hostexec.Check(path); err != nil {
			return nil, err
		}
	}
	arguments := slices.Clone(runner.schemaArgs)
	if arguments == nil {
		arguments = []string{"-"}
	}
	script := runner.schemaScript
	if script == "" {
		script = pveSchemaAdapter
	}
	command := exec.CommandContext(ctx, path, arguments...)
	command.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C.UTF-8", "LC_ALL=C.UTF-8"}
	command.Stdin = strings.NewReader(script)
	stdout := &boundedBuffer{maximum: maximumOutput}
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
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		runner.logFailure("perl", "schema", stderr, err)
		return nil, fmt.Errorf("probe PVE API schema")
	}
	if stdout.overflow {
		return nil, fmt.Errorf("PVE API schema exceeds %d bytes", maximumOutput)
	}
	var records []struct {
		Command string `json:"command"`
		Path    string `json:"path"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &records); err != nil ||
		len(records) == 0 || len(records) > maximumPVESchemaRoutes {
		return nil, fmt.Errorf("PVE API schema response is invalid")
	}
	routes := make([]pveSchema, 0, len(records))
	for _, record := range records {
		if !validPVESchemaCommand(record.Command) || !validPVESchemaPath(record.Path) {
			return nil, fmt.Errorf("PVE API schema response is invalid")
		}
		routes = append(routes, pveSchema{command: record.Command, path: record.Path})
	}
	slices.SortFunc(routes, func(left, right pveSchema) int {
		if order := strings.Compare(left.command, right.command); order != 0 {
			return order
		}
		return strings.Compare(left.path, right.path)
	})
	routes = slices.Compact(routes)
	return routes, nil
}

func validPVESchemaCommand(command string) bool {
	return command == "get" || command == "create" || command == "set" || command == "delete"
}

func validPVESchemaPath(path string) bool {
	if len(path) == 0 || len(path) > 1024 || path[0] != '/' ||
		strings.ContainsAny(path, "\x00\r\n") || strings.Contains(path, "//") ||
		strings.HasSuffix(path, "/") {
		return false
	}
	for _, segment := range strings.Split(path[1:], "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
		if strings.HasPrefix(segment, "{") || strings.HasSuffix(segment, "}") {
			if len(segment) < 3 || segment[0] != '{' || segment[len(segment)-1] != '}' ||
				strings.ContainsAny(segment[1:len(segment)-1], "{}") {
				return false
			}
		} else if strings.ContainsAny(segment, "{}") {
			return false
		}
	}
	return true
}

func pveSchemaPathMatches(template, path string) bool {
	if template == path {
		return true
	}
	templateSegments := strings.Split(strings.TrimPrefix(template, "/"), "/")
	pathSegments := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if len(templateSegments) != len(pathSegments) {
		return false
	}
	for index, segment := range templateSegments {
		variable := len(segment) >= 3 && segment[0] == '{' && segment[len(segment)-1] == '}'
		if variable {
			if pathSegments[index] == "" {
				return false
			}
			continue
		}
		if segment != pathSegments[index] {
			return false
		}
	}
	return true
}

// PVE's API viewer extracts the complete method registry in one Perl process.
// This adapter keeps only route identities, avoiding both the multi-megabyte
// documentation schema and one pvesh process per capability check.
const pveSchemaAdapter = `use strict;
use warnings;
use JSON qw(encode_json);
use PVE::API2;
use PVE::RESTHandler;

$0 = 'virtoka-node-pve-schema-adapter';
my $tree = PVE::RESTHandler::api_dump('PVE::API2', undef, 1);
my %commands = (
    GET => 'get',
    POST => 'create',
    PUT => 'set',
    DELETE => 'delete',
);
my @routes;

sub collect_routes {
    my ($nodes) = @_;
    return if ref($nodes) ne 'ARRAY';
    for my $node (@{$nodes}) {
        next if ref($node) ne 'HASH';
        my $path = $node->{path};
        if (defined($path) && ref($node->{info}) eq 'HASH') {
            for my $method (keys %{$node->{info}}) {
                next if !exists($commands{$method});
                push @routes, { command => $commands{$method}, path => $path };
            }
        }
        collect_routes($node->{children});
    }
}

collect_routes($tree);
print encode_json(\@routes);
`
