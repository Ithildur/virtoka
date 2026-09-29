// Package nodeproto defines the fixed Manager-to-Node protocol surface.
package nodeproto

// Protocol identifies one non-negotiated method registry.
type Protocol string

const (
	ProtocolMaintenanceV1 Protocol = "maintenance-v1"
	ProtocolBusinessV1    Protocol = "business-v1"

	// MaximumNICPolicyPayload bounds one complete Host policy rollout.
	MaximumNICPolicyPayload = 8 << 20

	// MaximumServerNormalizePayload matches the Node operation journal limit.
	MaximumServerNormalizePayload = 1 << 20
)

// Method is a compile-time Node RPC endpoint, never user-provided command text.
type Method string

const (
	MethodHello                              Method = "hello"
	MethodHealth                             Method = "health"
	MethodHostInitialize                     Method = "host.initialize"
	MethodHostKSMApply                       Method = "host.ksm.apply"
	MethodReleaseStage                       Method = "release.stage"
	MethodReleaseActivate                    Method = "release.activate"
	MethodReleaseRollback                    Method = "release.rollback"
	MethodHostIdentityStage                  Method = "host.identity.stage"
	MethodHostIdentityCommit                 Method = "host.identity.commit"
	MethodHostIdentityRevoke                 Method = "host.identity.revoke"
	MethodControlIdentityPrepare             Method = "control.identity.prepare"
	MethodControlIdentityInstall             Method = "control.identity.install"
	MethodHostRemovalPrepare                 Method = "host.removal.prepare"
	MethodHostRemovalCommit                  Method = "host.removal.commit"
	MethodLeaseAcquire                       Method = "lease.acquire"
	MethodLeaseRenew                         Method = "lease.renew"
	MethodInventoryGet                       Method = "inventory.get"
	MethodMetricsGet                         Method = "metrics.get"
	MethodProviderProbe                      Method = "provider.probe"
	MethodNativeStorageProbe                 Method = "native.storage.probe"
	MethodNativeStorageQualify               Method = "native.storage.qualify"
	MethodNativeProviderArtifactGet          Method = "native.provider_artifact.get"
	MethodNativeProviderArtifactRelease      Method = "native.provider_artifact.release"
	MethodOperationGet                       Method = "operation.get"
	MethodScheduleSync                       Method = "schedule.sync"
	MethodScheduleReceipts                   Method = "schedule.receipts"
	MethodOperationCancel                    Method = "operation.cancel"
	MethodOperationInspect                   Method = "operation.inspect"
	MethodOperationResolve                   Method = "operation.resolve"
	MethodPVEGuestLockGet                    Method = "pve.guest_lock.get"
	MethodPVEGuestUnlock                     Method = "pve.guest.unlock"
	MethodPVEVMIDNext                        Method = "pve.vmid.next"
	MethodPVEBackendLocate                   Method = "pve.backend.locate"
	MethodPVEBackendInspect                  Method = "pve.backend.inspect"
	MethodServerConfigGet                    Method = "server.configuration.get"
	MethodServerAddressesGet                 Method = "server.addresses.get"
	MethodHostNetworkApply                   Method = "host.network.apply"
	MethodNICPolicyApply                     Method = "nic.policy.apply"
	MethodNICFirewallStatus                  Method = "nic.firewall.status"
	MethodServerProvision                    Method = "server.provision"
	MethodServerImport                       Method = "server.import"
	MethodServerSuspend                      Method = "server.suspend"
	MethodServerUnsuspend                    Method = "server.unsuspend"
	MethodServerStart                        Method = "server.start"
	MethodServerShutdown                     Method = "server.shutdown"
	MethodServerPowerOff                     Method = "server.power_off"
	MethodServerReboot                       Method = "server.reboot"
	MethodServerConfigure                    Method = "server.configure"
	MethodServerNormalize                    Method = "server.normalize"
	MethodServerReinstall                    Method = "server.reinstall"
	MethodServerRescue                       Method = "server.rescue"
	MethodServerDestroy                      Method = "server.destroy"
	MethodServerMigrate                      Method = "server.migrate"
	MethodServerRebind                       Method = "server.rebind"
	MethodServerPasswordReset                Method = "server.password.reset"
	MethodServerVolumeGrow                   Method = "server.volume.grow"
	MethodServerVolumeChange                 Method = "server.volume.change"
	MethodServerNICChange                    Method = "server.nic.change"
	MethodServerMediaMount                   Method = "server.media.mount"
	MethodServerMediaEject                   Method = "server.media.eject"
	MethodBackupCreate                       Method = "backup.create"
	MethodBackupVerify                       Method = "backup.verify"
	MethodBackupDelete                       Method = "backup.delete"
	MethodBackupRestore                      Method = "backup.restore"
	MethodImageImport                        Method = "image.import"
	MethodImageDelete                        Method = "image.delete"
	MethodDataTransferPrepare                Method = "data_transfer.prepare"
	MethodDataTransferAuthorize              Method = "data_transfer.authorize"
	MethodDataTransferRun                    Method = "data_transfer.run"
	MethodDataTransferStatus                 Method = "data_transfer.status"
	MethodDataTransferSourceComplete         Method = "data_transfer.source.complete"
	MethodDataTransferDestroy                Method = "data_transfer.destroy"
	MethodNativeMigrationPreflight           Method = "native.migration.preflight"
	MethodNativeMigrationSourcePrepare       Method = "native.migration.source.prepare"
	MethodNativeMigrationDestinationPrepare  Method = "native.migration.destination.prepare"
	MethodNativeMigrationDestinationActivate Method = "native.migration.destination.activate"
	MethodNativeMigrationObserve             Method = "native.migration.observe"
	MethodNativeMigrationCleanup             Method = "native.migration.cleanup"
	MethodCrossMigrationSourcePrepare        Method = "cross.migration.source.prepare"
	MethodCrossMigrationDestinationPrepare   Method = "cross.migration.destination.prepare"
	MethodCrossMigrationDestinationActivate  Method = "cross.migration.destination.activate"
	MethodCrossMigrationObserve              Method = "cross.migration.observe"
	MethodCrossMigrationCleanup              Method = "cross.migration.cleanup"
	MethodCrossMigrationArtifactsRemove      Method = "cross.migration.artifacts.remove"
	MethodLiveMigrationTunnelPrepare         Method = "native.live_migration.tunnel.prepare"
	MethodLiveMigrationTunnelAuthorize       Method = "native.live_migration.tunnel.authorize"
	MethodLiveMigrationArtifactStage         Method = "native.live_migration.artifact.stage"
	MethodLiveMigrationSourceBegin           Method = "native.live_migration.source.begin"
	MethodLiveMigrationDestinationPrepare    Method = "native.live_migration.destination.prepare"
	MethodLiveMigrationSourcePerform         Method = "native.live_migration.source.perform"
	MethodLiveMigrationDestinationFinish     Method = "native.live_migration.destination.finish"
	MethodLiveMigrationSourceConfirm         Method = "native.live_migration.source.confirm"
	MethodLiveMigrationDestinationResume     Method = "native.live_migration.destination.resume"
	MethodLiveMigrationEndpointObserve       Method = "native.live_migration.endpoint.observe"
	MethodLiveMigrationEndpointRecover       Method = "native.live_migration.endpoint.recover"
	MethodLiveMigrationEndpointCleanup       Method = "native.live_migration.endpoint.cleanup"
	MethodMeterSourceEnsure                  Method = "meter.sources.ensure"
	MethodMeterSourceList                    Method = "meter.source.list"
	MethodMeterSourceAcknowledge             Method = "meter.source.acknowledge"
	MethodMeterBoundaryPlan                  Method = "meter.boundary.plan"
	MethodMeterSourceStop                    Method = "meter.source.stop"
	MethodMeterHistoryList                   Method = "meter.history.list"
	MethodMeterQuotaRetire                   Method = "meter.quota.retire"
	MethodMeterPull                          Method = "meter.pull"
	MethodMeterAcknowledge                   Method = "meter.acknowledge"
	MethodMeterIntegrityRecover              Method = "meter.integrity.recover"
	MethodConsoleOpen                        Method = "console.open"
	MethodConsoleCredentials                 Method = "console.credentials"
)

// StreamDirection constrains which side may send byte chunks.
type StreamDirection string

const (
	StreamNone          StreamDirection = ""
	StreamManagerToNode StreamDirection = "manager_to_node"
	StreamNodeToManager StreamDirection = "node_to_manager"
	StreamBidirectional StreamDirection = "bidirectional"
)

// MethodSpec is immutable protocol policy.
type MethodSpec struct {
	Protocol       Protocol
	Method         Method
	Stream         StreamDirection
	MaximumPayload uint32
	MaximumStream  uint64
	Privileged     bool
}

var methodRegistry = map[Protocol]map[Method]MethodSpec{
	ProtocolMaintenanceV1: {
		MethodHello:                  {Protocol: ProtocolMaintenanceV1, Method: MethodHello, MaximumPayload: 64 << 10},
		MethodHealth:                 {Protocol: ProtocolMaintenanceV1, Method: MethodHealth, MaximumPayload: 64 << 10},
		MethodHostInitialize:         {Protocol: ProtocolMaintenanceV1, Method: MethodHostInitialize, MaximumPayload: 64 << 10},
		MethodHostKSMApply:           {Protocol: ProtocolMaintenanceV1, Method: MethodHostKSMApply, MaximumPayload: 64 << 10, Privileged: true},
		MethodReleaseStage:           {Protocol: ProtocolMaintenanceV1, Method: MethodReleaseStage, Stream: StreamManagerToNode, MaximumPayload: 1 << 20, MaximumStream: 512 << 20, Privileged: true},
		MethodReleaseActivate:        {Protocol: ProtocolMaintenanceV1, Method: MethodReleaseActivate, MaximumPayload: 64 << 10, Privileged: true},
		MethodReleaseRollback:        {Protocol: ProtocolMaintenanceV1, Method: MethodReleaseRollback, MaximumPayload: 64 << 10, Privileged: true},
		MethodHostIdentityStage:      {Protocol: ProtocolMaintenanceV1, Method: MethodHostIdentityStage, MaximumPayload: 64 << 10, Privileged: true},
		MethodHostIdentityCommit:     {Protocol: ProtocolMaintenanceV1, Method: MethodHostIdentityCommit, MaximumPayload: 64 << 10, Privileged: true},
		MethodHostIdentityRevoke:     {Protocol: ProtocolMaintenanceV1, Method: MethodHostIdentityRevoke, MaximumPayload: 64 << 10, Privileged: true},
		MethodControlIdentityPrepare: {Protocol: ProtocolMaintenanceV1, Method: MethodControlIdentityPrepare, MaximumPayload: 64 << 10, Privileged: true},
		MethodControlIdentityInstall: {Protocol: ProtocolMaintenanceV1, Method: MethodControlIdentityInstall, MaximumPayload: 64 << 10, Privileged: true},
		MethodHostRemovalPrepare:     {Protocol: ProtocolMaintenanceV1, Method: MethodHostRemovalPrepare, MaximumPayload: 64 << 10, Privileged: true},
		MethodHostRemovalCommit:      {Protocol: ProtocolMaintenanceV1, Method: MethodHostRemovalCommit, MaximumPayload: 64 << 10, Privileged: true},
	},
	ProtocolBusinessV1: {
		MethodScheduleSync:              {Protocol: ProtocolBusinessV1, Method: MethodScheduleSync, MaximumPayload: 16 << 20, Privileged: true},
		MethodScheduleReceipts:          {Protocol: ProtocolBusinessV1, Method: MethodScheduleReceipts, MaximumPayload: 16 << 20, Privileged: true},
		MethodLeaseAcquire:              {Protocol: ProtocolBusinessV1, Method: MethodLeaseAcquire, MaximumPayload: 64 << 10},
		MethodLeaseRenew:                {Protocol: ProtocolBusinessV1, Method: MethodLeaseRenew, MaximumPayload: 64 << 10},
		MethodInventoryGet:              {Protocol: ProtocolBusinessV1, Method: MethodInventoryGet, MaximumPayload: 8 << 20},
		MethodMetricsGet:                {Protocol: ProtocolBusinessV1, Method: MethodMetricsGet, MaximumPayload: 8 << 20},
		MethodProviderProbe:             {Protocol: ProtocolBusinessV1, Method: MethodProviderProbe, MaximumPayload: 64 << 10},
		MethodNativeStorageProbe:        {Protocol: ProtocolBusinessV1, Method: MethodNativeStorageProbe, MaximumPayload: 64 << 10, Privileged: true},
		MethodNativeStorageQualify:      {Protocol: ProtocolBusinessV1, Method: MethodNativeStorageQualify, MaximumPayload: 64 << 10, Privileged: true},
		MethodNativeProviderArtifactGet: {Protocol: ProtocolBusinessV1, Method: MethodNativeProviderArtifactGet, MaximumPayload: 12 << 20, Privileged: true},
		MethodNativeProviderArtifactRelease: {Protocol: ProtocolBusinessV1,
			Method: MethodNativeProviderArtifactRelease, MaximumPayload: 64 << 10, Privileged: true},
		MethodOperationGet:                 {Protocol: ProtocolBusinessV1, Method: MethodOperationGet, MaximumPayload: 1 << 20},
		MethodOperationCancel:              {Protocol: ProtocolBusinessV1, Method: MethodOperationCancel, MaximumPayload: 1 << 20, Privileged: true},
		MethodOperationInspect:             {Protocol: ProtocolBusinessV1, Method: MethodOperationInspect, MaximumPayload: 64 << 10},
		MethodOperationResolve:             {Protocol: ProtocolBusinessV1, Method: MethodOperationResolve, MaximumPayload: 64 << 10, Privileged: true},
		MethodPVEGuestLockGet:              {Protocol: ProtocolBusinessV1, Method: MethodPVEGuestLockGet, MaximumPayload: 64 << 10},
		MethodPVEGuestUnlock:               {Protocol: ProtocolBusinessV1, Method: MethodPVEGuestUnlock, MaximumPayload: 64 << 10, Privileged: true},
		MethodPVEVMIDNext:                  {Protocol: ProtocolBusinessV1, Method: MethodPVEVMIDNext, MaximumPayload: 64 << 10, Privileged: true},
		MethodPVEBackendLocate:             {Protocol: ProtocolBusinessV1, Method: MethodPVEBackendLocate, MaximumPayload: 64 << 10},
		MethodPVEBackendInspect:            {Protocol: ProtocolBusinessV1, Method: MethodPVEBackendInspect, MaximumPayload: 64 << 10},
		MethodServerConfigGet:              {Protocol: ProtocolBusinessV1, Method: MethodServerConfigGet, MaximumPayload: 2 << 20},
		MethodServerAddressesGet:           {Protocol: ProtocolBusinessV1, Method: MethodServerAddressesGet, MaximumPayload: 64 << 10},
		MethodHostNetworkApply:             operationMethod(MethodHostNetworkApply),
		MethodNICPolicyApply:               {Protocol: ProtocolBusinessV1, Method: MethodNICPolicyApply, MaximumPayload: MaximumNICPolicyPayload, Privileged: true},
		MethodNICFirewallStatus:            {Protocol: ProtocolBusinessV1, Method: MethodNICFirewallStatus, MaximumPayload: 512 << 10},
		MethodServerProvision:              operationMethod(MethodServerProvision),
		MethodServerImport:                 operationMethod(MethodServerImport),
		MethodServerSuspend:                {Protocol: ProtocolBusinessV1, Method: MethodServerSuspend, MaximumPayload: 8 << 20, Privileged: true},
		MethodServerUnsuspend:              {Protocol: ProtocolBusinessV1, Method: MethodServerUnsuspend, MaximumPayload: 8 << 20, Privileged: true},
		MethodServerStart:                  {Protocol: ProtocolBusinessV1, Method: MethodServerStart, MaximumPayload: 8 << 20, Privileged: true},
		MethodServerShutdown:               operationMethod(MethodServerShutdown),
		MethodServerPowerOff:               operationMethod(MethodServerPowerOff),
		MethodServerReboot:                 {Protocol: ProtocolBusinessV1, Method: MethodServerReboot, MaximumPayload: 8 << 20, Privileged: true},
		MethodServerConfigure:              {Protocol: ProtocolBusinessV1, Method: MethodServerConfigure, MaximumPayload: 3 << 20, Privileged: true},
		MethodServerNormalize:              {Protocol: ProtocolBusinessV1, Method: MethodServerNormalize, MaximumPayload: MaximumServerNormalizePayload, Privileged: true},
		MethodServerReinstall:              operationMethod(MethodServerReinstall),
		MethodServerRescue:                 operationMethod(MethodServerRescue),
		MethodServerDestroy:                operationMethod(MethodServerDestroy),
		MethodServerMigrate:                operationMethod(MethodServerMigrate),
		MethodServerRebind:                 operationMethod(MethodServerRebind),
		MethodServerPasswordReset:          operationMethod(MethodServerPasswordReset),
		MethodServerVolumeGrow:             operationMethod(MethodServerVolumeGrow),
		MethodServerVolumeChange:           operationMethod(MethodServerVolumeChange),
		MethodServerNICChange:              operationMethod(MethodServerNICChange),
		MethodServerMediaMount:             operationMethod(MethodServerMediaMount),
		MethodServerMediaEject:             operationMethod(MethodServerMediaEject),
		MethodBackupCreate:                 {Protocol: ProtocolBusinessV1, Method: MethodBackupCreate, MaximumPayload: 3 << 20, Privileged: true},
		MethodBackupVerify:                 operationMethod(MethodBackupVerify),
		MethodBackupDelete:                 operationMethod(MethodBackupDelete),
		MethodBackupRestore:                {Protocol: ProtocolBusinessV1, Method: MethodBackupRestore, MaximumPayload: 3 << 20, Privileged: true},
		MethodImageImport:                  operationMethod(MethodImageImport),
		MethodImageDelete:                  operationMethod(MethodImageDelete),
		MethodDataTransferPrepare:          {Protocol: ProtocolBusinessV1, Method: MethodDataTransferPrepare, MaximumPayload: 1 << 20, Privileged: true},
		MethodDataTransferAuthorize:        {Protocol: ProtocolBusinessV1, Method: MethodDataTransferAuthorize, MaximumPayload: 1 << 20, Privileged: true},
		MethodDataTransferRun:              {Protocol: ProtocolBusinessV1, Method: MethodDataTransferRun, MaximumPayload: 64 << 10, Privileged: true},
		MethodDataTransferStatus:           {Protocol: ProtocolBusinessV1, Method: MethodDataTransferStatus, MaximumPayload: 64 << 10},
		MethodDataTransferSourceComplete:   {Protocol: ProtocolBusinessV1, Method: MethodDataTransferSourceComplete, MaximumPayload: 64 << 10, Privileged: true},
		MethodDataTransferDestroy:          {Protocol: ProtocolBusinessV1, Method: MethodDataTransferDestroy, MaximumPayload: 64 << 10, Privileged: true},
		MethodNativeMigrationPreflight:     {Protocol: ProtocolBusinessV1, Method: MethodNativeMigrationPreflight, MaximumPayload: 12 << 20, Privileged: true},
		MethodNativeMigrationSourcePrepare: operationMethod(MethodNativeMigrationSourcePrepare),
		MethodNativeMigrationDestinationPrepare: {Protocol: ProtocolBusinessV1,
			Method: MethodNativeMigrationDestinationPrepare, MaximumPayload: 12 << 20, Privileged: true},
		MethodNativeMigrationDestinationActivate: {Protocol: ProtocolBusinessV1,
			Method: MethodNativeMigrationDestinationActivate, MaximumPayload: 8 << 20, Privileged: true},
		MethodNativeMigrationObserve:      {Protocol: ProtocolBusinessV1, Method: MethodNativeMigrationObserve, MaximumPayload: 1 << 20},
		MethodNativeMigrationCleanup:      operationMethod(MethodNativeMigrationCleanup),
		MethodCrossMigrationSourcePrepare: operationMethod(MethodCrossMigrationSourcePrepare),
		MethodCrossMigrationDestinationPrepare: {Protocol: ProtocolBusinessV1,
			Method: MethodCrossMigrationDestinationPrepare, MaximumPayload: 4 << 20, Privileged: true},
		MethodCrossMigrationDestinationActivate: {Protocol: ProtocolBusinessV1,
			Method: MethodCrossMigrationDestinationActivate, MaximumPayload: 12 << 20, Privileged: true},
		MethodCrossMigrationObserve: {Protocol: ProtocolBusinessV1,
			Method: MethodCrossMigrationObserve, MaximumPayload: 2 << 20},
		MethodCrossMigrationCleanup: operationMethod(MethodCrossMigrationCleanup),
		MethodCrossMigrationArtifactsRemove: {Protocol: ProtocolBusinessV1,
			Method: MethodCrossMigrationArtifactsRemove, MaximumPayload: 64 << 10, Privileged: true},
		MethodLiveMigrationTunnelPrepare: {Protocol: ProtocolBusinessV1,
			Method: MethodLiveMigrationTunnelPrepare, MaximumPayload: 64 << 10, Privileged: true},
		MethodLiveMigrationTunnelAuthorize: {Protocol: ProtocolBusinessV1,
			Method: MethodLiveMigrationTunnelAuthorize, MaximumPayload: 64 << 10, Privileged: true},
		MethodLiveMigrationArtifactStage: {Protocol: ProtocolBusinessV1,
			Method: MethodLiveMigrationArtifactStage, MaximumPayload: 15 << 20, Privileged: true},
		MethodLiveMigrationSourceBegin: {Protocol: ProtocolBusinessV1,
			Method: MethodLiveMigrationSourceBegin, MaximumPayload: 12 << 20, Privileged: true},
		MethodLiveMigrationDestinationPrepare: {Protocol: ProtocolBusinessV1,
			Method: MethodLiveMigrationDestinationPrepare, MaximumPayload: 12 << 20, Privileged: true},
		MethodLiveMigrationSourcePerform: {Protocol: ProtocolBusinessV1,
			Method: MethodLiveMigrationSourcePerform, MaximumPayload: 12 << 20, Privileged: true},
		MethodLiveMigrationDestinationFinish: {Protocol: ProtocolBusinessV1,
			Method: MethodLiveMigrationDestinationFinish, MaximumPayload: 12 << 20, Privileged: true},
		MethodLiveMigrationSourceConfirm: {Protocol: ProtocolBusinessV1,
			Method: MethodLiveMigrationSourceConfirm, MaximumPayload: 12 << 20, Privileged: true},
		MethodLiveMigrationDestinationResume: {Protocol: ProtocolBusinessV1,
			Method: MethodLiveMigrationDestinationResume, MaximumPayload: 12 << 20, Privileged: true},
		MethodLiveMigrationEndpointObserve: {Protocol: ProtocolBusinessV1,
			Method: MethodLiveMigrationEndpointObserve, MaximumPayload: 8 << 20},
		MethodLiveMigrationEndpointRecover: {Protocol: ProtocolBusinessV1,
			Method: MethodLiveMigrationEndpointRecover, MaximumPayload: 8 << 20, Privileged: true},
		MethodLiveMigrationEndpointCleanup: {Protocol: ProtocolBusinessV1,
			Method: MethodLiveMigrationEndpointCleanup, MaximumPayload: 8 << 20, Privileged: true},
		MethodMeterSourceEnsure:      {Protocol: ProtocolBusinessV1, Method: MethodMeterSourceEnsure, MaximumPayload: 1 << 20, Privileged: true},
		MethodMeterSourceList:        {Protocol: ProtocolBusinessV1, Method: MethodMeterSourceList, MaximumPayload: 8 << 20},
		MethodMeterSourceAcknowledge: {Protocol: ProtocolBusinessV1, Method: MethodMeterSourceAcknowledge, MaximumPayload: 64 << 10, Privileged: true},
		MethodMeterBoundaryPlan:      {Protocol: ProtocolBusinessV1, Method: MethodMeterBoundaryPlan, MaximumPayload: 64 << 10, Privileged: true},
		MethodMeterSourceStop:        {Protocol: ProtocolBusinessV1, Method: MethodMeterSourceStop, MaximumPayload: 64 << 10, Privileged: true},
		MethodMeterHistoryList:       {Protocol: ProtocolBusinessV1, Method: MethodMeterHistoryList, MaximumPayload: 256 << 10},
		MethodMeterQuotaRetire:       {Protocol: ProtocolBusinessV1, Method: MethodMeterQuotaRetire, MaximumPayload: 64 << 10, Privileged: true},
		MethodMeterPull:              {Protocol: ProtocolBusinessV1, Method: MethodMeterPull, Stream: StreamNodeToManager, MaximumPayload: 64 << 10, MaximumStream: 64 << 20},
		MethodMeterAcknowledge:       {Protocol: ProtocolBusinessV1, Method: MethodMeterAcknowledge, MaximumPayload: 64 << 10, Privileged: true},
		MethodMeterIntegrityRecover:  {Protocol: ProtocolBusinessV1, Method: MethodMeterIntegrityRecover, MaximumPayload: 64 << 10, Privileged: true},
		MethodConsoleOpen:            {Protocol: ProtocolBusinessV1, Method: MethodConsoleOpen, Stream: StreamBidirectional, MaximumPayload: 64 << 10, MaximumStream: 64 << 20, Privileged: true},
		MethodConsoleCredentials:     {Protocol: ProtocolBusinessV1, Method: MethodConsoleCredentials, MaximumPayload: 64 << 10, Privileged: true},
	},
}

func operationMethod(method Method) MethodSpec {
	return MethodSpec{
		Protocol: ProtocolBusinessV1, Method: method,
		MaximumPayload: 1 << 20, Privileged: true,
	}
}

// LookupMethod rejects version fallback and unknown or cross-registry methods.
func LookupMethod(protocol Protocol, method Method) (MethodSpec, bool) {
	spec, exists := methodRegistry[protocol][method]
	return spec, exists
}
