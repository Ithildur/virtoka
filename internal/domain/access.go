package domain

// Action is one typed platform authorization decision.
type Action string

const (
	ActionServerRead            Action = "server.read"
	ActionServerInstall         Action = "server.install"
	ActionServerSuspend         Action = "server.suspend"
	ActionServerUnsuspend       Action = "server.unsuspend"
	ActionServerStart           Action = "server.start"
	ActionServerShutdown        Action = "server.shutdown"
	ActionServerPowerOff        Action = "server.power_off"
	ActionServerReboot          Action = "server.reboot"
	ActionServerConfigure       Action = "server.configure"
	ActionServerAddressRead     Action = "server.addresses.read"
	ActionServerReinstall       Action = "server.reinstall"
	ActionServerRescueEnter     Action = "server.rescue.enter"
	ActionServerRescueExit      Action = "server.rescue.exit"
	ActionServerDestroy         Action = "server.destroy"
	ActionServerMigrate         Action = "server.migrate"
	ActionServerMigrateFinish   Action = "server.migrate.finish"
	ActionServerConsole         Action = "server.console"
	ActionServerFirewall        Action = "server.firewall"
	ActionServerVolumeGrow      Action = "server.volume.grow"
	ActionServerVolumeCreate    Action = "server.volume.create"
	ActionServerVolumeAttach    Action = "server.volume.attach"
	ActionServerVolumeDetach    Action = "server.volume.detach"
	ActionServerVolumeDelete    Action = "server.volume.delete"
	ActionServerNICCreate       Action = "server.nic.create"
	ActionServerNICUpdate       Action = "server.nic.update"
	ActionServerNICReaddress    Action = "server.nic.readdress"
	ActionServerNICDelete       Action = "server.nic.delete"
	ActionServerReverseDNS      Action = "server.reverse_dns"
	ActionServerMediaMount      Action = "server.media.mount"
	ActionServerMediaEject      Action = "server.media.eject"
	ActionServerPasswordReset   Action = "server.password_reset"
	ActionServerCredentialRead  Action = "server.credential.read"
	ActionServerDestructiveLock Action = "server.destructive_lock"
	ActionServerMetricsRead     Action = "server.metrics.read"
	ActionServerUsageRead       Action = "server.usage.read"
	ActionBackupRead            Action = "backup.read"
	ActionBackupCreate          Action = "backup.create"
	ActionBackupDelete          Action = "backup.delete"
	ActionBackupPlanAssign      Action = "backup.plan.assign"
	ActionBackupRestore         Action = "backup.restore"
	ActionBackupSchedule        Action = "backup.schedule"
)

// ServerAccessFacts are the current independent facts used for authorization.
type ServerAccessFacts struct {
	InstallationPending  bool                `json:"installation_pending"`
	Server               Server              `json:"server"`
	OwnerID              UserID              `json:"owner_id"`
	PlanRevision         PlanRevision        `json:"plan_revision"`
	BackupPlanRevision   BackupPlanRevision  `json:"backup_plan_revision"`
	CurrentResources     ResourceLimits      `json:"current_resources"`
	EntitlementSatisfied bool                `json:"entitlement_satisfied"`
	PowerAppliesPlan     bool                `json:"-"`
	Binding              *ServerBinding      `json:"binding,omitzero"`
	Observed             *ObservedServer     `json:"observed,omitzero"`
	Capabilities         CapabilitySet       `json:"capabilities"`
	ProviderActive       bool                `json:"provider_active"`
	HostControlReady     bool                `json:"host_control_ready"`
	UsageReadiness       *UsageReadiness     `json:"usage_readiness,omitzero"`
	ActiveOperationLock  bool                `json:"active_operation_lock"`
	Rescue               *RescueSession      `json:"rescue,omitzero"`
	Migration            *MigrationRetention `json:"migration,omitzero"`
	Delegations          []DelegationAccess  `json:"delegations,omitempty"`
	ReverseDNSAvailable  bool                `json:"reverse_dns_available"`
}

// DelegationAccess is the exact current authorization generation contributing
// to one delegated Server request. Ownership and usage attribution remain unchanged.
type DelegationAccess struct {
	GroupID              GroupID  `json:"group_id"`
	GroupName            string   `json:"group_name"`
	DelegationID         string   `json:"delegation_id"`
	DelegationGeneration uint64   `json:"delegation_generation"`
	MembershipID         string   `json:"membership_id"`
	MembershipGeneration uint64   `json:"membership_generation"`
	Actions              []Action `json:"actions"`
}
