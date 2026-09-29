import type { components, paths } from "./openapi.generated";

export type InterfaceConfiguration = components["schemas"]["domain.InterfaceConfiguration"];
export type HostNetworkConfiguration = components["schemas"]["store.HostNetworkConfiguration"];

export type { Bytes, DecimalInteger, Page } from "./wire.generated";

export type BlockIOPolicy = components["schemas"]["domain.BlockIOPolicy"];

export type NICRatePolicy = components["schemas"]["domain.NICRatePolicy"];

export type Principal = components["schemas"]["domain.AuthPrincipal"];

export type AccountProfile = Read<"/api/v1/auth/profile">;

export type APIToken = components["schemas"]["domain.APIToken"];

export type UserSSHKey = components["schemas"]["domain.UserSSHKey"];

export type GroupRole = components["schemas"]["domain.GroupRole"];

export type Group = components["schemas"]["domain.Group"];

export type GroupMembership = components["schemas"]["domain.GroupMembership"];

export type GroupMember = components["schemas"]["domain.GroupMember"];

export type GroupInvitation = components["schemas"]["domain.GroupInvitation"];

export type ServerDelegation = components["schemas"]["domain.ServerDelegation"];

export type GroupDelegation = components["schemas"]["domain.GroupDelegation"];

export type BackendInventory = components["schemas"]["domain.BackendInventory"];

export type PVEImportPreview = Extract<Read<"/api/v1/backend-inventory/{inventoryID}/import-preview">, { candidate: { kind: unknown } }>;

export type NativeImportPreview = Extract<Read<"/api/v1/backend-inventory/{inventoryID}/import-preview">, { candidate: { domain_uuid: string } }>;

export type UserOption = components["schemas"]["store.UserOption"];

export type ServerOption = components["schemas"]["store.ServerOption"];

export type PlanRevisionOption = components["schemas"]["store.PlanRevisionOption"];

export type NICEntitlement = components["schemas"]["domain.NICEntitlement"];

export type InstallImageOption = components["schemas"]["store.InstallImageOption"];

export type InstallResources = components["schemas"]["store.InstallResources"];

export type InstallNetworkOption = components["schemas"]["store.InstallNetworkOption"];

export type InstallOption = components["schemas"]["store.InstallOption"];

export type ReinstallImages = components["schemas"]["store.ReinstallImages"];

export type ServerPlanChangeOptions = components["schemas"]["store.ServerPlanChangeOptions"];
export type OperationInspection = components["schemas"]["nodeproto.OperationInspection"];

export type Network = components["schemas"]["domain.Network"];

export type NetworkSummary = components["schemas"]["store.NetworkSummary"];

export type NetworkPrefix = components["schemas"]["domain.NetworkPrefix"];

export type IPGroupSummary = components["schemas"]["store.IPGroupSummary"];

export type ReverseDNSProvider = components["schemas"]["domain.ReverseDNSProvider"];

export type ReverseDNSRecord = components["schemas"]["domain.ReverseDNSRecord"];

export type EmergencyNetworkScope = components["schemas"]["domain.EmergencyNetworkScope"];

export type NICPolicyDirection = components["schemas"]["domain.NICPolicyDirection"];
export type NICPolicyFamily = components["schemas"]["domain.NICPolicyFamily"];
export type NICPolicyProtocol = components["schemas"]["domain.NICPolicyProtocol"];

export type NICDenyRule = components["schemas"]["domain.NICDenyRule"];

export type NICFirewallRule = components["schemas"]["domain.NICFirewallRule"];

export type NICFirewallRules = components["schemas"]["domain.NICFirewallRules"];

export type NICFirewallStatus = components["schemas"]["domain.NICFirewallStatus"];

export type EmergencyNetworkBlock = components["schemas"]["store.EmergencyNetworkBlockView"];

export type FirewallPolicyRevision = components["schemas"]["domain.FirewallPolicyRevision"];

export type FirewallPolicy = components["schemas"]["domain.FirewallPolicyView"];

export type FirewallPolicyImpact = components["schemas"]["domain.FirewallPolicyImpact"];

export type FirewallPolicyAssignment = components["schemas"]["domain.FirewallPolicyAssignment"];

export type HostResourceOptions = components["schemas"]["id.listHostResourceOptionsView"];

export type HostVirtualization = components["schemas"]["store.HostVirtualization"];

export type ObjectTransferPolicy = ObjectEndpointSpec["policy"];

export type ObjectEndpointSpec = components["schemas"]["domain.ObjectEndpointSpec"];

export type ObjectEndpoint = components["schemas"]["domain.ObjectEndpointView"];

export type BackupRepositorySpec = components["schemas"]["domain.BackupRepositorySpec"];

export type BackupRepository = components["schemas"]["domain.BackupRepositoryView"];

export type HostSummary = components["schemas"]["httpresource.HostSummary"];

export type AvailabilityZone = components["schemas"]["domain.AvailabilityZone"];

export type Host = components["schemas"]["domain.Host"];

export type NodePairingWindow = components["schemas"]["enrollment.PairingWindow"];

export type HostCapacityLimits = components["schemas"]["domain.HostCapacityLimits"];

type QEMUDefaults = components["schemas"]["domain.QEMUDefaults"];

export type VirtualizationDefaults = components["schemas"]["domain.VirtualizationDefaults"];

export type HostVirtualizationOverrides = components["schemas"]["domain.HostVirtualizationOverrides"];

export type QEMUMachineFamily = QEMUDefaults["machine_family"];

export type QEMUDiskPolicy = components["schemas"]["domain.QEMUDiskPolicy"];

export type NativeConfigState = components["schemas"]["domain.NativeConfigState"];

export type NativeNormalizationPlan = components["schemas"]["domain.NativeNormalizationPlan"];

export type HostHealth = components["schemas"]["domain.HostHealth"];

export type HostLoadAverage = components["schemas"]["domain.LoadAverage"];

export type HostKSMStatus = components["schemas"]["domain.HostKSMStatus"];

export type HostMeterStatus = components["schemas"]["domain.HostMeterStatus"];

export type HostNetworkInterface = components["schemas"]["store.HostNetworkInterface"];
export type HostNetworkMapping = components["schemas"]["store.HostNetworkMapping"];

export type HostRemovalBlocker = components["schemas"]["store.HostRemovalBlocker"];

export type MFAStatus = components["schemas"]["store.MFAStatus"];

export type RescueImageOption = components["schemas"]["domain.RescueImageOption"];

export type MetricValues = components["schemas"]["domain.MetricValues"];

export type MetricSeries = components["schemas"]["domain.MetricSeries"];

export type ServerNICAddress = components["schemas"]["network_interfaces.serverNICAddress"];

export type ServerStorageOption = components["schemas"]["domain.ServerStorageOption"];

export type ServerNetworkOption = Pick<Items<Read<"/api/v1/servers/{serverID}/network-options">>, "id" | "name" | "kind" | "prefixes">;

export type BackupRepositorySummary = components["schemas"]["id.backupRepositorySummary"];

export type RetainedBackup = Items<Read<"/api/v1/backups/retained">>;

export type BackupRestorePlan = Read<"/api/v1/servers/{serverID}/backups/{backupID}/restore-plan">;

export type User = components["schemas"]["domain.User"];

export type Plan = components["schemas"]["domain.Plan"];

export type PlanRevision = components["schemas"]["domain.PlanRevision"];

export type PlanDraft = components["schemas"]["domain.PlanDraft"];

export type PlanSpec = components["schemas"]["domain.PlanSpec"];

export type TrafficPolicy = components["schemas"]["domain.TrafficPolicy"];

export type HostTrafficPolicyOverrides = components["schemas"]["domain.HostTrafficPolicyOverrides"];

export type BackupPolicy = components["schemas"]["domain.BackupPolicy"];

export type BackupPlan = components["schemas"]["domain.BackupPlan"];

export type BackupPlanDraft = components["schemas"]["domain.BackupPlanDraft"];

export type BackupPlanRevision = components["schemas"]["domain.BackupPlanRevision"];

export type BackupPlanRevisionOption = components["schemas"]["store.BackupPlanRevisionOption"];

export type ServerBackupPlanAssignment = components["schemas"]["domain.ServerBackupPlanAssignment"];

export type ServerKind = components["schemas"]["domain.ServerKind"];

export type ImageSubscription = components["schemas"]["store.ImageSubscription"];
export type ImageSubscriptionImport = components["schemas"]["imagecatalog.ImportRequest"];
export type CatalogImage = components["schemas"]["domain.CatalogImage"];

export type CatalogImageCreateRequest = components["schemas"]["control.CatalogImageCreate"];

export type CatalogImageCreated = components["schemas"]["catalog_images.createCatalogImageView"];

export type ImageRevision = components["schemas"]["domain.ImageRevision"];

export type ImageContract = components["schemas"]["domain.ImageContract"];

export type ImageImportRequest = components["schemas"]["control.ImageImportCreate"];

export type ImageCopyTarget = components["schemas"]["domain.ImageCopyTarget"];

export type StoragePool = components["schemas"]["domain.StoragePool"];

export type StorageRef = components["schemas"]["domain.StorageRef"];

export type StorageLocation = components["schemas"]["domain.StorageLocation"];

export type NativeStorageProbe = components["schemas"]["nodeproto.NativeStorageProbeResponse"];

export type ImageImportAccepted = components["schemas"]["id.importCatalogImageView"];

export type WebhookEndpoint = components["schemas"]["domain.WebhookEndpoint"];

export type PlatformStatus = components["schemas"]["domain.PlatformStatus"];

export type PanelUpdateView = components["schemas"]["system.panelUpdateView"];

export type DashboardSummary = components["schemas"]["store.DashboardSummary"];

export type UsageEvidenceRecord = components["schemas"]["domain.UsageRecordEvidence"];

export type UsageCycleEvidence = components["schemas"]["domain.UsageCycleEvidence"];

export type HostUsageSummary = components["schemas"]["domain.HostUsageSummary"];

export type MailSettings = components["schemas"]["domain.MailSettings"];

export type MailTemplate = components["schemas"]["domain.MailTemplate"];

export type MailPreference = components["schemas"]["domain.MailPreference"];

export type QueueEvent = components["schemas"]["domain.QueueEvent"];

export type AuditEvent = components["schemas"]["domain.AuditEvent"];

export type SystemSetting = components["schemas"]["domain.SystemSetting"];

export type SystemSettings = Read<"/api/v1/system/settings">;

export type ServerConfiguration = components["schemas"]["domain.ServerConfiguration"];

export type ServerConfigurationValue = components["schemas"]["domain.ServerConfigurationValue"];

export type NativeConfig = components["schemas"]["domain.NativeConfig"];

export type ConfigurationEffect = components["schemas"]["domain.ConfigurationEffect"];

export type ServerConfigurationPlan = components["schemas"]["domain.ServerConfigurationPlan"];

export type NativeConfigRolloutPlan = components["schemas"]["control.NativeConfigRolloutPlan"];

export type Items<T> = T extends { items: (infer Item)[] } ? Item : never;
export type Read<P extends keyof paths> = paths[P] extends { get: { responses: { 200: { content: { "application/json": infer Body } } } } } ? Body : never;
