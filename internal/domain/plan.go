package domain

import (
	"fmt"
	"time"
)

// PlanID is the stable identity of a commercial Plan.
type PlanID string

// PlanRevisionID identifies one immutable published Plan revision.
type PlanRevisionID string

// PlanLifecycle describes whether new revisions or assignments are allowed.
type PlanLifecycle string

const (
	PlanLifecycleActive  PlanLifecycle = "active"
	PlanLifecycleRetired PlanLifecycle = "retired"
)

// Plan is a stable commercial product identity.
type Plan struct {
	ID        PlanID        `json:"id"`
	Name      string        `json:"name"`
	Lifecycle PlanLifecycle `json:"lifecycle"`
	CreatedAt time.Time     `json:"created_at"`
	UpdatedAt time.Time     `json:"updated_at"`
}

// PlanDraft is mutable through optimistic revision checks until published.
type PlanDraft struct {
	PlanID    PlanID    `json:"plan_id"`
	Spec      PlanSpec  `json:"spec"`
	Revision  uint64    `json:"revision"`
	UpdatedAt time.Time `json:"updated_at"`
	UpdatedBy string    `json:"updated_by"`
}

// ResourceLimits contains Provider-neutral resource entitlements.
type ResourceLimits struct {
	VCPUs        uint32 `json:"vcpus"`
	MemoryBytes  Bytes  `json:"memory_bytes"`
	StorageBytes Bytes  `json:"storage_bytes"`
	NICs         uint16 `json:"nics"`
}

// NICEntitlement fixes the allocation for each selected address family.
// IPv6Optional also allows delivery when a selected IPv6 pool is exhausted.
type NICEntitlement struct {
	IPv4Addresses    uint8 `json:"ipv4_addresses"`
	IPv424Units      uint8 `json:"ipv4_24_units,omitzero"`
	IPv6PrefixLength uint8 `json:"ipv6_prefix_length,omitzero"`
	IPv6Optional     bool  `json:"ipv6_optional,omitzero"`
}

// Validate rejects IP products that cannot be allocated deterministically.
func (entitlement NICEntitlement) Validate() error {
	if entitlement.IPv4Addresses > 64 {
		return fmt.Errorf("IPv4 address allowance exceeds 64 addresses per NIC")
	}
	if entitlement.IPv424Units > 4 {
		return fmt.Errorf("IPv4 /24 allowance exceeds four units per NIC")
	}
	if entitlement.IPv4Addresses != 0 && entitlement.IPv424Units != 0 {
		return fmt.Errorf("individual IPv4 addresses and IPv4 /24 units are mutually exclusive")
	}
	if entitlement.IPv6PrefixLength > 128 {
		return fmt.Errorf("IPv6 prefix length must not exceed 128")
	}
	if entitlement.IPv6Optional && entitlement.IPv6PrefixLength == 0 {
		return fmt.Errorf("optional IPv6 requires a prefix length")
	}
	return nil
}

// QoSLimits are administrative commercial ceilings, not customer-visible
// physical resources. Zero values mean that the Plan does not impose a cap.
type QoSLimits struct {
	BlockIO BlockIOPolicy `json:"block_io"`
	NIC     NICRatePolicy `json:"nic"`
}

// PlanTrafficPolicy owns the usage period and included traffic allowance.
// IncludedBytes zero means unlimited; ordinary bandwidth remains in QoS.NIC.
type PlanTrafficPolicy struct {
	CycleMonths   uint16 `json:"cycle_months"`
	IncludedBytes Bytes  `json:"included_bytes"`
}

func (policy PlanTrafficPolicy) Validate() error {
	if policy.CycleMonths == 0 || policy.CycleMonths > 12 {
		return fmt.Errorf("traffic cycle must be 1 to 12 calendar months")
	}
	return nil
}

func (limits QoSLimits) Validate() error {
	if limits.BlockIO.Validate() != nil || limits.NIC.Validate() != nil {
		return fmt.Errorf("QoS limits are invalid")
	}
	return nil
}

// Contains reports whether every requested resource remains inside this
// immutable entitlement. Zero values are meaningful for observed resources.
func (limits ResourceLimits) Contains(requested ResourceLimits) bool {
	return limits.VCPUs >= requested.VCPUs &&
		limits.MemoryBytes >= requested.MemoryBytes &&
		limits.StorageBytes >= requested.StorageBytes &&
		limits.NICs >= requested.NICs
}

// SelfServicePolicy lists actions an Owner may request for an entitled Server.
type SelfServicePolicy struct {
	Start           bool `json:"start"`
	Shutdown        bool `json:"shutdown"`
	PowerOff        bool `json:"power_off"`
	Reinstall       bool `json:"reinstall"`
	Console         bool `json:"console"`
	Media           bool `json:"media"`
	Storage         bool `json:"storage"`
	Network         bool `json:"network"`
	Firewall        bool `json:"firewall,omitzero"`
	Rescue          bool `json:"rescue"`
	ReverseDNS      bool `json:"reverse_dns"`
	PasswordReset   bool `json:"password_reset"`
	DestructiveLock bool `json:"destructive_lock"`
	UsageVisible    bool `json:"usage_visible"`
}

// PlanMediaPolicy is the immutable allowlist of stable CD/DVD catalog
// identities. An empty list denies new mounts without preventing ejection.
type PlanMediaPolicy struct {
	AllowedImageIDs []string `json:"allowed_image_ids"`
}

// PlanSystemImages lists the stable system images available for installation.
// An empty list does not grant access to any image.
type PlanSystemImages struct {
	AllowedImageIDs []string `json:"allowed_image_ids"`
}

// Validate keeps the allowlist bounded and unambiguous.
func (policy PlanMediaPolicy) Validate() error {
	return validatePlanImageIDs(policy.AllowedImageIDs, "CD/DVD")
}

func validatePlanImageIDs(ids []string, label string) error {
	if len(ids) > 200 {
		return fmt.Errorf("%s image allowance exceeds 200 images", label)
	}
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id == "" || len(id) > 128 {
			return fmt.Errorf("%s image identity is invalid", label)
		}
		if _, exists := seen[id]; exists {
			return fmt.Errorf("%s image allowance contains duplicates", label)
		}
		seen[id] = struct{}{}
	}
	return nil
}

// Validate checks the bounded system image allowlist.
func (policy PlanSystemImages) Validate() error {
	if policy.AllowedImageIDs == nil {
		return fmt.Errorf("system image allowlist is required")
	}
	return validatePlanImageIDs(policy.AllowedImageIDs, "system")
}

// BackupAccessPolicy grants independent customer actions. Platform
// administrators are authorized by their own role and do not inherit these
// customer entitlements.
type BackupAccessPolicy struct {
	View     bool `json:"view"`
	Create   bool `json:"create"`
	Delete   bool `json:"delete"`
	Schedule bool `json:"schedule"`
}

// BackupSchedulePolicy bounds the default and custom schedules. Minutes are UTC
// minutes since midnight. A zero default interval disables the inherited schedule.
type BackupSchedulePolicy struct {
	DefaultIntervalHours     uint32 `json:"default_interval_hours"`
	MinimumIntervalHours     uint32 `json:"minimum_interval_hours"`
	MaximumIntervalHours     uint32 `json:"maximum_interval_hours"`
	WindowStartMinuteUTC     uint16 `json:"window_start_minute_utc"`
	WindowDurationMinutes    uint16 `json:"window_duration_minutes"`
	ForcedFullIntervalHours  uint32 `json:"forced_full_interval_hours"`
	HealthCheckIntervalHours uint32 `json:"health_check_interval_hours"`
}

const maxBackupIntervalHours = 24 * 365

// AllowsInterval reports whether the configured execution window and bounds permit an interval.
func (schedule BackupSchedulePolicy) AllowsInterval(hours uint32) bool {
	return hours > 0 && hours <= maxBackupIntervalHours && hours >= schedule.MinimumIntervalHours &&
		(schedule.MaximumIntervalHours == 0 || hours <= schedule.MaximumIntervalHours) &&
		(schedule.WindowDurationMinutes == 24*60 || schedule.WindowDurationMinutes > 0 && hours%24 == 0)
}

// BackupRetentionPolicy combines hard commercial limits with deterministic
// retention buckets. The most recent usable backup and every base referenced
// by a retained chain remain protected even when the hard limits are reached.
type BackupRetentionPolicy struct {
	MaxObjects  uint32 `json:"max_objects"`
	MaxBytes    Bytes  `json:"max_bytes"`
	KeepLast    uint32 `json:"keep_last"`
	MaxAgeHours uint32 `json:"max_age_hours"`
	KeepDaily   uint16 `json:"keep_daily"`
	KeepWeekly  uint16 `json:"keep_weekly"`
	KeepMonthly uint16 `json:"keep_monthly"`
	KeepYearly  uint16 `json:"keep_yearly"`
}

// BackupExecutionPolicy bounds work on each Host. Rate fields are bytes per
// second; zero means no Plan-level rate cap. Provider capability still decides
// whether a non-zero limit can be honored.
type BackupExecutionPolicy struct {
	MaxConcurrentPerHost uint8 `json:"max_concurrent_per_host"`
	IOLimitBPS           Bytes `json:"io_limit_bps"`
	BandwidthLimitBPS    Bytes `json:"bandwidth_limit_bps"`
}

// Validate checks bounded execution fields independently from a complete Plan.
func (policy BackupExecutionPolicy) Validate() error {
	if policy.MaxConcurrentPerHost == 0 || policy.MaxConcurrentPerHost > 16 ||
		policy.IOLimitBPS > 100_000_000_000 || policy.BandwidthLimitBPS > 100_000_000_000 {
		return fmt.Errorf("backup execution limits are invalid")
	}
	return nil
}

// RateLimitBPS returns the strictest configured byte rate.
func (policy BackupExecutionPolicy) RateLimitBPS() Bytes {
	if policy.IOLimitBPS == 0 {
		return policy.BandwidthLimitBPS
	}
	if policy.BandwidthLimitBPS == 0 || policy.IOLimitBPS < policy.BandwidthLimitBPS {
		return policy.IOLimitBPS
	}
	return policy.BandwidthLimitBPS
}

// BackupPolicy is the immutable self-service, scheduling, execution and
// retention contract attached to one Backup Plan revision.
type BackupPolicy struct {
	Access             BackupAccessPolicy       `json:"access"`
	Schedule           BackupSchedulePolicy     `json:"schedule"`
	Retention          BackupRetentionPolicy    `json:"retention"`
	Execution          BackupExecutionPolicy    `json:"execution"`
	Consistency        BackupConsistency        `json:"consistency,omitempty"`
	ConsistencyFailure BackupConsistencyFailure `json:"consistency_failure,omitempty"`
}

// BackupScheduleSource identifies whether the effective schedule comes from
// the immutable Plan default or one explicit customer selection.
type BackupScheduleSource string

const (
	BackupSchedulePlanDefault BackupScheduleSource = "backup_plan_default"
	BackupScheduleCustomer    BackupScheduleSource = "customer"
)

// ServerBackupSchedule is the effective schedule for one current Plan
// assignment. Revision is the Server-local optimistic revision, including
// revisions created under earlier Plan assignments.
type ServerBackupSchedule struct {
	ServerID             ServerID             `json:"server_id"`
	BackupPlanRevisionID BackupPlanRevisionID `json:"backup_plan_revision_id"`
	RepositoryID         BackupRepositoryID   `json:"repository_id,omitempty"`
	Enabled              bool                 `json:"enabled"`
	IntervalHours        uint32               `json:"interval_hours"`
	StartMinuteUTC       uint16               `json:"start_minute_utc"`
	AnchorAt             time.Time            `json:"anchor_at,omitempty"`
	Revision             uint64               `json:"revision"`
	Source               BackupScheduleSource `json:"source"`
	BlockedReason        string               `json:"blocked_reason,omitempty"`
	Delivery             string               `json:"delivery,omitempty"`
	UpdatedAt            time.Time            `json:"updated_at"`
	UpdatedBy            string               `json:"updated_by"`
}

// Enabled reports whether the Plan owns a usable backup allowance.
func (policy BackupPolicy) Enabled() bool {
	return policy.Retention.MaxObjects != 0 && policy.Retention.MaxBytes != 0
}

// Validate enforces one complete backup contract. A disabled contract is the
// all-zero value; this keeps absence unambiguous and avoids partially enabled
// policies that no execution path can honor.
func (policy BackupPolicy) Validate() error {
	enabled := policy.Enabled()
	if !enabled {
		if policy != (BackupPolicy{}) {
			return fmt.Errorf("disabled backup policy must be empty")
		}
		return nil
	}
	retention := policy.Retention
	if retention.MaxObjects > 10_000 || retention.MaxBytes > 1<<60 ||
		retention.KeepLast == 0 || retention.KeepLast > retention.MaxObjects ||
		retention.MaxAgeHours > 24*365*10 {
		return fmt.Errorf("backup retention is invalid")
	}
	maximumBuckets := uint64(retention.KeepLast) + uint64(retention.KeepDaily) +
		uint64(retention.KeepWeekly) + uint64(retention.KeepMonthly) + uint64(retention.KeepYearly)
	if maximumBuckets > uint64(retention.MaxObjects) {
		return fmt.Errorf("backup retention buckets exceed the object allowance")
	}
	schedule := policy.Schedule
	if schedule.DefaultIntervalHours > maxBackupIntervalHours || schedule.MinimumIntervalHours > maxBackupIntervalHours ||
		schedule.MaximumIntervalHours > maxBackupIntervalHours || schedule.ForcedFullIntervalHours > 24*365*10 ||
		schedule.HealthCheckIntervalHours > maxBackupIntervalHours || schedule.WindowStartMinuteUTC >= 24*60 ||
		schedule.WindowDurationMinutes > 24*60 {
		return fmt.Errorf("backup schedule is invalid")
	}
	if schedule.DefaultIntervalHours != 0 && schedule.WindowDurationMinutes == 0 {
		return fmt.Errorf("scheduled backups require a UTC window")
	}
	if schedule.WindowDurationMinutes != 0 && schedule.WindowDurationMinutes < 24*60 &&
		(schedule.DefaultIntervalHours%24 != 0 || schedule.MinimumIntervalHours%24 != 0 ||
			schedule.MaximumIntervalHours%24 != 0) {
		return fmt.Errorf("a bounded daily backup window requires whole-day intervals")
	}
	if policy.Access.Schedule || schedule.MinimumIntervalHours != 0 || schedule.MaximumIntervalHours != 0 {
		if schedule.MinimumIntervalHours == 0 || schedule.MaximumIntervalHours < schedule.MinimumIntervalHours ||
			schedule.WindowDurationMinutes == 0 {
			return fmt.Errorf("backup scheduling bounds require a minimum, maximum and UTC window")
		}
	}
	if schedule.DefaultIntervalHours != 0 && !schedule.AllowsInterval(schedule.DefaultIntervalHours) {
		return fmt.Errorf("default backup interval is outside schedule bounds")
	}
	if schedule.ForcedFullIntervalHours != 0 && schedule.DefaultIntervalHours != 0 &&
		schedule.ForcedFullIntervalHours < schedule.DefaultIntervalHours {
		return fmt.Errorf("forced full interval is shorter than the backup interval")
	}
	if err := policy.Execution.Validate(); err != nil {
		return err
	}
	if (policy.Access.Create || policy.Access.Delete || policy.Access.Schedule) &&
		!policy.Access.View {
		return fmt.Errorf("backup actions require view permission")
	}
	switch policy.Consistency {
	case BackupCrashConsistent:
		if policy.ConsistencyFailure != BackupConsistencyFail {
			return fmt.Errorf("crash-consistent backup policy must use fail consistency handling")
		}
	case BackupGuestFrozen:
		if policy.ConsistencyFailure != BackupConsistencyFail &&
			policy.ConsistencyFailure != BackupConsistencyAllowCrashConsistent {
			return fmt.Errorf("guest-frozen backup policy requires explicit consistency failure handling")
		}
	default:
		return fmt.Errorf("enabled backup policy requires a valid consistency")
	}
	return nil
}

// PlanSpec is the immutable content of a published Plan revision.
type PlanSpec struct {
	Resources           ResourceLimits       `json:"resources"`
	Networks            []NICEntitlement     `json:"networks"`
	QoS                 QoSLimits            `json:"qos"`
	Traffic             PlanTrafficPolicy    `json:"traffic"`
	SelfService         SelfServicePolicy    `json:"self_service"`
	Media               PlanMediaPolicy      `json:"media"`
	SystemImages        PlanSystemImages     `json:"system_images"`
	AvailabilityZoneIDs []AvailabilityZoneID `json:"availability_zone_ids,omitempty"`
}

// Validate rejects Plans that cannot produce a deterministic entitlement.
func (spec PlanSpec) Validate() error {
	if spec.Resources.VCPUs == 0 || spec.Resources.MemoryBytes == 0 || spec.Resources.StorageBytes == 0 ||
		spec.Resources.NICs == 0 || spec.Resources.NICs > 8 {
		return fmt.Errorf("resource limits are invalid")
	}
	if len(spec.Networks) != int(spec.Resources.NICs) {
		return fmt.Errorf("network entitlements must match the NIC allowance")
	}
	for _, entitlement := range spec.Networks {
		if err := entitlement.Validate(); err != nil {
			return err
		}
	}
	if err := spec.QoS.Validate(); err != nil {
		return err
	}
	if err := spec.Traffic.Validate(); err != nil {
		return err
	}
	if err := spec.Media.Validate(); err != nil {
		return err
	}
	if err := spec.SystemImages.Validate(); err != nil {
		return err
	}
	if len(spec.AvailabilityZoneIDs) > 200 {
		return fmt.Errorf("availability zone allowance exceeds 200 zones")
	}
	seenZones := make(map[AvailabilityZoneID]struct{}, len(spec.AvailabilityZoneIDs))
	for _, id := range spec.AvailabilityZoneIDs {
		if id == "" || len(id) > 128 {
			return fmt.Errorf("availability zone identity is invalid")
		}
		if _, exists := seenZones[id]; exists {
			return fmt.Errorf("availability zone allowance contains duplicates")
		}
		seenZones[id] = struct{}{}
	}
	if spec.SelfService.Media && len(spec.Media.AllowedImageIDs) == 0 {
		return fmt.Errorf("customer CD/DVD access requires at least one allowed image")
	}
	return nil
}

// DefaultPlanSpec is the valid draft created before an administrator fills in
// product-specific limits. It deliberately contains no Backup entitlement.
func DefaultPlanSpec() PlanSpec {
	return PlanSpec{
		Resources:    ResourceLimits{VCPUs: 2, MemoryBytes: 2 << 30, StorageBytes: 40 << 30, NICs: 1},
		Networks:     []NICEntitlement{{IPv4Addresses: 1}},
		Traffic:      PlanTrafficPolicy{CycleMonths: 1, IncludedBytes: 1_000 * BytesPerGB},
		Media:        PlanMediaPolicy{AllowedImageIDs: []string{}},
		SystemImages: PlanSystemImages{AllowedImageIDs: []string{}},
		SelfService: SelfServicePolicy{Start: true, Shutdown: true, Reinstall: true,
			Console: true, PasswordReset: true, DestructiveLock: true, UsageVisible: true},
	}
}

// PlanRevision is an immutable published Plan specification.
type PlanRevision struct {
	ID          PlanRevisionID `json:"id"`
	PlanID      PlanID         `json:"plan_id"`
	Number      uint64         `json:"number"`
	Spec        PlanSpec       `json:"spec"`
	PublishedAt time.Time      `json:"published_at"`
	RetiredAt   *time.Time     `json:"retired_at,omitempty"`
}

// ServerEntitlement binds a Plan revision and cycle anchor to a Server interval.
type ServerEntitlement struct {
	ID             string            `json:"id"`
	ServerID       ServerID          `json:"server_id"`
	PlanRevisionID PlanRevisionID    `json:"plan_revision_id"`
	CycleAnchorUTC time.Time         `json:"cycle_anchor_utc"`
	Interval       EffectiveInterval `json:"interval"`
	Reason         string            `json:"reason,omitempty"`
	ActorID        string            `json:"actor_id"`
}
