package domain

import "github.com/invopop/jsonschema"

// JSONSchema describes the declared Action values on the HTTP boundary.
func (Action) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{ActionBackupCreate, ActionBackupDelete, ActionBackupPlanAssign, ActionBackupRead, ActionBackupRestore, ActionBackupSchedule, ActionServerAddressRead, ActionServerConfigure, ActionServerConsole, ActionServerCredentialRead, ActionServerDestroy, ActionServerDestructiveLock, ActionServerFirewall, ActionServerInstall, ActionServerMediaEject, ActionServerMediaMount, ActionServerMetricsRead, ActionServerMigrate, ActionServerMigrateFinish, ActionServerNICCreate, ActionServerNICDelete, ActionServerNICReaddress, ActionServerNICUpdate, ActionServerPasswordReset, ActionServerPowerOff, ActionServerRead, ActionServerReboot, ActionServerReinstall, ActionServerRescueEnter, ActionServerRescueExit, ActionServerReverseDNS, ActionServerShutdown, ActionServerStart, ActionServerSuspend, ActionServerUnsuspend, ActionServerUsageRead, ActionServerVolumeAttach, ActionServerVolumeCreate, ActionServerVolumeDelete, ActionServerVolumeDetach, ActionServerVolumeGrow}}
}

// JSONSchema describes the declared AddressAssignmentMode values on the HTTP boundary.
func (AddressAssignmentMode) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{AddressAssignmentIndividual, AddressAssignmentWhole24}}
}

// JSONSchema describes the declared AdministrativeState values on the HTTP boundary.
func (AdministrativeState) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{AdministrativeStateEnabled, AdministrativeStateHeld}}
}

// JSONSchema describes the declared AllocationLifecycle values on the HTTP boundary.
func (AllocationLifecycle) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{AllocationActive, AllocationReleased, AllocationReserved}}
}

// JSONSchema describes the declared AuditResult values on the HTTP boundary.
func (AuditResult) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{AuditAccepted, AuditDenied, AuditFailed, AuditResolved, AuditSucceeded}}
}

// JSONSchema describes the declared BackendClassification values on the HTTP boundary.
func (BackendClassification) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{BackendBound, BackendConflict, BackendDrift, BackendMissing, BackendUnclaimed}}
}

// JSONSchema describes the declared BackendDriftKind values on the HTTP boundary.
func (BackendDriftKind) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{BackendDriftCanonicalConfig, BackendDriftCompatibleConfig, BackendDriftPlacement, BackendDriftStorageObject, BackendDriftUnknownProviderConfig}}
}

// JSONSchema describes the declared BackupConsistency values on the HTTP boundary.
func (BackupConsistency) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{BackupCrashConsistent, BackupGuestFrozen}}
}

// JSONSchema describes the declared BackupConsistencyFailure values on the HTTP boundary.
func (BackupConsistencyFailure) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{BackupConsistencyAllowCrashConsistent, BackupConsistencyFail}}
}

// JSONSchema describes the declared BackupHealth values on the HTTP boundary.
func (BackupHealth) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{BackupHealthCorrupt, BackupHealthHealthy, BackupHealthMissing, BackupHealthPending}}
}

// JSONSchema describes the declared BackupMethod values on the HTTP boundary.
func (BackupMethod) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{BackupMethodFull, BackupMethodIncremental}}
}

// JSONSchema describes the declared BackupRepositoryCredentialKind values on the HTTP boundary.
func (BackupRepositoryCredentialKind) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{BackupRepositoryCredentialDataKey, BackupRepositoryCredentialNone, BackupRepositoryCredentialPBSAndKey, BackupRepositoryCredentialPBSToken}}
}

// JSONSchema describes the declared BackupRestorePolicy values on the HTTP boundary.
func (BackupRestorePolicy) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{BackupRestoreReplaceAll}}
}

// JSONSchema describes the declared BackupScheduleSource values on the HTTP boundary.
func (BackupScheduleSource) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{BackupScheduleCustomer, BackupSchedulePlanDefault}}
}

// JSONSchema describes the declared BackupState values on the HTTP boundary.
func (BackupState) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{BackupStateCreating, BackupStateDeleting, BackupStateFailed, BackupStateMissing, BackupStateReady}}
}

// JSONSchema describes the declared Capability values on the HTTP boundary.
func (Capability) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{CapabilityBackupCreate, CapabilityBackupDelete, CapabilityBackupRestore, CapabilityDataTransferServe, CapabilityImageDelete, CapabilityImageImport, CapabilityInventoryRead, CapabilityMediaRead, CapabilityMediaWrite, CapabilityMeterRead, CapabilityMetricsRead, CapabilityNetworkRead, CapabilityNetworkWrite, CapabilityServerAddressRead, CapabilityServerConfigure, CapabilityServerConsole, CapabilityServerDestroy, CapabilityServerUnlock, CapabilityServerImport, CapabilityServerMigrate, CapabilityServerPasswordReset, CapabilityServerPowerOff, CapabilityServerProvision, CapabilityServerReboot, CapabilityServerReinstall, CapabilityServerRescue, CapabilityServerShutdown, CapabilityServerStart, CapabilityServerSuspend, CapabilityServerUnsuspend, CapabilityStorageWrite, CapabilityUsageEnforce}}
}

// JSONSchema describes the declared CatalogImageKind values on the HTTP boundary.
func (CatalogImageKind) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{CatalogImageKindBootable, CatalogImageKindInstallMedia}}
}

// JSONSchema describes the declared ConfigurationEffect values on the HTTP boundary.
func (ConfigurationEffect) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{ConfigurationEffectLive, ConfigurationEffectRebootRequired, ConfigurationEffectStopRequired}}
}

// JSONSchema describes the declared CounterBoundary values on the HTTP boundary.
func (CounterBoundary) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{CounterBoundaryCycle, CounterBoundaryHostRestart, CounterBoundaryInterface, CounterBoundaryMigration, CounterBoundaryNodeUpdate, CounterBoundaryNone, CounterBoundaryServerStop, CounterBoundarySourceStart}}
}

// JSONSchema describes the declared EmergencyNetworkBlockState values on the HTTP boundary.
func (EmergencyNetworkBlockState) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{EmergencyBlockActive, EmergencyBlockExpired, EmergencyBlockPending, EmergencyBlockRevoked}}
}

// JSONSchema describes the declared EmergencyNetworkEnforcementState values on the HTTP boundary.
func (EmergencyNetworkEnforcementState) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{EmergencyNetworkEnforcementEnforced, EmergencyNetworkEnforcementNotEnforced, EmergencyNetworkEnforcementPending}}
}

// JSONSchema describes the declared EmergencyNetworkScope values on the HTTP boundary.
func (EmergencyNetworkScope) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{EmergencyScopeGlobal, EmergencyScopeHost, EmergencyScopeNIC, EmergencyScopeNetwork, EmergencyScopeProvider, EmergencyScopeServer}}
}

// JSONSchema describes the declared FTPSTLSMode values on the HTTP boundary.
func (FTPSTLSMode) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{FTPSTLSExplicit, FTPSTLSImplicit}}
}

// JSONSchema describes the declared FirewallPolicyScope values on the HTTP boundary.
func (FirewallPolicyScope) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{FirewallPolicyHost, FirewallPolicyNIC, FirewallPolicyNetwork, FirewallPolicyServer}}
}

// JSONSchema describes the declared GroupInvitationState values on the HTTP boundary.
func (GroupInvitationState) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{GroupInvitationAccepted, GroupInvitationExpired, GroupInvitationPending, GroupInvitationRejected, GroupInvitationRevoked}}
}

// JSONSchema describes the declared GroupLifecycle values on the HTTP boundary.
func (GroupLifecycle) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{GroupLifecycleActive, GroupLifecycleClosed, GroupLifecycleClosing, GroupLifecycleOwnerUnavailable}}
}

// JSONSchema describes the declared GroupRole values on the HTTP boundary.
func (GroupRole) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{GroupRoleAdmin, GroupRoleMember, GroupRoleOwner}}
}

// JSONSchema describes the declared GuestOSFamily values on the HTTP boundary.
func (GuestOSFamily) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{GuestOSLinux, GuestOSWindows}}
}

// JSONSchema describes the declared HealthState values on the HTTP boundary.
func (HealthState) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{HealthBacklogged, HealthFailed, HealthMismatch, HealthReady, HealthUnknown, HealthUnreachable, HealthUnsynchronized}}
}

// JSONSchema describes the declared HostKeyState values on the HTTP boundary.
func (HostKeyState) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{HostKeyChangePending, HostKeyConfirmed, HostKeyPendingConfirmation, HostKeyUnprobed}}
}

// JSONSchema describes the declared HostLifecycle values on the HTTP boundary.
func (HostLifecycle) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{HostLifecycleEnrolled, HostLifecyclePending, HostLifecycleRemoved}}
}

// JSONSchema describes the declared IPAllocationMode values on the HTTP boundary.
func (IPAllocationMode) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{IPAllocationAddress, IPAllocationPrefixDelegation}}
}

// JSONSchema describes the declared ImageLifecycle values on the HTTP boundary.
func (ImageLifecycle) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{ImageLifecycleActive, ImageLifecycleRetired}}
}

// JSONSchema describes the declared MailDriver values on the HTTP boundary.
func (MailDriver) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{MailDriverDisabled, MailDriverSMTP, MailDriverSendmail}}
}

// JSONSchema describes the declared MailTLSMode values on the HTTP boundary.
func (MailTLSMode) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{MailTLSImplicit, MailTLSNone, MailTLSStartTLS}}
}

// JSONSchema describes the declared MarkerState values on the HTTP boundary.
func (MarkerState) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{MarkerStateAbsent, MarkerStateConflict, MarkerStateValid}}
}

// JSONSchema describes the declared MediaAssignmentState values on the HTTP boundary.
func (MediaAssignmentState) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{MediaAssignmentEjected, MediaAssignmentEjecting, MediaAssignmentFailed, MediaAssignmentMounted, MediaAssignmentMounting, MediaAssignmentUncertain}}
}

// JSONSchema describes the declared MeterCalibrationID values on the HTTP boundary.
func (MeterCalibrationID) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{MeterCalibrationNativeQEMUTapBridge, MeterCalibrationPVELXCVethBridge, MeterCalibrationPVEQEMUTapBridge}}
}

// JSONSchema describes the declared MetricResolution values on the HTTP boundary.
func (MetricResolution) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{MetricResolutionDay, MetricResolutionHour, MetricResolutionRaw}}
}

// JSONSchema describes the declared MetricScope values on the HTTP boundary.
func (MetricScope) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{MetricScopeHost, MetricScopeServer}}
}

// JSONSchema describes the declared MigrationAutoStart values on the HTTP boundary.
func (MigrationAutoStart) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{MigrationAutoStartFailed, MigrationAutoStartSucceeded}}
}

// JSONSchema describes the declared MigrationMode values on the HTTP boundary.
func (MigrationMode) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{MigrationCold, MigrationHybrid, PVEMigrationOffline, PVEMigrationOnline, PVEMigrationRestart}}
}

// JSONSchema describes the declared NICPolicyAction values on the HTTP boundary.
func (NICPolicyAction) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{NICPolicyAllow, NICPolicyDeny}}
}

// JSONSchema describes the declared NICPolicyDirection values on the HTTP boundary.
func (NICPolicyDirection) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{NICPolicyEgress, NICPolicyIngress}}
}

// JSONSchema describes the declared NICPolicyFamily values on the HTTP boundary.
func (NICPolicyFamily) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{NICPolicyIPv4, NICPolicyIPv6}}
}

// JSONSchema describes the declared NICPolicyProtocol values on the HTTP boundary.
func (NICPolicyProtocol) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{NICProtocolAny, NICProtocolICMP, NICProtocolICMPv6, NICProtocolTCP, NICProtocolUDP}}
}

// JSONSchema describes the declared NativeBootDevice values on the HTTP boundary.
func (NativeBootDevice) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{NativeBootMedia, NativeBootSystemDisk}}
}

// JSONSchema describes the declared NativeConfigDriftState values on the HTTP boundary.
func (NativeConfigDriftState) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{NativeConfigDriftDetected, NativeConfigDriftInSync, NativeConfigDriftStale, NativeConfigDriftUnobserved}}
}

// JSONSchema describes the declared NativeConfigTrackingPolicy values on the HTTP boundary.
func (NativeConfigTrackingPolicy) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{NativeConfigFollowHostSafe, NativeConfigPinned}}
}

// JSONSchema describes the declared NativeConfigurationAuthority values on the HTTP boundary.
func (NativeConfigurationAuthority) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{NativeConfigurationPanel, NativeConfigurationProvider}}
}

// JSONSchema describes the declared NativeManagementLevel values on the HTTP boundary.
func (NativeManagementLevel) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{NativeManagementCanonical, NativeManagementCompatible, NativeManagementPreservedOnly}}
}

// JSONSchema describes the declared NativeMeterPointState values on the HTTP boundary.
func (NativeMeterPointState) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{NativeMeterPointBlocked, NativeMeterPointPending, NativeMeterPointReady}}
}

// JSONSchema describes the declared NativeMigrationResolveDecision values on the HTTP boundary.
func (NativeMigrationResolveDecision) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{NativeMigrationKeepDestination, NativeMigrationKeepSource}}
}

// JSONSchema describes the declared NativeNormalizationConverter values on the HTTP boundary.
func (NativeNormalizationConverter) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{NativeNormalizeConsoleProxy, NativeNormalizeDiskPolicy, NativeNormalizeImageFormat, NativeNormalizeNICSecurity, NativeNormalizeStableNICTarget, NativeTakeoverConfiguration}}
}

// JSONSchema describes the declared NativeNormalizationDowntime values on the HTTP boundary.
func (NativeNormalizationDowntime) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{NativeNormalizationCleanStop, NativeNormalizationOnline}}
}

// JSONSchema describes the declared NativeNormalizationEvidenceKind values on the HTTP boundary.
func (NativeNormalizationEvidenceKind) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{NativeEvidenceConsoleLocal, NativeEvidenceDynamicTarget, NativeEvidenceHostCapability, NativeEvidenceNICSecurity, NativeEvidenceProviderConfig, NativeEvidenceStorage, NativeEvidenceVolume}}
}

// JSONSchema describes the declared NativeNormalizationMode values on the HTTP boundary.
func (NativeNormalizationMode) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{NativeNormalizationConvert, NativeNormalizationTakeover}}
}

// JSONSchema describes the declared NativeNormalizationPlanState values on the HTTP boundary.
func (NativeNormalizationPlanState) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{NativeNormalizationApplied, NativeNormalizationExpired, NativeNormalizationPrepared, NativeNormalizationSubmitted}}
}

// JSONSchema describes the declared NativeNormalizationValidation values on the HTTP boundary.
func (NativeNormalizationValidation) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{NativeNormalizationProviderReadback, NativeNormalizationVolumeDigest}}
}

// JSONSchema describes the declared NativeSourceExpressionState values on the HTTP boundary.
func (NativeSourceExpressionState) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{NativeSourceExpressionPlatformExplicit, NativeSourceExpressionTrustedImport, NativeSourceExpressionUnavailable}}
}

// JSONSchema describes the declared NetworkKind values on the HTTP boundary.
func (NetworkKind) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{NetworkKindManagement, NetworkKindPrivate, NetworkKindPublic, NetworkKindTransfer}}
}

// JSONSchema describes the declared NetworkTopology values on the HTTP boundary.
func (NetworkTopology) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{NetworkTopologyBridge, NetworkTopologyRouted, NetworkTopologyVLANTrunk}}
}

// JSONSchema describes the declared NodeProfile values on the HTTP boundary.
func (NodeProfile) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{NodeProfileNativeQEMU, NodeProfilePVE}}
}

// JSONSchema describes the declared ObjectEndpointCredentialKind values on the HTTP boundary.
func (ObjectEndpointCredentialKind) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{ObjectEndpointCredentialNone, ObjectEndpointCredentialS3AccessKey, ObjectEndpointCredentialSSHPrivateKey, ObjectEndpointCredentialUsernamePassword}}
}

// JSONSchema describes the declared ObjectEndpointDriver values on the HTTP boundary.
func (ObjectEndpointDriver) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{ObjectEndpointFTPS, ObjectEndpointLocalMount, ObjectEndpointRsyncSSH, ObjectEndpointS3, ObjectEndpointSFTP, ObjectEndpointWebDAV}}
}

// JSONSchema describes the declared OperationSecretPurpose values on the HTTP boundary.
func (OperationSecretPurpose) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{OperationSecretBackupRepository, OperationSecretCloudInit, OperationSecretConsole, OperationSecretImageSource, OperationSecretInitialCredential, OperationSecretPasswordReset, OperationSecretRescueCredential}}
}

// JSONSchema describes the declared OperationState values on the HTTP boundary.
func (OperationState) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{OperationStateCancelRequested, OperationStateCancelled, OperationStateFailed, OperationStateQueued, OperationStateRunning, OperationStateSucceeded, OperationStateUncertain}}
}

// JSONSchema describes the declared OperationType values on the HTTP boundary.
func (OperationType) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{OperationTypeBackupCreate, OperationTypeBackupDelete, OperationTypeBackupRestore, OperationTypeBackupVerify, OperationTypeHostIdentityRotate, OperationTypeHostNICPolicyApply, OperationTypeHostNetworkApply, OperationTypeHostRemove, OperationTypeHostWorkspaceCleanup, OperationTypeImageDelete, OperationTypeImageImport, OperationTypeReleaseUpdate, OperationTypeServerConfigure, OperationTypeServerDestroy, OperationTypeServerUnlock, OperationTypeServerImport, OperationTypeServerMediaEject, OperationTypeServerMediaMount, OperationTypeServerMigrate, OperationTypeServerMigrateFinish, OperationTypeServerMigrateResolve, OperationTypeServerNICChange, OperationTypeServerNormalize, OperationTypeServerPasswordReset, OperationTypeServerPowerOff, OperationTypeServerPreallocate, OperationTypeServerProvision, OperationTypeServerRebind, OperationTypeServerReboot, OperationTypeServerReinstall, OperationTypeServerRescueEnter, OperationTypeServerRescueExit, OperationTypeServerShutdown, OperationTypeServerStart, OperationTypeServerSuspend, OperationTypeServerUnsuspend, OperationTypeServerVolumeChange, OperationTypeServerVolumeGrow, OperationTypeUsageFinalize}}
}

// JSONSchema describes the declared PVEGuestType values on the HTTP boundary.
func (PVEGuestType) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{PVEGuestTypeLXC, PVEGuestTypeQEMU}}
}

// JSONSchema describes the declared PlanLifecycle values on the HTTP boundary.
func (PlanLifecycle) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{PlanLifecycleActive, PlanLifecycleRetired}}
}

// JSONSchema describes the declared PowerState values on the HTTP boundary.
func (PowerState) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{PowerStatePaused, PowerStateRunning, PowerStateStopped, PowerStateUnknown}}
}

// JSONSchema describes the declared PrincipalKind values on the HTTP boundary.
func (PrincipalKind) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{PrincipalKindAPIToken, PrincipalKindSystem, PrincipalKindUser}}
}

// JSONSchema describes the declared ProviderKind values on the HTTP boundary.
func (ProviderKind) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{ProviderKindNativeQEMU, ProviderKindPVE}}
}

// JSONSchema describes the declared ProviderProfile values on the HTTP boundary.
func (ProviderProfile) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{ProviderProfileNativeQEMU, ProviderProfilePVE, ProviderProfileVirtFusion}}
}

// JSONSchema describes the declared ProviderState values on the HTTP boundary.
func (ProviderState) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{ProviderStateActive, ProviderStateConflict, ProviderStateDisabled, ProviderStateDraining, ProviderStateRemoved}}
}

// JSONSchema describes the declared ProvisioningProfileLifecycle values on the HTTP boundary.
func (ProvisioningProfileLifecycle) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{ProvisioningProfileLifecycleActive, ProvisioningProfileLifecycleRetired}}
}

// JSONSchema describes the declared QueueEventState values on the HTTP boundary.
func (QueueEventState) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{QueueEventDelivered, QueueEventDelivering, QueueEventFailed, QueueEventPending}}
}

// JSONSchema describes the declared RescueState values on the HTTP boundary.
func (RescueState) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{RescueStateActive, RescueStateClosed, RescueStateEntering, RescueStateExiting, RescueStateExpired, RescueStateFailed, RescueStateUncertain}}
}

// JSONSchema describes the declared ResourceKind values on the HTTP boundary.
func (ResourceKind) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{ResourceKindAuthentication, ResourceKindAvailabilityZone, ResourceKindBackend, ResourceKindBackup, ResourceKindBackupPlan, ResourceKindBackupPlanRevision, ResourceKindBackupRepository, ResourceKindCatalogImage, ResourceKindGroup, ResourceKindGroupMembership, ResourceKindHost, ResourceKindHostNetwork, ResourceKindImageRevision, ResourceKindImageSubscription, ResourceKindLiveMigrationSession, ResourceKindMaintenance, ResourceKindMediaAssignment, ResourceKindMigrationRetention, ResourceKindNICPolicy, ResourceKindNetwork, ResourceKindNetworkInterface, ResourceKindObjectEndpoint, ResourceKindPlan, ResourceKindPlanRevision, ResourceKindProfile, ResourceKindProfileRevision, ResourceKindProvider, ResourceKindRelease, ResourceKindRescueSession, ResourceKindReverseDNSProvider, ResourceKindReverseDNSRecord, ResourceKindServer, ResourceKindServerDelegation, ResourceKindStorageLocation, ResourceKindStoragePool, ResourceKindSystemSetting, ResourceKindUsageCycle, ResourceKindUsageLedger, ResourceKindUser, ResourceKindVolume}}
}

// JSONSchema describes the declared ResourceLifecycle values on the HTTP boundary.
func (ResourceLifecycle) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{ResourceLifecycleActive, ResourceLifecycleDisabled, ResourceLifecycleRetired}}
}

// JSONSchema describes the declared ReverseDNSState values on the HTTP boundary.
func (ReverseDNSState) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{ReverseDNSApplied, ReverseDNSApplying, ReverseDNSFailed, ReverseDNSPending, ReverseDNSRejected, ReverseDNSSuperseded}}
}

// JSONSchema describes the declared Role values on the HTTP boundary.
func (Role) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{RoleAdministrator, RoleOperator, RoleSupport, RoleUser, RoleViewer}}
}

// JSONSchema describes the declared ServerCreatedAtSource values on the HTTP boundary.
func (ServerCreatedAtSource) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{ServerCreatedAtAdministratorConfirmed, ServerCreatedAtPlatform, ServerCreatedAtTrustedImport}}
}

// JSONSchema describes the declared ServerKind values on the HTTP boundary.
func (ServerKind) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{ServerKindNativeQEMU, ServerKindPVELXC, ServerKindPVEQEMU}}
}

// JSONSchema describes the declared ServerLifecycle values on the HTTP boundary.
func (ServerLifecycle) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{ServerLifecycleActive, ServerLifecycleDeleted, ServerLifecycleDestroying, ServerLifecycleError, ServerLifecycleProvisioning}}
}

// JSONSchema describes the declared TrafficDirection values on the HTTP boundary.
func (TrafficDirection) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{TrafficDirectionBoth, TrafficDirectionEgress, TrafficDirectionIngress}}
}

// JSONSchema describes the declared TrafficEnforcement values on the HTTP boundary.
func (TrafficEnforcement) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{TrafficEnforcementDisconnect, TrafficEnforcementNone, TrafficEnforcementRateLimit}}
}

// JSONSchema describes the declared UsageCompleteness values on the HTTP boundary.
func (UsageCompleteness) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{UsageCompletenessComplete, UsageCompletenessIncomplete}}
}

// JSONSchema describes the declared UsageCycleState values on the HTTP boundary.
func (UsageCycleState) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{UsageCycleStateClosing, UsageCycleStateFinalized, UsageCycleStateOpen, UsageCycleStateReady}}
}

// JSONSchema describes the declared UsageReadinessReason values on the HTTP boundary.
func (UsageReadinessReason) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{UsageReasonActivationPending, UsageReasonBindingMissing, UsageReasonMeterPending}}
}

// JSONSchema describes the declared UsageReadinessState values on the HTTP boundary.
func (UsageReadinessState) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{UsageReadinessBlocked, UsageReadinessReady}}
}

// JSONSchema describes the declared UserLifecycle values on the HTTP boundary.
func (UserLifecycle) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{UserLifecycleActive, UserLifecycleClosed, UserLifecycleSuspended}}
}

// JSONSchema describes the declared VolumeBackingState values on the HTTP boundary.
func (VolumeBackingState) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{VolumeBackingMapped, VolumeBackingNone, VolumeBackingProtected}}
}

// JSONSchema describes the declared VolumeDeleteMode values on the HTTP boundary.
func (VolumeDeleteMode) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{VolumeDeleteDiscard, VolumeDeleteLogical}}
}

// JSONSchema describes the declared VolumeLifecycle values on the HTTP boundary.
func (VolumeLifecycle) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Enum: []any{VolumeLifecycleActive, VolumeLifecycleDeleted, VolumeLifecycleDetached, VolumeLifecycleReleased, VolumeLifecycleReserved, VolumeLifecycleUncertain}}
}

// JSONSchemaAlias describes netip's text encoding in the VF import preview.
func (VirtFusionIP) JSONSchemaAlias() any {
	return struct {
		Address    string   `json:"address"`
		Gateway    string   `json:"gateway,omitempty"`
		Delegation string   `json:"delegation,omitempty"`
		RoutedIPv6 []string `json:"routed_ipv6,omitempty"`
	}{}
}
