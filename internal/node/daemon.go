package node

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/Ithildur/virtoka/internal/controltls"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/dataplane"
	nodemeter "github.com/Ithildur/virtoka/internal/node/meter"
	"github.com/Ithildur/virtoka/internal/node/migrationplane"
	"github.com/Ithildur/virtoka/internal/node/networkconfig"
	"github.com/Ithildur/virtoka/internal/node/rpc"
	nodestate "github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/node/update"
	"github.com/Ithildur/virtoka/internal/nodecontrol"
)

func runDaemon(arguments []string, version string) (returnErr error) {
	supervisorReady, err := openSupervisorReady()
	if err != nil {
		return err
	}
	if supervisorReady != nil {
		defer supervisorReady.Close()
	}
	profile := domain.NodeProfile(buildProfile)
	flags := flag.NewFlagSet("daemon", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	statePath := flags.String("state", "/var/lib/virtoka-node/state", "fixed Node state directory")
	meterPath := flags.String("meter-store", "/var/lib/virtoka-node/meter", "fixed Meter database directory")
	installationID := flags.String("installation-id", "", "fixed Node installation identity")
	hostID := flags.Int64("host-id", 0, "platform Host identity")
	controlEndpoint := flags.String("control-endpoint", "", "Panel gRPC TCP endpoint")
	controlServerName := flags.String("control-server-name", "", "Panel control certificate name")
	controlCA := flags.String("control-ca", "/etc/virtoka-node/control/ca.pem", "Panel control CA")
	controlIdentityPath := flags.String("control-identity", "/etc/virtoka-node/control/client.pem", "atomic Node control identity bundle")
	driverFlags := addDriverFlags(flags)
	releaseDigest := flags.String("release-digest", "", "signed release manifest digest")
	maintenanceUID := flags.Uint("maintenance-uid", 0, "dedicated SSH maintenance user ID")
	maintenanceGID := flags.Int("maintenance-gid", -1, "dedicated SSH maintenance group ID")
	if err := flags.Parse(arguments); err != nil || flags.NArg() != 0 || driverFlags.Validate() != nil ||
		*maintenanceUID == 0 || *maintenanceUID > math.MaxUint32 || *maintenanceGID <= 0 ||
		*hostID <= 0 || *controlEndpoint == "" || *controlServerName == "" ||
		*installationID == "" || *releaseDigest == "" {
		return fmt.Errorf("invalid Daemon arguments")
	}
	controlIdentity, err := controltls.OpenNodeIdentity(controltls.NodeIdentityFiles{
		CACertificate: *controlCA, Identity: *controlIdentityPath,
		PendingKey: filepath.Join(filepath.Dir(*controlIdentityPath), "client.next.key"),
	}, *hostID)
	if err != nil {
		return err
	}
	controlTLS, err := controltls.ClientConfig(*controlCA, *controlIdentityPath, *controlServerName)
	if err != nil {
		return err
	}
	if leaf := controlTLS.Certificates[0].Leaf; leaf != nil && !leaf.NotAfter.After(time.Now().UTC()) {
		slog.Warn("Node control certificate is expired; local Meter and journal remain active",
			"expired_at", leaf.NotAfter.UTC())
	}
	driver, err := newProfileDriver(driverFlags, *statePath)
	if err != nil {
		return err
	}
	if closer, ok := driver.(io.Closer); ok {
		defer func() { returnErr = errors.Join(returnErr, closer.Close()) }()
	}
	capabilities := profileCapabilities()
	if len(capabilities) == 0 || capabilities.Validate() != nil {
		return fmt.Errorf("compiled Node capability contract is invalid")
	}
	state, err := nodestate.Open(*statePath, *installationID, profile, version, *releaseDigest, capabilities)
	if err != nil {
		return err
	}
	meter, err := nodemeter.Open(*meterPath, *installationID)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, meter.Close()) }()
	collector, err := nodemeter.OpenCollector(meter, state.HostBootID())
	if err != nil {
		return err
	}
	var dataPlane *dataplane.Service
	if capabilities.Has(domain.CapabilityDataTransferServe) {
		resolver, ok := driver.(dataplane.Resolver)
		if !ok {
			return fmt.Errorf("Node advertises DataTransfer without a local object resolver")
		}
		dataPlane, err = dataplane.New(dataplane.Config{
			Root: filepath.Join(*statePath, "data-transfers"), ListenHost: "0.0.0.0",
			FirstPort: 19106, LastPort: 19169, DialTimeout: 15 * time.Second,
			StreamTimeout: 12 * time.Hour,
		}, resolver)
		if err != nil {
			return err
		}
	}
	var migrationPlane *migrationplane.Service
	if profile == domain.NodeProfileNativeQEMU {
		migrationPlane, err = migrationplane.New(migrationplane.Config{
			Root: filepath.Join(*statePath, "live-migrations"), ListenHost: "0.0.0.0",
			FirstPort: 19170, LastPort: 19233, DialTimeout: 15 * time.Second,
		})
		if err != nil {
			return err
		}
	}
	releases, err := update.New(update.Config{
		Root: "/opt/virtoka-node", TrustStatePath: "/etc/virtoka-node/release-trust.json", StatePath: *statePath,
		Profile: profile, ProviderNode: driverFlags.ProviderNode(), CandidateTimeout: 2 * time.Minute,
	}, state)
	if err != nil {
		return err
	}
	server, err := rpc.NewServer(rpc.Config{
		HostID:              domain.HostID(*hostID),
		StatePath:           *statePath,
		MaintenanceKeysPath: "/var/lib/virtoka-node/maintenance/.ssh/authorized_keys",
		MaintenanceUID:      uint32(*maintenanceUID), MaintenanceGID: *maintenanceGID,
		MaxConnections: 32, PollInterval: 2 * time.Second, Restart: restartService,
		Remove: func(ctx context.Context, operationID, installationID string) error {
			return coordinatedRemove(ctx, operationID, installationID, supervisorReady)
		},
		Meter: meter, Collector: collector, DataPlane: dataPlane, MigrationPlane: migrationPlane,
		ControlIdentity:      controlIdentity,
		Logger:               slog.Default(),
		NetworkConfiguration: networkconfig.New(*statePath, controlProbe(*controlEndpoint, controlTLS)),
		HostInitialize:       initializeHostFromDaemon,
		KSMPolicy:            hostKSMPolicy,
	}, state, driver, releases)
	if err != nil {
		return err
	}
	connector, err := nodecontrol.NewConnector(nodecontrol.ConnectorConfig{
		Endpoint: *controlEndpoint, HostID: domain.HostID(*hostID), InstallationID: *installationID,
		TLSConfig: controlTLS, Logger: slog.Default(),
	})
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	daemonDone := make(chan error, 1)
	go func() { daemonDone <- server.Serve(ctx) }()
	select {
	case <-server.Ready():
		if err := notifyNodeReady(supervisorReady, "local"); err != nil {
			cancel()
			return errors.Join(err, waitNodeRuntime("Daemon", daemonDone))
		}
		slog.Info("Node Daemon ready", "profile", buildProfile, "version", version, "host_id", *hostID)
	case err := <-daemonDone:
		return err
	case <-ctx.Done():
		return waitNodeRuntime("Daemon", daemonDone)
	}
	controlDone := make(chan error, 1)
	go func() { controlDone <- connector.Run(ctx, server) }()
	readinessFailed := make(chan error, 1)
	if supervisorReady != nil {
		go func() {
			select {
			case <-connector.Ready():
				if err := notifyNodeReady(supervisorReady, "control"); err != nil {
					readinessFailed <- err
				}
			case <-ctx.Done():
			}
		}()
	}
	var daemonErr, controlErr, readinessErr error
	daemonChannel, controlChannel := (<-chan error)(daemonDone), (<-chan error)(controlDone)
	select {
	case daemonErr = <-daemonChannel:
		daemonChannel = nil
	case controlErr = <-controlChannel:
		controlChannel = nil
	case readinessErr = <-readinessFailed:
	case <-ctx.Done():
	}
	cancel()
	timer := time.NewTimer(nodeShutdownTimeout)
	defer timer.Stop()
	for daemonChannel != nil || controlChannel != nil {
		select {
		case daemonErr = <-daemonChannel:
			daemonChannel = nil
		case controlErr = <-controlChannel:
			controlChannel = nil
		case <-timer.C:
			return errors.Join(daemonErr, controlErr,
				fmt.Errorf("Node runtime did not stop within %s", nodeShutdownTimeout))
		}
	}
	return errors.Join(daemonErr, controlErr, readinessErr)
}

func waitNodeRuntime(name string, done <-chan error) error {
	timer := time.NewTimer(nodeShutdownTimeout)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		return fmt.Errorf("%s did not stop within %s", name, nodeShutdownTimeout)
	}
}

func controlProbe(endpoint string, config *tls.Config) func(context.Context) error {
	return func(ctx context.Context) error {
		dialer := &tls.Dialer{NetDialer: &net.Dialer{Timeout: 10 * time.Second}, Config: config.Clone()}
		connection, err := dialer.DialContext(ctx, "tcp", endpoint)
		if err != nil {
			return fmt.Errorf("open fresh Panel control connection: %w", err)
		}
		return connection.Close()
	}
}

func restartService() error {
	// Queue the restart without waiting for this process to stop. A synchronous
	// restart would wait on the unit that is currently executing this call.
	return runSystemctl("restart", "--no-block", "virtoka-node.service")
}
