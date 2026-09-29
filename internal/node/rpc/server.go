// Package rpc serves the fixed Node protocol over authenticated gRPC lanes.
package rpc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/controltls"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/dataplane"
	nodemeter "github.com/Ithildur/virtoka/internal/node/meter"
	"github.com/Ithildur/virtoka/internal/node/migrationplane"
	"github.com/Ithildur/virtoka/internal/node/networkconfig"
	"github.com/Ithildur/virtoka/internal/node/provider"
	nodestate "github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/node/update"
	"github.com/Ithildur/virtoka/internal/nodecontrol"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const (
	maximumRequestLifetime   = 30 * time.Minute
	maximumMigrationLifetime = 6 * time.Hour
	initialReadTimeout       = 15 * time.Second
)

type forcedShutdownDriver interface {
	ShutdownAndStop(context.Context, nodeproto.ServerTarget, uint64) (nodeproto.ProviderTask, error)
}

// Driver is the fixed-profile privileged surface available to the Daemon.
type Driver interface {
	ProviderProbe(context.Context) (nodeproto.ProviderProbeResponse, error)
	Inventory(context.Context, nodeproto.InventoryRequest) (nodeproto.InventoryResponse, error)
	Metrics(context.Context, nodeproto.MetricsRequest) (nodeproto.MetricsResponse, error)
	StartLifecycle(context.Context, nodeproto.Method, nodeproto.ServerTarget, uint64) (nodeproto.ProviderTask, error)
	TaskStatus(context.Context, string) (nodeproto.ProviderTask, error)
	CancelTask(context.Context, string) error
}

type pveAllocator interface {
	NextVMID(context.Context, nodeproto.PVEVMIDPurpose, []uint32) (uint32, error)
}

type pveLocator interface {
	LocateBackend(context.Context, nodeproto.PVEBackendLocateRequest) (nodeproto.PVEBackendLocateResponse, error)
}

type pveImporter interface {
	InspectBackend(context.Context, nodeproto.PVEBackendLocateRequest) (nodeproto.PVEBackendInspection, error)
	ImportBackend(context.Context, nodeproto.PVEImportRequest) (nodeproto.PVEImportResult, error)
}

type nativeImporter interface {
	ImportBackend(context.Context, nodeproto.NativeImportRequest) (nodeproto.NativeImportResult, error)
}

type pveProvisionDriver interface {
	StartProvision(context.Context, nodeproto.PVEProvisionRequest) (nodeproto.ProviderTask, error)
	FinalizeProvision(context.Context, nodeproto.PVEProvisionRequest) (nodeproto.PVEProvisionResult, error)
}

type pveProvisionRecoveryDriver interface {
	RecoverProvision(context.Context, nodeproto.PVEProvisionRequest) (nodeproto.ProviderTask, error)
}

type nativeProvisionRecoveryDriver interface {
	RecoverProvision(context.Context, nodeproto.NativeProvisionRequest) (nodeproto.ProviderTask, error)
}

type pveReinstallDriver interface {
	PrepareReinstall(context.Context, nodeproto.ServerReinstallRequest) (bool, error)
	StartReinstallDelete(context.Context, nodeproto.ServerReinstallRequest) (nodeproto.ProviderTask, error)
	StartReinstall(context.Context, nodeproto.ServerReinstallRequest) (nodeproto.ProviderTask, error)
	FinalizeReinstall(context.Context, nodeproto.ServerReinstallRequest) (nodeproto.PVEProvisionResult, error)
	ReconcileReinstall(context.Context, nodeproto.ServerReinstallRequest) (
		nodeproto.PVEProvisionResult, domain.OperationState, error)
	ForgetReinstall(nodeproto.ServerReinstallRequest) error
}

type nativeProvisionDriver interface {
	StartProvision(context.Context, nodeproto.NativeProvisionRequest) (nodeproto.ProviderTask, error)
	FinalizeProvision(context.Context, nodeproto.NativeProvisionRequest) (nodeproto.NativeProvisionResult, error)
}

type nativeDestroyDriver interface {
	StartDestroy(context.Context, nodeproto.ServerTarget, uint64,
		[]nodeproto.NativeManagedVolumeTarget) (nodeproto.ProviderTask, error)
}

type nativeReinstallDriver interface {
	nativeProviderArtifactReader
	StartReinstallDestroy(context.Context, nodeproto.ServerReinstallRequest) (nodeproto.ProviderTask, error)
	PrepareNativeReinstall(context.Context, nodeproto.ServerReinstallRequest) error
	StartReinstallProvision(context.Context, nodeproto.ServerReinstallRequest, nodeproto.NativeProviderArtifactSet) (nodeproto.ProviderTask, error)
	FinalizeProvision(context.Context, nodeproto.NativeProvisionRequest) (nodeproto.NativeProvisionResult, error)
}

type nativeRescueDriver interface {
	EnterRescue(context.Context, nodeproto.NativeRescueRequest) (nodeproto.NativeRescueResult, error)
	ExitRescue(context.Context, nodeproto.NativeRescueRequest) (nodeproto.NativeRescueResult, error)
	ReconcileRescue(context.Context, nodeproto.NativeRescueRequest) (
		nodeproto.NativeRescueResult, domain.OperationState, error)
	ExpireRescues(context.Context, time.Time) error
}

type nativeStorageProber interface {
	ProbeStorageLocation(context.Context, nodeproto.NativeStorageProbeRequest) (nodeproto.NativeStorageProbeResponse, error)
}

type nativeStorageQualifier interface {
	QualifyStorageLocation(context.Context, nodeproto.NativeStorageQualificationRequest) (nodeproto.NativeStorageQualificationResponse, error)
}

type nativeProviderArtifactReader interface {
	ProviderArtifacts(context.Context, nodeproto.NativeProviderArtifactRequest) (nodeproto.NativeProviderArtifactSet, error)
}

type nativeMigrationDriver interface {
	PrepareNativeMigrationSource(context.Context, nodeproto.NativeMigrationSourceRequest) (nodeproto.NativeMigrationSourceResult, error)
	PrepareNativeMigrationDestination(context.Context, nodeproto.NativeMigrationDestinationRequest) (nodeproto.NativeMigrationEndpointResult, error)
	InspectNativeMigrationPreparation(context.Context, nodeproto.NativeMigrationDestinationRequest) (nodeproto.NativeMigrationEndpointResult, error)
	ActivateNativeMigrationDestination(context.Context, nodeproto.NativeMigrationDestinationRequest) (nodeproto.NativeMigrationEndpointResult, error)
	ObserveNativeMigration(context.Context, nodeproto.NativeMigrationObserveRequest) (nodeproto.NativeMigrationEndpointResult, error)
	CleanupNativeMigration(context.Context, nodeproto.NativeMigrationCleanupRequest) (nodeproto.NativeMigrationEndpointResult, error)
}

type crossMigrationDriver interface {
	PrepareCrossMigrationSource(context.Context, nodeproto.CrossMigrationSourceRequest) (nodeproto.CrossMigrationSourceResult, error)
	PrepareCrossMigrationDestination(context.Context, nodeproto.CrossMigrationDestinationRequest) (nodeproto.CrossMigrationEndpointResult, error)
	ActivateCrossMigrationDestination(context.Context, nodeproto.CrossMigrationDestinationRequest) (nodeproto.CrossMigrationEndpointResult, error)
	ObserveCrossMigration(context.Context, nodeproto.CrossMigrationObserveRequest) (nodeproto.CrossMigrationEndpointResult, error)
	CleanupCrossMigration(context.Context, nodeproto.CrossMigrationCleanupRequest) (nodeproto.CrossMigrationEndpointResult, error)
}

type nativeMigrationPreflightDriver interface {
	PreflightNativeMigration(context.Context,
		nodeproto.NativeMigrationPreflightRequest) (nodeproto.NativeMigrationPreflightResult, error)
}

type nativeLiveMigrationDriver interface {
	PreflightLiveMigration(context.Context, nodeproto.LiveMigrationArtifactStageRequest) error
	BeginLiveMigrationSource(context.Context, nodeproto.LiveMigrationSourceBeginRequest,
		func(context.Context, domain.LiveMigrationSessionID, string, io.Reader) error) (
		nodeproto.LiveMigrationSourceBeginResult, error)
	PrepareLiveMigrationDestination(context.Context, nodeproto.LiveMigrationDestinationPrepareRequest,
		nodeproto.NativeProviderArtifactSet, string, []byte) (nodeproto.LiveMigrationDestinationPrepareResult, error)
	PerformLiveMigrationSource(context.Context, nodeproto.LiveMigrationSourcePerformRequest,
		string, string) (nodeproto.LiveMigrationSourcePerformResult, error)
	FinishLiveMigrationDestination(context.Context, nodeproto.LiveMigrationDestinationFinishRequest,
		nodeproto.NativeProviderArtifactSet) (nodeproto.LiveMigrationDestinationFinishResult, error)
	ConfirmLiveMigrationSource(context.Context, nodeproto.LiveMigrationSourceConfirmRequest) (
		nodeproto.LiveMigrationSourceConfirmResult, error)
	ResumeLiveMigrationDestination(context.Context, nodeproto.LiveMigrationDestinationResumeRequest) (
		nodeproto.LiveMigrationDestinationResumeResult, error)
}

type nativeLiveMigrationResolutionDriver interface {
	ObserveLiveMigrationEndpoint(context.Context, nodeproto.LiveMigrationEndpointObserveRequest) (
		nodeproto.LiveMigrationEndpointResult, error)
	RecoverLiveMigrationEndpoint(context.Context, nodeproto.LiveMigrationEndpointRecoverRequest,
		[]domain.EffectiveNICPolicy) (nodeproto.LiveMigrationEndpointResult, error)
	CleanupLiveMigrationEndpoint(context.Context, nodeproto.LiveMigrationEndpointCleanupRequest) (
		nodeproto.LiveMigrationEndpointResult, error)
}

type pveConfigureDriver interface {
	Configure(context.Context, nodeproto.PVEConfigureRequest) (nodeproto.PVEConfigureResult, error)
}

type pveMigrateDriver interface {
	StartMigrate(context.Context, nodeproto.PVEMigrateRequest) (nodeproto.ProviderTask, error)
	FinalizeMigrate(context.Context, nodeproto.PVEMigrateRequest) (nodeproto.PVEMigrateResult, error)
}

type pveRebindDriver interface {
	Rebind(context.Context, nodeproto.PVERebindRequest) (nodeproto.PVERebindResult, error)
	ReconcileRebind(context.Context, nodeproto.PVERebindRequest) (nodeproto.PVERebindResult, domain.OperationState, error)
}

type nativeConfigureDriver interface {
	Configure(context.Context, nodeproto.NativeConfigureRequest) (nodeproto.NativeConfigureResult, error)
	ReconcileConfigure(context.Context, nodeproto.NativeConfigureRequest) (nodeproto.NativeConfigureResult, domain.OperationState, error)
}

type nativeNormalizationDriver interface {
	Normalize(context.Context, nodeproto.NativeNormalizationRequest) (nodeproto.NativeNormalizationResult, error)
	ReconcileNormalize(context.Context, nodeproto.NativeNormalizationRequest) (nodeproto.NativeNormalizationResult, domain.OperationState, error)
}

type nativeResourceDriver interface {
	MountMedia(context.Context, nodeproto.NativeMediaMountRequest) (nodeproto.NativeMediaResult, error)
	EjectMedia(context.Context, nodeproto.NativeMediaEjectRequest) (nodeproto.NativeMediaResult, error)
	ReconcileMediaMount(context.Context, nodeproto.NativeMediaMountRequest) (nodeproto.NativeMediaResult, domain.OperationState, error)
	ReconcileMediaEject(context.Context, nodeproto.NativeMediaEjectRequest) (nodeproto.NativeMediaResult, domain.OperationState, error)
}

type volumeGrowReconciler interface {
	ReconcileVolumeGrow(context.Context, nodeproto.ServerVolumeGrowRequest) (nodeproto.ServerVolumeGrowResult, domain.OperationState, error)
}

type nativeVolumeGrower interface {
	volumeGrowReconciler
	GrowVolume(context.Context, nodeproto.ServerVolumeGrowRequest) (nodeproto.ServerVolumeGrowResult, error)
}

type pveVolumeGrower interface {
	volumeGrowReconciler
	StartVolumeGrow(context.Context, nodeproto.ServerVolumeGrowRequest) (nodeproto.ProviderTask, error)
	FinalizeVolumeGrow(context.Context, nodeproto.ServerVolumeGrowRequest) (nodeproto.ServerVolumeGrowResult, error)
}

type pveMediaDriver interface {
	MountMedia(context.Context, nodeproto.PVEMediaMountRequest) (nodeproto.PVEMediaResult, error)
	EjectMedia(context.Context, nodeproto.PVEMediaEjectRequest) (nodeproto.PVEMediaResult, error)
	ReconcileMediaMount(context.Context, nodeproto.PVEMediaMountRequest) (nodeproto.PVEMediaResult, domain.OperationState, error)
	ReconcileMediaEject(context.Context, nodeproto.PVEMediaEjectRequest) (nodeproto.PVEMediaResult, domain.OperationState, error)
}

type runtimeResourceDriver interface {
	ChangeVolume(context.Context, nodeproto.ServerVolumeChangeRequest) (nodeproto.ServerVolumeChangeResult, error)
	ReconcileVolumeChange(context.Context, nodeproto.ServerVolumeChangeRequest) (nodeproto.ServerVolumeChangeResult, domain.OperationState, error)
	ChangeNIC(context.Context, nodeproto.ServerNICChangeRequest) (nodeproto.ServerNICChangeResult, error)
	ReconcileNICChange(context.Context, nodeproto.ServerNICChangeRequest) (nodeproto.ServerNICChangeResult, domain.OperationState, error)
}

type backupCreateDriver interface {
	StartBackup(context.Context, nodeproto.BackupCreateRequest) (nodeproto.ProviderTask, error)
	FinalizeBackup(context.Context, nodeproto.BackupCreateRequest) (nodeproto.BackupCreateResult, error)
	ReconcileBackup(context.Context, nodeproto.BackupCreateRequest) (provider.BackupCreateReconcile, error)
}

type backupVerifyDriver interface {
	VerifyBackup(context.Context, nodeproto.BackupVerifyRequest) (nodeproto.BackupVerifyResult, error)
}

type backupDeleteDriver interface {
	StartBackupDelete(context.Context, nodeproto.BackupDeleteRequest) (nodeproto.ProviderTask, error)
	FinalizeBackupDelete(context.Context, nodeproto.BackupDeleteRequest) (nodeproto.BackupDeleteResult, error)
	ReconcileBackupDelete(context.Context, nodeproto.BackupDeleteRequest) (nodeproto.BackupDeleteResult, domain.OperationState, error)
}

type backupRestoreDriver interface {
	StartRestore(context.Context, nodeproto.BackupRestoreRequest) (nodeproto.ProviderTask, error)
	FinalizeRestore(context.Context, nodeproto.BackupRestoreRequest) (nodeproto.BackupRestoreResult, error)
	ReconcileRestore(context.Context, nodeproto.BackupRestoreRequest) (nodeproto.BackupRestoreResult, domain.OperationState, error)
}

type restoreTargetStarter interface {
	PrepareRestoreTarget(context.Context, nodeproto.BackupRestoreRequest) (bool, error)
	StartRestoreTarget(context.Context, nodeproto.BackupRestoreRequest) (nodeproto.ProviderTask, error)
}

type imageImportReconciler interface {
	ReconcileImageImport(context.Context, nodeproto.ImageImportRequest) (nodeproto.ImageImportResult, domain.OperationState, error)
}

type nativeImageImporter interface {
	imageImportReconciler
	ImportImage(context.Context, nodeproto.ImageImportRequest) (nodeproto.ImageImportResult, error)
}

type pveImageImporter interface {
	imageImportReconciler
	StartImageImport(context.Context, nodeproto.ImageImportRequest) (nodeproto.ProviderTask, error)
	FinalizeImageImport(context.Context, nodeproto.ImageImportRequest) (nodeproto.ImageImportResult, error)
}

type failedImageImportDriver interface {
	ReconcileFailedImageImport(context.Context, nodeproto.ImageImportRequest) (nodeproto.ImageImportResult, domain.OperationState, error)
}

type imageDeleteDriver interface {
	StartImageDelete(context.Context, nodeproto.ImageDeleteRequest) (nodeproto.ProviderTask, error)
	ReconcileImageDelete(context.Context, nodeproto.ImageDeleteRequest) (nodeproto.ImageDeleteResult, domain.OperationState, error)
}

type pveConfigurationReader interface {
	Configuration(context.Context, nodeproto.PVEConfigurationGetRequest) (nodeproto.PVEConfigurationSnapshot, error)
}

type nativeConfigurationReader interface {
	Configuration(context.Context, nodeproto.NativeConfigurationGetRequest) (nodeproto.NativeConfigurationSnapshot, error)
}

type serverAddressReader interface {
	ServerAddresses(context.Context, nodeproto.ServerAddressesRequest) (nodeproto.ServerAddressesResponse, error)
}

type appliedHostStateRestorer interface {
	RestoreAppliedHostState(context.Context, domain.AppliedHostState) error
	OnBootGuests(context.Context) ([]provider.OnBootGuest, error)
	StartOnBootGuest(context.Context, provider.OnBootGuest, domain.AppliedHostState) error
}

type nicPolicyDriver interface {
	ApplyNICPolicies(context.Context, []domain.EffectiveNICPolicy) error
	InspectNICPolicies(context.Context, []domain.EffectiveNICPolicy) (bool, error)
}

type nativePolicyLifecycleDriver interface {
	StartLifecycleWithPolicy(context.Context, nodeproto.Method, nodeproto.ServerTarget,
		uint64, []domain.EffectiveNICPolicy) (nodeproto.ProviderTask, error)
}

type passwordResetDriver interface {
	ResetPassword(context.Context, nodeproto.PasswordResetRequest) (nodeproto.PasswordResetResult, error)
}

type meterMapper interface {
	MapMeter(context.Context, nodeproto.MeterMapRequest) (nodeproto.MeterMapping, error)
}

type usageEnforcementDriver interface {
	ApplyUsageEnforcement(context.Context, nodeproto.UsageEnforcementRequest) (nodeproto.UsageEnforcementResult, error)
	InspectUsageEnforcement(context.Context, nodeproto.UsageEnforcementRequest) (nodeproto.UsageEnforcementResult, bool, error)
}

type consoleDriver interface {
	OpenConsole(context.Context, nodeproto.ConsoleOpenRequest) (net.Conn, nodeproto.ConsoleOpenResponse, error)
}

type controlIdentity interface {
	Prepare() (controltls.PreparedHostIdentity, error)
	Install([]byte, string, string) (controltls.InstalledHostIdentity, error)
}

// Config fixes the local trust boundary and bounded concurrency.
type Config struct {
	HostID               domain.HostID
	StatePath            string
	MaintenanceKeysPath  string
	MaintenanceUID       uint32
	MaintenanceGID       int
	MaxConnections       int
	PollInterval         time.Duration
	Restart              func() error
	Remove               func(context.Context, string, string) error
	Meter                *nodemeter.Store
	Collector            *nodemeter.Collector
	DataPlane            *dataplane.Service
	MigrationPlane       *migrationplane.Service
	ControlIdentity      controlIdentity
	NetworkConfiguration *networkconfig.Manager
	HostInitialize       func(context.Context) error
	KSMPolicy            func(context.Context, *bool) (domain.HostKSMStatus, error)
	Logger               *slog.Logger
}

// Server owns the durable Node runtime. Transport authentication happens at
// the mTLS gRPC boundary before a logical connection reaches this type.
type Server struct {
	config               Config
	hostID               domain.HostID
	state                *nodestate.Store
	driver               Driver
	releases             *update.Manager
	meter                *nodemeter.Store
	collector            *nodemeter.Collector
	dataPlane            *dataplane.Service
	migrationPlane       *migrationplane.Service
	controlIdentity      controlIdentity
	networkConfiguration *networkconfig.Manager
	now                  func() time.Time
	logger               *slog.Logger
	capacity             chan struct{}
	streams              chan struct{}

	runtimeMu           sync.RWMutex
	runtime             context.Context
	controlRuntime      context.Context
	stopBusiness        func()
	removalMu           sync.Mutex
	connectionsWG       sync.WaitGroup
	connectionsClosed   bool
	policyMu            sync.Mutex
	credentialMu        sync.Mutex
	initializeMu        sync.Mutex
	nativeQuotas        map[string]nodeproto.MeterQuotaPlan
	nativeQuotaReleases map[string]struct{}
	workMu              sync.Mutex
	workspaceMu         sync.Mutex
	workspaceCleanup    *nodeproto.WorkspaceCleanupStatus
	workWG              sync.WaitGroup
	workClosed          bool
	operations          map[domain.OperationID]bool
	workSlots           [3]int
	dataActive          map[domain.OperationID]dataClaim
	work                map[domain.OperationID]operationWork
	dataCursor          domain.OperationID
	credentials         map[domain.OperationID][]byte
	ready               chan struct{}
	serveOnce           sync.Once
	operationCalls      sync.Map
}

// NewServer constructs a single-use Daemon server.
func NewServer(config Config, state *nodestate.Store, driver Driver, releases *update.Manager) (*Server, error) {
	if config.HostID <= 0 || !filepath.IsAbs(config.StatePath) ||
		!filepath.IsAbs(config.MaintenanceKeysPath) || filepath.Base(config.MaintenanceKeysPath) != "authorized_keys" ||
		state == nil || driver == nil || config.Meter == nil || config.Collector == nil || config.ControlIdentity == nil ||
		config.HostInitialize == nil || config.Logger == nil || config.MaintenanceGID < 0 ||
		config.MaxConnections < 2 || config.MaxConnections > 256 ||
		config.PollInterval < 250*time.Millisecond || config.PollInterval > time.Minute {
		return nil, fmt.Errorf("Node RPC configuration is invalid")
	}
	if (releases == nil) != (config.Restart == nil) {
		return nil, fmt.Errorf("Node release manager and restart action must be configured together")
	}
	if state.Identity().Capabilities.Has(domain.CapabilityDataTransferServe) != (config.DataPlane != nil) {
		return nil, fmt.Errorf("Node DataTransfer service does not match advertised capabilities")
	}
	if state.Identity().Profile == domain.NodeProfileNativeQEMU != (config.MigrationPlane != nil) {
		return nil, fmt.Errorf("Node live migration service does not match its profile")
	}
	server := &Server{
		config: config, hostID: config.HostID, state: state, driver: driver, releases: releases,
		meter: config.Meter, collector: config.Collector, dataPlane: config.DataPlane,
		migrationPlane: config.MigrationPlane, controlIdentity: config.ControlIdentity,
		networkConfiguration: config.NetworkConfiguration,
		now:                  time.Now, logger: config.Logger,
		capacity:     make(chan struct{}, config.MaxConnections),
		streams:      make(chan struct{}, config.MaxConnections-1),
		nativeQuotas: make(map[string]nodeproto.MeterQuotaPlan),
		operations:   make(map[domain.OperationID]bool),
		credentials:  make(map[domain.OperationID][]byte),
		ready:        make(chan struct{}),
	}
	if err := config.Collector.SetQuotaEnforcer(server); err != nil {
		return nil, err
	}
	return server, nil
}

// Ready is closed after recovery has completed and the Daemon can accept
// authenticated gRPC logical channels.
func (server *Server) Ready() <-chan struct{} { return server.ready }

// Serve resumes local work and blocks until cancellation. It has no network
// dependency: Meter collection, journal reconciliation, and DataPlane recovery
// continue while Panel is unreachable.
func (server *Server) Serve(ctx context.Context) error {
	started := false
	server.serveOnce.Do(func() { started = true })
	if !started {
		return fmt.Errorf("Node RPC server is single-use")
	}
	if err := server.state.RecoverInterruptedIntents(replayableQueuedOperation); err != nil {
		return err
	}
	if err := server.sweepOperationWorkspaces(); err != nil {
		server.logger.Error("Node operation workspace sweep failed", "error", err)
	}
	if server.networkConfiguration != nil {
		if err := server.networkConfiguration.Recover(ctx); err != nil {
			return err
		}
		if err := server.recoverNetworkConfiguration(); err != nil {
			return err
		}
	}
	for _, operation := range server.state.SuccessfulNICChanges() {
		if err := server.refreshQuotaPolicy(operation); err != nil {
			return fmt.Errorf("restore confirmed NIC quota policy: %w", err)
		}
	}
	if err := server.restoreHostState(ctx); err != nil {
		return err
	}
	reconcileContext, cancelReconcile := context.WithCancel(ctx)
	controlContext, cancelControl := context.WithCancel(ctx)
	defer cancelControl()
	server.runtimeMu.Lock()
	server.runtime = reconcileContext
	server.controlRuntime = controlContext
	server.runtimeMu.Unlock()
	if server.dataPlane != nil {
		if err := server.dataPlane.Start(reconcileContext); err != nil {
			cancelReconcile()
			return err
		}
	}
	if server.migrationPlane != nil {
		if err := server.migrationPlane.Start(reconcileContext); err != nil {
			cancelReconcile()
			if server.dataPlane != nil {
				server.dataPlane.Wait()
			}
			return err
		}
	}
	var background sync.WaitGroup
	background.Go(func() { server.runSchedules(reconcileContext) })
	background.Go(func() {
		if err := server.runOnBoot(reconcileContext); err != nil && reconcileContext.Err() == nil {
			server.logger.Error("Host startup queue stopped", "error", err)
		}
	})
	background.Add(2)
	go func() {
		defer background.Done()
		server.reconcile(reconcileContext)
	}()
	go func() {
		defer background.Done()
		if err := server.collector.Run(reconcileContext); err != nil && reconcileContext.Err() == nil {
			server.logger.Error("Node Meter collector stopped", "error", err)
		}
	}()
	stopBusiness := sync.OnceFunc(func() {
		server.workMu.Lock()
		server.workClosed = true
		server.workMu.Unlock()
		cancelReconcile()
		server.workWG.Wait()
		server.releaseOperationWork()
		if server.dataPlane != nil {
			server.dataPlane.Wait()
		}
		if server.migrationPlane != nil {
			server.migrationPlane.Wait()
		}
		background.Wait()
		server.clearInitialCredentials()
	})
	server.runtimeMu.Lock()
	server.stopBusiness = stopBusiness
	server.runtimeMu.Unlock()
	close(server.ready)
	defer func() {
		stopBusiness()
		server.workMu.Lock()
		server.connectionsClosed = true
		server.workMu.Unlock()
		cancelControl()
		server.connectionsWG.Wait()
		server.runtimeMu.Lock()
		server.runtime = nil
		server.controlRuntime = nil
		server.runtimeMu.Unlock()
	}()
	var migrationJournalFailures <-chan error
	if server.migrationPlane != nil {
		migrationJournalFailures = server.migrationPlane.JournalFailures()
	}
	select {
	case <-ctx.Done():
		return nil
	case err := <-server.state.JournalFailures():
		return fmt.Errorf("Node state journal failed: %w", err)
	case err := <-migrationJournalFailures:
		return fmt.Errorf("live migration journal failed: %w", err)
	}
}

func (server *Server) rememberInitialCredential(operationID domain.OperationID,
	credential *nodeproto.InitialCredential) bool {
	if credential == nil {
		return true
	}
	server.credentialMu.Lock()
	defer server.credentialMu.Unlock()
	// Serialize registration with erasure and re-read the durable outcome: a
	// concurrent completion may have finished since the request was accepted.
	if operation, exists := server.state.Operation(operationID); exists && operation.State.Terminal() {
		return true
	}
	if current, exists := server.credentials[operationID]; exists {
		return bytes.Equal(current, credential.Password)
	}
	if server.credentials == nil {
		server.credentials = make(map[domain.OperationID][]byte)
	}
	server.credentials[operationID] = bytes.Clone(credential.Password)
	return true
}

func (server *Server) restoreInitialCredential(operationID domain.OperationID,
	credential *nodeproto.InitialCredential) bool {
	if credential == nil {
		return true
	}
	server.credentialMu.Lock()
	defer server.credentialMu.Unlock()
	password, exists := server.credentials[operationID]
	if !exists {
		return false
	}
	credential.Password = bytes.Clone(password)
	return true
}

func (server *Server) forgetInitialCredential(operationID domain.OperationID) {
	if server.state.OperationActive(operationID) {
		return
	}
	server.credentialMu.Lock()
	defer server.credentialMu.Unlock()
	clear(server.credentials[operationID])
	delete(server.credentials, operationID)
}

func (server *Server) clearInitialCredentials() {
	server.credentialMu.Lock()
	defer server.credentialMu.Unlock()
	for operationID, password := range server.credentials {
		clear(password)
		delete(server.credentials, operationID)
	}
}

// ServeControlConnection executes one logical RPC connection received through
// an authenticated lane. Unary work is bound to the Daemon lifetime; streams
// also end when the gRPC session that carries their bytes closes.
func (server *Server) ServeControlConnection(channelContext context.Context, lane nodecontrol.Lane, connection net.Conn) {
	defer connection.Close()
	server.runtimeMu.RLock()
	daemonContext := server.controlRuntime
	server.runtimeMu.RUnlock()
	if daemonContext == nil {
		return
	}
	server.workMu.Lock()
	if server.connectionsClosed {
		server.workMu.Unlock()
		return
	}
	server.connectionsWG.Add(1)
	server.workMu.Unlock()
	defer server.connectionsWG.Done()
	stopRuntime := context.AfterFunc(daemonContext, func() { _ = connection.Close() })
	defer stopRuntime()
	_ = connection.SetReadDeadline(server.now().Add(initialReadTimeout))
	frame, err := nodeproto.ReadFrame(connection)
	if err != nil {
		return
	}
	started := server.now()
	resultCode := "completed"
	defer func() {
		server.logger.Info("Node RPC finished",
			"request_id", frame.Header.RequestID,
			"operation_id", frame.Header.OperationID,
			"method", frame.Header.Method,
			"kind", frame.Header.Kind,
			"duration", server.now().Sub(started),
			"result", resultCode,
		)
	}()
	now := server.now().UTC()
	maximumLifetime := maximumRequestLifetime
	if liveMigrationPhaseMethod(frame.Header.Method) {
		maximumLifetime = maximumMigrationLifetime
	}
	if (frame.Header.Kind != nodeproto.FrameUnaryRequest && frame.Header.Kind != nodeproto.FrameStreamOpen) || !frame.Header.Deadline.After(now) ||
		frame.Header.Deadline.After(now.Add(maximumLifetime)) || !laneAllows(lane, frame) {
		resultCode = "invalid_request"
		_ = nodeproto.WriteFrame(connection, errorResponse(frame, "invalid_request", "request kind, deadline, or lane is invalid", false))
		return
	}
	if frame.Header.Method != nodeproto.MethodHostRemovalPrepare && frame.Header.Method != nodeproto.MethodHostRemovalCommit {
		server.workMu.Lock()
		if server.workClosed {
			server.workMu.Unlock()
			return
		}
		server.workWG.Add(1)
		server.workMu.Unlock()
		defer server.workWG.Done()
		server.runtimeMu.RLock()
		daemonContext = server.runtime
		server.runtimeMu.RUnlock()
		stopBusiness := context.AfterFunc(daemonContext, func() { _ = connection.Close() })
		defer stopBusiness()
		if frame.Header.Protocol == nodeproto.ProtocolBusinessV1 && !server.state.BusinessAllowed(frame.Header.Method) {
			resultCode = "release_candidate_active"
			_ = nodeproto.WriteFrame(connection, errorResponse(frame, "release_candidate_active",
				"Node business RPC is unavailable during update or removal", true))
			return
		}
	}
	if frame.Header.Kind == nodeproto.FrameStreamOpen {
		select {
		case server.streams <- struct{}{}:
			defer func() { <-server.streams }()
		default:
			resultCode = "stream_capacity_exhausted"
			_ = nodeproto.WriteFrame(connection, errorResponse(frame, "stream_capacity_exhausted",
				"Node stream capacity is exhausted; unary control capacity remains reserved", true))
			return
		}
	}
	_ = connection.SetDeadline(frame.Header.Deadline)
	requestContext, cancel := context.WithDeadline(daemonContext, frame.Header.Deadline)
	if frame.Header.Kind == nodeproto.FrameStreamOpen {
		stopChannel := context.AfterFunc(channelContext, cancel)
		defer stopChannel()
	}
	stopInterrupt := context.AfterFunc(requestContext, func() {
		_ = connection.SetDeadline(time.Now())
	})
	defer func() {
		stopInterrupt()
		cancel()
	}()
	select {
	case server.capacity <- struct{}{}:
		defer func() { <-server.capacity }()
	case <-requestContext.Done():
		resultCode = "deadline_exceeded"
		return
	}
	if frame.Header.Kind == nodeproto.FrameStreamOpen {
		server.handleStream(requestContext, connection, frame)
		return
	}
	response := server.handleUnary(requestContext, frame)
	if response.Header.Error != nil {
		resultCode = response.Header.Error.Code
	}
	if err := nodeproto.WriteFrame(connection, response); err != nil {
		resultCode = "response_write_failed"
		return
	}
}

func laneAllows(lane nodecontrol.Lane, frame nodeproto.Frame) bool {
	switch lane {
	case nodecontrol.LaneControl:
		return frame.Header.Kind == nodeproto.FrameUnaryRequest
	case nodecontrol.LaneMeter:
		return frame.Header.Kind == nodeproto.FrameStreamOpen && frame.Header.Method == nodeproto.MethodMeterPull
	case nodecontrol.LaneConsole:
		return frame.Header.Kind == nodeproto.FrameStreamOpen && frame.Header.Method == nodeproto.MethodConsoleOpen
	case nodecontrol.LaneRelease:
		return frame.Header.Kind == nodeproto.FrameStreamOpen && frame.Header.Method == nodeproto.MethodReleaseStage
	default:
		return false
	}
}

func (server *Server) handleStream(ctx context.Context, connection net.Conn, open nodeproto.Frame) {
	switch {
	case open.Header.Protocol == nodeproto.ProtocolMaintenanceV1 && open.Header.Method == nodeproto.MethodReleaseStage:
		server.handleReleaseStream(ctx, connection, open)
	case open.Header.Protocol == nodeproto.ProtocolBusinessV1 && open.Header.Method == nodeproto.MethodMeterPull:
		server.handleMeterStream(ctx, connection, open)
	case open.Header.Protocol == nodeproto.ProtocolBusinessV1 && open.Header.Method == nodeproto.MethodConsoleOpen:
		server.handleConsoleStream(ctx, connection, open)
	default:
		_ = nodeproto.WriteFrame(connection, errorResponse(open, "capability_missing", "stream method is unavailable", false))
	}
}

func (server *Server) handleReleaseStream(ctx context.Context, connection net.Conn, open nodeproto.Frame) {
	if server.releases == nil || open.Header.StreamRole != nodeproto.StreamRoleRequest {
		_ = nodeproto.WriteFrame(connection, errorResponse(open, "capability_missing", "release staging is unavailable", false))
		return
	}
	if err := server.state.VerifyLease(open.Header.LeaseID, open.Header.LeaseToken); err != nil {
		_ = nodeproto.WriteFrame(connection, errorResponse(open, "controller_lease_invalid", "current controller lease is required", false))
		return
	}
	request, err := nodeproto.DecodePayload[nodeproto.ReleaseStageRequest](open.Payload, 1<<20)
	if err != nil || request.Validate() != nil {
		_ = nodeproto.WriteFrame(connection, errorResponse(open, "invalid_request", "release metadata is invalid", false))
		return
	}
	validator, err := nodeproto.OpenStream(open)
	if err != nil {
		_ = nodeproto.WriteFrame(connection, errorResponse(open, "invalid_request", "release stream is invalid", false))
		return
	}
	stage, err := server.releases.StartStage(request, open.Header.TotalSize)
	if err != nil {
		_ = nodeproto.WriteFrame(connection, errorResponse(open, "release_rejected", "signed release candidate was rejected", false))
		return
	}
	defer stage.Abort()
	for {
		if ctx.Err() != nil {
			return
		}
		frame, err := nodeproto.ReadFrame(connection)
		if err != nil {
			return
		}
		switch frame.Header.Kind {
		case nodeproto.FrameStreamChunk:
			if err := validator.Accept(frame); err != nil {
				_ = nodeproto.WriteFrame(connection, errorResponse(open, "invalid_request", "release stream chunk is invalid", false))
				return
			}
			if _, err := stage.Write(frame.Payload); err != nil {
				_ = nodeproto.WriteFrame(connection, errorResponse(open, "release_stage_failed", "release artifact could not be persisted", true))
				return
			}
		case nodeproto.FrameStreamClose:
			if err := validator.Close(frame); err != nil {
				_ = nodeproto.WriteFrame(connection, errorResponse(open, "invalid_request", "release stream digest is invalid", false))
				return
			}
			result, err := stage.Finish()
			if err != nil {
				_ = nodeproto.WriteFrame(connection, errorResponse(open, "release_stage_failed", "release artifact could not be committed", true))
				return
			}
			payload, err := json.Marshal(result)
			if err != nil {
				_ = nodeproto.WriteFrame(connection, errorResponse(open, "internal_error", "release result could not be encoded", true))
				return
			}
			_ = nodeproto.WriteFrame(connection, nodeproto.Frame{Header: responseHeader(open), Payload: payload})
			return
		case nodeproto.FrameCancel:
			if validator.Cancel(frame) == nil {
				_ = nodeproto.WriteFrame(connection, errorResponse(open, "stream_cancelled", "release stream was cancelled", false))
			}
			return
		default:
			_ = nodeproto.WriteFrame(connection, errorResponse(open, "invalid_request", "unexpected release stream frame", false))
			return
		}
	}
}

func (server *Server) handleMeterStream(ctx context.Context, connection net.Conn, requestFrame nodeproto.Frame) {
	if requestFrame.Header.StreamRole != nodeproto.StreamRoleRequest || requestFrame.Header.TotalSize != 0 ||
		!server.state.Identity().Capabilities.Has(domain.CapabilityMeterRead) {
		_ = nodeproto.WriteFrame(connection, errorResponse(requestFrame, "capability_missing", "Meter pull is unavailable", false))
		return
	}
	request, err := nodeproto.DecodePayload[nodeproto.MeterPullRequest](requestFrame.Payload, 64<<10)
	if err != nil || request.Validate() != nil || request.InstallationID != server.state.Identity().InstallationID {
		_ = nodeproto.WriteFrame(connection, errorResponse(requestFrame, "invalid_request", "Meter pull identity is invalid", false))
		return
	}
	raw, metadata, err := server.meter.Pull(request.AfterSequence, request.MaximumRecords, request.MaximumBytes)
	if err != nil {
		_ = nodeproto.WriteFrame(connection, errorResponse(requestFrame, "meter_unavailable", "Meter store could not be read", true))
		return
	}
	metadataRaw, err := json.Marshal(metadata)
	if err != nil || metadata.Validate() != nil {
		_ = nodeproto.WriteFrame(connection, errorResponse(requestFrame, "internal_error", "Meter metadata is invalid", false))
		return
	}
	responseOpen := nodeproto.Frame{Header: nodeproto.Header{
		Protocol: requestFrame.Header.Protocol, Kind: nodeproto.FrameStreamOpen,
		RequestID: requestFrame.Header.RequestID, OperationID: requestFrame.Header.OperationID,
		Method: requestFrame.Header.Method, Deadline: requestFrame.Header.Deadline,
		StreamID: requestFrame.Header.StreamID, StreamRole: nodeproto.StreamRoleResponse,
		TotalSize: uint64(len(raw)),
	}, Payload: metadataRaw}
	if err := nodeproto.WriteFrame(connection, responseOpen); err != nil {
		return
	}
	digest := sha256.New()
	var sequence uint64
	for offset := 0; offset < len(raw); {
		end := min(offset+(1<<20), len(raw))
		chunk := raw[offset:end]
		chunkDigest := sha256.Sum256(chunk)
		frame := nodeproto.Frame{Header: nodeproto.Header{
			Protocol: responseOpen.Header.Protocol, Kind: nodeproto.FrameStreamChunk,
			RequestID: responseOpen.Header.RequestID, OperationID: responseOpen.Header.OperationID,
			Method: responseOpen.Header.Method, Deadline: responseOpen.Header.Deadline,
			StreamID: responseOpen.Header.StreamID, StreamRole: nodeproto.StreamRoleResponse,
			Sequence: sequence, ChunkDigest: "sha256:" + hex.EncodeToString(chunkDigest[:]),
		}, Payload: chunk}
		if err := nodeproto.WriteFrame(connection, frame); err != nil {
			return
		}
		_, _ = digest.Write(chunk)
		sequence++
		offset = end
	}
	_ = nodeproto.WriteFrame(connection, nodeproto.Frame{Header: nodeproto.Header{
		Protocol: responseOpen.Header.Protocol, Kind: nodeproto.FrameStreamClose,
		RequestID: responseOpen.Header.RequestID, OperationID: responseOpen.Header.OperationID,
		Method: responseOpen.Header.Method, Deadline: responseOpen.Header.Deadline,
		StreamID: responseOpen.Header.StreamID, StreamRole: nodeproto.StreamRoleResponse,
		Sequence: sequence, FinalDigest: "sha256:" + hex.EncodeToString(digest.Sum(nil)),
	}})
}
