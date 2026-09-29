package panel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Ithildur/EiluneKit/logging"
	"github.com/Ithildur/virtoka/internal/controltls"
	"github.com/Ithildur/virtoka/internal/credential"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodecontrol"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	platformhttp "github.com/Ithildur/virtoka/internal/panel/api"
	platformauth "github.com/Ithildur/virtoka/internal/panel/auth"
	"github.com/Ithildur/virtoka/internal/panel/backup"
	"github.com/Ithildur/virtoka/internal/panel/config"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/controlrenew"
	"github.com/Ithildur/virtoka/internal/panel/database"
	"github.com/Ithildur/virtoka/internal/panel/dispatch"
	"github.com/Ithildur/virtoka/internal/panel/enrollment"
	"github.com/Ithildur/virtoka/internal/panel/hostsync"
	"github.com/Ithildur/virtoka/internal/panel/imagecatalog"
	"github.com/Ithildur/virtoka/internal/panel/nodeclient"
	"github.com/Ithildur/virtoka/internal/panel/operationalmetrics"
	"github.com/Ithildur/virtoka/internal/panel/releaseupdate"
	"github.com/Ithildur/virtoka/internal/panel/reversedns"
	"github.com/Ithildur/virtoka/internal/panel/startup"
	"github.com/Ithildur/virtoka/internal/panel/store"
	"github.com/Ithildur/virtoka/internal/panel/update"
	"github.com/Ithildur/virtoka/internal/panel/updatecontrol"
	"github.com/Ithildur/virtoka/internal/panel/usagepull"
	"github.com/Ithildur/virtoka/internal/panel/webapp"
	"github.com/Ithildur/virtoka/internal/panel/webtls"
	"github.com/Ithildur/virtoka/internal/systemdnotify"
	"google.golang.org/grpc"
)

func serve(ctx context.Context, options options, logOutput io.Writer) (returnErr error) {
	configPath, err := config.ResolvePath(options.configPath)
	if err != nil {
		return err
	}
	configPath, err = filepath.Abs(configPath)
	if err != nil {
		return err
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	if err := backup.CheckNoPendingInstall(filepath.Dir(configPath)); err != nil {
		return err
	}
	images, err := imagecatalog.LoadConfig(imagecatalog.ConfigPath(configPath))
	if err != nil {
		return err
	}
	logger := logging.New(logging.Options{Level: cfg.Log.Level, Format: cfg.Log.Format, Writer: logOutput})
	var certificates *webtls.Manager
	if cfg.HTTP.TLSCertPath != "" {
		certificates, err = webtls.New(cfg.HTTP.TLSCertPath, cfg.HTTP.TLSKeyPath, cfg.HTTP.Origin)
		if err != nil {
			return err
		}
	}
	lock, err := acquireStateLock(cfg.Database.CredentialKeyPath)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, lock.Close()) }()
	keyring, err := credential.LoadKeyring(cfg.Database.CredentialKeyPath)
	if err != nil {
		return err
	}
	databaseConfig, err := database.ResolveConfig(cfg.Database)
	if err != nil {
		return err
	}
	pool, err := database.Open(ctx, databaseConfig, logger)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, pool.Close()) }()
	if err := database.RequireCurrent(ctx, pool.SQL()); err != nil {
		return err
	}
	platform, err := store.OpenPlatform(ctx, pool.ORM(), keyring)
	if err != nil {
		return err
	}
	if err := platform.ResumeCredentialKeyRotation(ctx, cfg.Database.CredentialKeyPath); err != nil {
		return fmt.Errorf("resume credential key rotation: %w", err)
	}
	controlFiles := controltls.Files{
		CACertificate: cfg.Control.CACertPath, CAKey: cfg.Control.CAKeyPath,
		ServerCertificate: cfg.Control.ServerCertPath, ServerKey: cfg.Control.ServerKeyPath,
	}
	if _, err := controltls.RenewServerCertificate(controlFiles, cfg.Control.ServerName, 30*24*time.Hour); err != nil {
		return err
	}
	controlTLS, err := controltls.ServerConfig(controlFiles, cfg.Control.ServerName)
	if err != nil {
		return err
	}
	controlAuthority, err := controltls.LoadAuthority(cfg.Control.CACertPath, cfg.Control.CAKeyPath)
	if err != nil {
		return err
	}
	controlRegistry, err := nodecontrol.NewRegistry(platform, logger)
	if err != nil {
		return err
	}
	defer controlRegistry.Close()
	var operational *operationalmetrics.Metrics
	if cfg.Metrics.Listen != "" {
		operational, err = operationalmetrics.New(platform, controlRegistry)
		if err != nil {
			return err
		}
	}
	controlServer, err := nodecontrol.NewGRPCServer(controlTLS, controlRegistry)
	if err != nil {
		return err
	}
	controlListener, err := net.Listen("tcp", cfg.Control.Listen)
	if err != nil {
		return fmt.Errorf("listen for Node control on %s: %w", cfg.Control.Listen, err)
	}
	defer controlListener.Close()
	controlDone := make(chan error, 1)
	go func() { controlDone <- controlServer.Serve(controlListener) }()
	controlStopped := false
	defer func() {
		if !controlStopped {
			controlServer.Stop()
			<-controlDone
		}
	}()

	leaseGuard := startup.NewLeaseGuard()
	nodeConfig := nodeclient.Config{
		CallTimeout: 30 * time.Second, StreamTimeout: 15 * time.Minute,
		LeaseTTL: 2 * time.Minute, RenewBefore: 30 * time.Second,
		OnLeaseFailure: leaseGuard.FailHost,
	}
	if operational != nil {
		nodeConfig.Observer = operational
	}
	nodes, err := nodeclient.New(platform, controlRegistry, nodeConfig)
	if err != nil {
		return err
	}
	controlRenewal, err := controlrenew.New(platform, nodes, controlRegistry,
		controlAuthority, logger, controlrenew.Config{
			ServerFiles: controlFiles, ServerName: cfg.Control.ServerName,
		})
	if err != nil {
		return err
	}
	bundleRoot, err := filepath.Abs(cfg.Release.BundleRoot)
	if err != nil {
		return err
	}
	controlCA, err := readRegular(cfg.Control.CACertPath, 1<<20)
	if err != nil {
		return err
	}
	hostPoller := hostsync.New(platform, nodes, logger)
	hostEnrollment, err := enrollment.New(platform, nodes, enrollment.Config{
		BundleRoot: bundleRoot, HTTPOrigin: cfg.HTTP.Origin,
		ProbeTimeout: 15 * time.Second, InstallTimeout: 30 * time.Minute,
		ControlAuthority: controlAuthority, ControlEndpoint: cfg.Control.Advertise,
		ControlServerName: cfg.Control.ServerName, ControlCACertificate: controlCA, Logger: logger,
		RefreshHost: hostPoller.Refresh,
	})
	if err != nil {
		return err
	}
	platformStatus, err := platform.PlatformStatus(ctx)
	if err != nil {
		return err
	}
	restorePending := platformStatus.TakeoverRequired
	releaseUpdateActive := false
	if _, err := platform.GetActiveReleaseUpdate(ctx); err == nil {
		releaseUpdateActive = true
	} else if !errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("inspect active release update: %w", err)
	}
	imageCatalog, err := imagecatalog.New(ctx, platform, logger, images)
	if err != nil {
		return err
	}
	dispatcher, err := dispatch.New(platform, nodes, images.R2BaseURL, imageCatalog.Sync)
	if err != nil {
		return err
	}
	leaseMonitor, err := startup.NewLeaseMonitor(platform, nodes, leaseGuard, logger, startup.LeaseMonitorConfig{
		Interval: 15 * time.Second, HostTimeout: 10 * time.Second, MaxConcurrency: 16,
	})
	if err != nil {
		return err
	}
	reconciler, err := startup.New(platform, dispatcher, leaseMonitor, logger)
	if err != nil {
		return err
	}
	reconcile := func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		return reconciler.Run(ctx)
	}
	deferReconciliation := releaseUpdateActive || restorePending
	if !deferReconciliation {
		if err := reconcile(ctx); err != nil {
			return fmt.Errorf("startup reconciliation: %w", err)
		}
	}
	auth, err := platformauth.New(platform, platformauth.Config{
		TokenActivityInterval: 5 * time.Minute,
	})
	if err != nil {
		return err
	}
	serverService, err := control.NewServerService(platform)
	if err != nil {
		return err
	}
	configurationService, err := control.NewConfigurationService(platform, serverService, nodes)
	if err != nil {
		return err
	}
	importService, err := control.NewImportService(platform, nodes)
	if err != nil {
		return err
	}
	resumeHosts := func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		if err := hostEnrollment.ResumeIdentityRotations(ctx); err != nil {
			logger.Warn("Host identity rotation reconciliation remains pending", "error", err)
		}
		if err := hostEnrollment.ResumeHostRemovals(ctx); err != nil {
			logger.Warn("Host removal reconciliation remains pending", "error", err)
		}
	}
	if !deferReconciliation {
		resumeHosts(ctx)
	}
	usagePoller := usagepull.New(platform, nodes, logger)
	reverseDNSLocks := new(reversedns.AssignmentLocks)
	background, err := newBackgroundWorkers(platform, nodes, logger, usagePoller, reverseDNSLocks)
	if err != nil {
		return err
	}
	nodeUpdateWorker := releaseupdate.New(platform, nodes, logger, bundleRoot)
	updateServer, err := updatecontrol.New(platform, logger, updatecontrol.Config{
		SocketPath: "/run/virtoka/update.sock", StagingRoot: "/var/lib/virtoka-update/staging",
		PanelBinaryPath: "/opt/virtoka/current/panel", Runtime: cfg,
	})
	if err != nil {
		return err
	}
	consoleService, err := control.NewConsoleService(platform,
		func(ctx context.Context, hostID domain.HostID, request nodeproto.ConsoleOpenRequest) (control.ConsoleRelay, nodeproto.ConsoleOpenResponse, error) {
			return nodes.OpenConsole(ctx, hostID, request)
		}, func(ctx context.Context, hostID domain.HostID, request nodeproto.ConsoleOpenRequest) (nodeproto.ConsoleOpenResponse, error) {
			var response nodeproto.ConsoleOpenResponse
			err := nodes.Call(ctx, hostID, nodeproto.ProtocolBusinessV1, nodeproto.MethodConsoleCredentials, "", request, &response)
			return response, err
		})
	if err != nil {
		return err
	}
	var startupReady atomic.Bool
	readyCheck := func(ctx context.Context) error {
		if !startupReady.Load() {
			return fmt.Errorf("Panel runtime startup is incomplete")
		}
		if err := leaseGuard.Check(); err != nil {
			return err
		}
		if err := platform.CheckWriteReady(ctx); err != nil {
			return err
		}
		if certificates != nil {
			return certificates.Health(time.Now().UTC())
		}
		return nil
	}
	panelUpdates, err := update.New(update.ProductionConfig(configPath))
	if err != nil {
		return err
	}
	operations, err := control.NewOperationService(platform, serverService, nodes)
	if err != nil {
		return err
	}
	management, err := control.NewManagementService(platform, reverseDNSLocks)
	if err != nil {
		return err
	}
	notifications, err := control.NewNotificationService(platform)
	if err != nil {
		return err
	}
	api, err := platformhttp.New(logger, platformhttp.Dependencies{
		Store: platform, Auth: auth, Servers: serverService, Configurations: configurationService,
		Importer: importService, Operations: operations, Management: management, Notifications: notifications,
		Console: consoleService, Hosts: hostPoller, MeterAudit: usagePoller, Enrollment: hostEnrollment, Connections: controlRegistry,
		PanelUpdates: panelUpdates, ImageCatalog: imageCatalog,
	}, platformhttp.Options{
		CredentialKeyPath: cfg.Database.CredentialKeyPath,
		Origin:            cfg.HTTP.Origin, TrustedProxies: cfg.HTTP.TrustedProxyPrefixes(), MaxBodyBytes: maximumHTTPBody, Ready: readyCheck,
	})
	if err != nil {
		return err
	}
	apiHandler := api.Handler()
	if operational != nil {
		apiHandler = operational.InstrumentHTTP(apiHandler)
	}
	if _, err := platform.Appearance(ctx); err != nil {
		return fmt.Errorf("load site appearance: %w", err)
	}
	handler, err := webapp.New(cfg.HTTP.StaticDir, apiHandler, platform.Appearance)
	if err != nil {
		return err
	}
	scheduler, err := dispatch.NewScheduler(platform, dispatcher, logger, dispatch.SchedulerConfig{
		Global: 32, PerProvider: 16, PerHost: 4, PollEvery: time.Second, ScanLimit: 256,
		Writable:     readyCheck,
		HostWritable: leaseGuard.CheckHost,
		PerMethod: map[domain.OperationType]int{
			domain.OperationTypeServerProvision: 4,
			domain.OperationTypeServerDestroy:   4,
			domain.OperationTypeServerMigrate:   2,
		},
		PerHostMethod: map[domain.OperationType]int{
			// Temporary blocks and other system rules share one writer per Host.
			// Tenant rules use their own slot.
			domain.OperationTypeHostNICPolicyApply: 1,
		},
	})
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", cfg.HTTP.Listen)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.HTTP.Listen, err)
	}
	defer listener.Close()
	httpServer := &http.Server{
		Handler: handler, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 32 << 10,
	}
	if certificates != nil {
		httpServer.TLSConfig = certificates.Config()
	}
	var metricsListener net.Listener
	var metricsServer *http.Server
	if operational != nil {
		metricsListener, err = net.Listen("tcp", cfg.Metrics.Listen)
		if err != nil {
			return fmt.Errorf("listen for operational metrics on %s: %w", cfg.Metrics.Listen, err)
		}
		defer metricsListener.Close()
		metricsServer = &http.Server{
			Handler: operational.Handler(), ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second,
			IdleTimeout: time.Minute, MaxHeaderBytes: 8 << 10,
		}
	}
	runtimeContext, cancelRuntime := context.WithCancel(ctx)
	defer cancelRuntime()
	reloadDone := make(chan struct{})
	if certificates == nil {
		close(reloadDone)
	} else {
		reloadSignals := make(chan os.Signal, 1)
		signal.Notify(reloadSignals, syscall.SIGHUP)
		defer signal.Stop(reloadSignals)
		go func() {
			defer close(reloadDone)
			for {
				select {
				case <-runtimeContext.Done():
					return
				case <-reloadSignals:
					if reloadErr := certificates.Reload(); reloadErr != nil {
						logger.Error("TLS certificate reload failed", "error", reloadErr)
					} else {
						logger.Info("TLS certificate reloaded")
					}
				}
			}
		}()
	}
	type runtimeResult struct {
		name string
		err  error
	}
	preReadyWorkers := []runtimeWorker{
		{name: "Operation scheduler", run: scheduler.Run},
		{name: "Controller lease monitor", run: leaseMonitor.Run},
		{name: "Host sync", run: hostPoller.Run},
		periodicWorker("Control certificate renewal", 6*time.Hour, controlRenewal.RunPass),
	}
	preReadyWorkers = append(preReadyWorkers, background...)
	preReadyWorkers = append(preReadyWorkers, runtimeWorker{name: "Image subscriptions", run: imageCatalog.Run})
	postReadyWorkers := []runtimeWorker{
		{name: "Node release delivery", run: nodeUpdateWorker.Run},
	}
	takeoverReady := make(chan struct{})
	if !restorePending {
		close(takeoverReady)
	}
	startupDone := make(chan struct{})
	runtimeDone := make(chan runtimeResult, len(preReadyWorkers)+len(postReadyWorkers)+2)
	runtimeWorkerCount := 0
	startRuntimeWorkers := func(workers []runtimeWorker, gate <-chan struct{}) {
		runtimeWorkerCount += len(workers)
		for _, worker := range workers {
			go func() {
				if gate != nil {
					select {
					case <-gate:
					case <-runtimeContext.Done():
						runtimeDone <- runtimeResult{name: worker.name, err: runtimeContext.Err()}
						return
					}
				}
				runtimeDone <- runtimeResult{name: worker.name, err: worker.run(runtimeContext)}
			}()
		}
	}
	startRuntimeWorkers(preReadyWorkers, takeoverReady)
	startRuntimeWorkers(postReadyWorkers, startupDone)
	startRuntimeWorkers([]runtimeWorker{{name: "Update control", run: updateServer.Run}}, nil)
	serverDone := make(chan error, 1)
	go func() {
		if certificates != nil {
			serverDone <- httpServer.ServeTLS(listener, "", "")
		} else {
			serverDone <- httpServer.Serve(listener)
		}
	}()
	var metricsDone <-chan error
	if metricsServer != nil {
		results := make(chan error, 1)
		metricsDone = results
		go func() { results <- metricsServer.Serve(metricsListener) }()
	}
	serverStopped := false
	metricsStopped := false
	runtimeStopped := 0
	defer func() {
		cancelRuntime()
		controlRegistry.Close()
		controlGraceful := make(chan struct{})
		go func() {
			controlServer.GracefulStop()
			close(controlGraceful)
		}()
		select {
		case <-controlGraceful:
		case <-time.After(shutdownTimeout):
			controlServer.Stop()
			<-controlGraceful
		}
		if !controlStopped {
			controlErr := <-controlDone
			controlStopped = true
			if controlErr != nil && !errors.Is(controlErr, net.ErrClosed) && !errors.Is(controlErr, grpc.ErrServerStopped) {
				returnErr = errors.Join(returnErr, fmt.Errorf("Node control gRPC server: %w", controlErr))
			}
		}
		<-reloadDone
		shutdownContext, cancelShutdown := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
		var metricsShutdownErr error
		if metricsServer != nil {
			metricsShutdownErr = metricsServer.Shutdown(shutdownContext)
		}
		shutdownErr := httpServer.Shutdown(shutdownContext)
		cancelShutdown()
		if metricsServer != nil && !metricsStopped {
			metricsErr := <-metricsDone
			if !errors.Is(metricsErr, http.ErrServerClosed) {
				returnErr = errors.Join(returnErr, fmt.Errorf("operational metrics server: %w", metricsErr))
			}
		}
		if !serverStopped {
			serverErr := <-serverDone
			if !errors.Is(serverErr, http.ErrServerClosed) {
				returnErr = errors.Join(returnErr, serverErr)
			}
		}
		runtimeShutdown := time.NewTimer(shutdownTimeout)
		defer runtimeShutdown.Stop()
		for runtimeStopped < runtimeWorkerCount {
			select {
			case result := <-runtimeDone:
				runtimeStopped++
				if !errors.Is(result.err, context.Canceled) {
					returnErr = errors.Join(returnErr, fmt.Errorf("%s: %w", result.name, result.err))
				}
			case <-runtimeShutdown.C:
				returnErr = errors.Join(returnErr, fmt.Errorf("%d runtime workers did not stop within %s",
					runtimeWorkerCount-runtimeStopped, shutdownTimeout))
				runtimeStopped = runtimeWorkerCount
			}
		}
		returnErr = errors.Join(returnErr, shutdownErr, metricsShutdownErr)
	}()
	select {
	case <-updateServer.Ready():
	case <-ctx.Done():
		return ctx.Err()
	case controlErr := <-controlDone:
		controlStopped = true
		return fmt.Errorf("Node control gRPC server stopped during startup: %w", controlErr)
	case serverErr := <-serverDone:
		serverStopped = true
		return fmt.Errorf("HTTP server stopped during startup: %w", serverErr)
	case metricsErr := <-metricsDone:
		metricsStopped = true
		return fmt.Errorf("operational metrics server stopped during startup: %w", metricsErr)
	case result := <-runtimeDone:
		runtimeStopped++
		return fmt.Errorf("%s stopped during startup: %w", result.name, result.err)
	}
	if restorePending {
		// HTTP/control availability must survive an offline Host. Business
		// readiness and the operational workers remain closed until takeover.
		if err := systemdnotify.Ready("Panel recovery available; restore takeover pending"); err != nil {
			return err
		}
	}
	completeStartup := func(ctx context.Context) error {
		if restorePending {
			if err := awaitRestoreTakeover(ctx, platform, nodes, hostEnrollment, logger); err != nil {
				return err
			}
			close(takeoverReady)
		}
		updateContext, cancelUpdate := context.WithTimeout(ctx, 15*time.Minute)
		err := resumeReleaseUpdate(updateContext, platform, cfg.Release.BundleRoot)
		cancelUpdate()
		if err != nil {
			return fmt.Errorf("release update remains in maintenance: %w", err)
		}
		if deferReconciliation {
			if _, err := platform.GetActiveReleaseUpdate(ctx); errors.Is(err, store.ErrNotFound) {
				if err := reconcile(ctx); err != nil {
					return fmt.Errorf("post-update startup reconciliation: %w", err)
				}
				resumeHosts(ctx)
			} else if err != nil {
				return fmt.Errorf("inspect post-update release journal: %w", err)
			}
		}
		startupReady.Store(true)
		if err := systemdnotify.Ready("Panel runtime ready"); err != nil {
			return err
		}
		close(startupDone)
		logger.Info(productName+" ready", "listen", cfg.HTTP.Listen, "origin", cfg.HTTP.Origin)
		<-ctx.Done()
		return ctx.Err()
	}
	startRuntimeWorkers([]runtimeWorker{{name: "Startup reconciliation", run: completeStartup}}, nil)

	select {
	case <-ctx.Done():
	case controlErr := <-controlDone:
		controlStopped = true
		if !errors.Is(controlErr, net.ErrClosed) && !errors.Is(controlErr, grpc.ErrServerStopped) {
			returnErr = fmt.Errorf("Node control gRPC server: %w", controlErr)
		}
	case err = <-serverDone:
		serverStopped = true
		if !errors.Is(err, http.ErrServerClosed) {
			returnErr = fmt.Errorf("HTTP server: %w", err)
		}
	case err = <-metricsDone:
		metricsStopped = true
		if !errors.Is(err, http.ErrServerClosed) {
			returnErr = fmt.Errorf("operational metrics server: %w", err)
		}
	case result := <-runtimeDone:
		runtimeStopped = 1
		if !errors.Is(result.err, context.Canceled) {
			returnErr = fmt.Errorf("%s: %w", result.name, result.err)
		}
	}
	return returnErr
}
