package nodeproto

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"

	"github.com/Ithildur/virtoka/internal/domain"
)

const (
	maximumLiveMigrationCookieBytes     = 1 << 20
	maximumLiveMigrationDefinitionBytes = 4 << 20
)

type LiveMigrationSourceBeginRequest struct {
	Plan LiveMigrationPlan `json:"plan"`
}

func (request LiveMigrationSourceBeginRequest) Validate() error {
	if request.Plan.Validate() != nil {
		return fmt.Errorf("Live migration source begin request is invalid")
	}
	return nil
}

// LiveMigrationSourceBeginResult contains opaque libvirt v3 material. The
// Manager may relay it in memory but must not persist it in Operation facts.
type LiveMigrationSourceBeginResult struct {
	SessionID           domain.LiveMigrationSessionID `json:"session_id"`
	PhaseOperationID    domain.OperationID            `json:"phase_operation_id"`
	ABIDigest           string                        `json:"abi_digest"`
	Cookie              []byte                        `json:"cookie,omitempty"`
	MigrationDefinition []byte                        `json:"migration_definition"`
	ProtocolDigest      string                        `json:"protocol_digest"`
}

// NewLiveMigrationSourceBeginResult fixes the digest over all opaque libvirt
// protocol material. Keeping this constructor at the wire boundary prevents a
// Driver from accidentally omitting the protected Provider dependency graph.
func NewLiveMigrationSourceBeginResult(plan LiveMigrationPlan, cookie,
	migrationDefinition []byte) (LiveMigrationSourceBeginResult, error) {
	result := LiveMigrationSourceBeginResult{SessionID: plan.SessionID,
		PhaseOperationID: plan.Operations.SourceBegin, ABIDigest: plan.ABIDigest,
		Cookie: cookie, MigrationDefinition: migrationDefinition}
	result.ProtocolDigest = liveMigrationProtocolDigest(result.Cookie,
		result.MigrationDefinition, []byte(plan.ProviderArtifactSetDigest))
	if result.Validate(plan) != nil {
		return LiveMigrationSourceBeginResult{}, fmt.Errorf("Live migration source begin result is invalid")
	}
	return result, nil
}

func (result LiveMigrationSourceBeginResult) Validate(plan LiveMigrationPlan) error {
	if plan.Validate() != nil || result.SessionID != plan.SessionID ||
		result.PhaseOperationID != plan.Operations.SourceBegin || result.ABIDigest != plan.ABIDigest ||
		!digestPattern.MatchString(result.ProtocolDigest) ||
		len(result.Cookie) > maximumLiveMigrationCookieBytes ||
		len(result.MigrationDefinition) == 0 ||
		len(result.MigrationDefinition) > maximumLiveMigrationDefinitionBytes {
		return fmt.Errorf("Live migration source begin result is invalid")
	}
	digest := liveMigrationProtocolDigest(result.Cookie, result.MigrationDefinition,
		[]byte(plan.ProviderArtifactSetDigest))
	if digest != result.ProtocolDigest {
		return fmt.Errorf("Live migration source protocol digest differs")
	}
	return nil
}

// LiveMigrationArtifactStageRequest installs the exact protected libvirt
// dependency graph on the destination Node before any libvirt phase. Keeping
// it separate prevents the bounded unary phase frames from duplicating several
// megabytes of XML.
type LiveMigrationArtifactStageRequest struct {
	Plan      LiveMigrationPlan         `json:"plan"`
	Artifacts NativeProviderArtifactSet `json:"artifacts"`
}

func (request LiveMigrationArtifactStageRequest) Validate() error {
	if request.Plan.Validate() != nil || request.Artifacts.Validate() != nil ||
		request.Artifacts.Digest != request.Plan.ProviderArtifactSetDigest {
		return fmt.Errorf("Live migration Provider artifact stage is invalid")
	}
	return nil
}

type LiveMigrationArtifactStageResult struct {
	SessionID        domain.LiveMigrationSessionID `json:"session_id"`
	PhaseOperationID domain.OperationID            `json:"phase_operation_id"`
	ArtifactDigest   string                        `json:"artifact_digest"`
}

func (result LiveMigrationArtifactStageResult) Validate(plan LiveMigrationPlan) error {
	if plan.Validate() != nil || result.SessionID != plan.SessionID ||
		result.PhaseOperationID != plan.Operations.ArtifactStage ||
		result.ArtifactDigest != plan.ProviderArtifactSetDigest {
		return fmt.Errorf("Live migration Provider artifact stage result is invalid")
	}
	return nil
}

type LiveMigrationDestinationPrepareRequest struct {
	Plan   LiveMigrationPlan              `json:"plan"`
	Source LiveMigrationSourceBeginResult `json:"source"`
}

func (request LiveMigrationDestinationPrepareRequest) Validate() error {
	if request.Source.Validate(request.Plan) != nil {
		return fmt.Errorf("Live migration destination prepare request is invalid")
	}
	return nil
}

type LiveMigrationDestinationPrepareResult struct {
	SessionID        domain.LiveMigrationSessionID `json:"session_id"`
	PhaseOperationID domain.OperationID            `json:"phase_operation_id"`
	SourceDigest     string                        `json:"source_digest"`
	Cookie           []byte                        `json:"cookie,omitempty"`
	MemoryTarget     string                        `json:"memory_target"`
	DiskTarget       string                        `json:"disk_target,omitempty"`
	ProtocolDigest   string                        `json:"protocol_digest"`
}

func NewLiveMigrationDestinationPrepareResult(plan LiveMigrationPlan,
	source LiveMigrationSourceBeginResult, cookie []byte, memoryTarget,
	diskTarget string) (LiveMigrationDestinationPrepareResult, error) {
	result := LiveMigrationDestinationPrepareResult{SessionID: plan.SessionID,
		PhaseOperationID: plan.Operations.DestinationPrepare,
		SourceDigest:     source.ProtocolDigest, Cookie: cookie,
		MemoryTarget: memoryTarget, DiskTarget: diskTarget}
	result.ProtocolDigest = liveMigrationProtocolDigest([]byte(result.SourceDigest),
		result.Cookie, []byte(result.MemoryTarget), []byte(result.DiskTarget))
	if result.Validate(plan, source) != nil {
		return LiveMigrationDestinationPrepareResult{},
			fmt.Errorf("Live migration destination prepare result is invalid")
	}
	return result, nil
}

func (result LiveMigrationDestinationPrepareResult) Validate(plan LiveMigrationPlan,
	source LiveMigrationSourceBeginResult) error {
	if source.Validate(plan) != nil ||
		result.SessionID != plan.SessionID ||
		result.PhaseOperationID != plan.Operations.DestinationPrepare ||
		result.SourceDigest != source.ProtocolDigest ||
		len(result.Cookie) > maximumLiveMigrationCookieBytes ||
		!loopbackMigrationTarget(result.MemoryTarget) ||
		!loopbackMigrationTarget(result.DiskTarget) ||
		!digestPattern.MatchString(result.ProtocolDigest) ||
		result.ProtocolDigest != liveMigrationProtocolDigest([]byte(result.SourceDigest),
			result.Cookie, []byte(result.MemoryTarget), []byte(result.DiskTarget)) {
		return fmt.Errorf("Live migration destination prepare result is invalid")
	}
	return nil
}

type LiveMigrationSourcePerformRequest struct {
	Plan        LiveMigrationPlan                     `json:"plan"`
	Source      LiveMigrationSourceBeginResult        `json:"source"`
	Destination LiveMigrationDestinationPrepareResult `json:"destination"`
}

func (request LiveMigrationSourcePerformRequest) Validate() error {
	if request.Destination.Validate(request.Plan, request.Source) != nil {
		return fmt.Errorf("Live migration source perform request is invalid")
	}
	return nil
}

type LiveMigrationSourcePerformResult struct {
	SessionID         domain.LiveMigrationSessionID `json:"session_id"`
	PhaseOperationID  domain.OperationID            `json:"phase_operation_id"`
	DestinationDigest string                        `json:"destination_digest"`
	Cookie            []byte                        `json:"cookie,omitempty"`
	ProtocolDigest    string                        `json:"protocol_digest"`
}

func NewLiveMigrationSourcePerformResult(plan LiveMigrationPlan,
	destination LiveMigrationDestinationPrepareResult,
	cookie []byte) (LiveMigrationSourcePerformResult, error) {
	result := LiveMigrationSourcePerformResult{SessionID: plan.SessionID,
		PhaseOperationID:  plan.Operations.SourcePerform,
		DestinationDigest: destination.ProtocolDigest, Cookie: cookie}
	result.ProtocolDigest = liveMigrationProtocolDigest([]byte(result.DestinationDigest), result.Cookie)
	if result.Validate(plan, destination) != nil {
		return LiveMigrationSourcePerformResult{}, fmt.Errorf("Live migration source perform result is invalid")
	}
	return result, nil
}

func (result LiveMigrationSourcePerformResult) Validate(plan LiveMigrationPlan,
	destination LiveMigrationDestinationPrepareResult) error {
	if plan.Validate() != nil || result.SessionID != plan.SessionID ||
		result.PhaseOperationID != plan.Operations.SourcePerform ||
		result.DestinationDigest != destination.ProtocolDigest ||
		len(result.Cookie) > maximumLiveMigrationCookieBytes ||
		!digestPattern.MatchString(result.ProtocolDigest) ||
		result.ProtocolDigest != liveMigrationProtocolDigest([]byte(result.DestinationDigest), result.Cookie) {
		return fmt.Errorf("Live migration source perform result is invalid")
	}
	return nil
}

type LiveMigrationDestinationFinishRequest struct {
	Plan        LiveMigrationPlan                     `json:"plan"`
	Source      LiveMigrationSourceBeginResult        `json:"source"`
	Destination LiveMigrationDestinationPrepareResult `json:"destination"`
	Perform     LiveMigrationSourcePerformResult      `json:"perform"`
}

func (request LiveMigrationDestinationFinishRequest) Validate() error {
	if request.Destination.Validate(request.Plan, request.Source) != nil ||
		request.Perform.Validate(request.Plan, request.Destination) != nil {
		return fmt.Errorf("Live migration destination finish request is invalid")
	}
	return nil
}

type LiveMigrationDestinationFinishResult struct {
	SessionID           domain.LiveMigrationSessionID `json:"session_id"`
	PhaseOperationID    domain.OperationID            `json:"phase_operation_id"`
	PerformDigest       string                        `json:"perform_digest"`
	Cookie              []byte                        `json:"cookie,omitempty"`
	DomainUUID          string                        `json:"domain_uuid"`
	Power               domain.PowerState             `json:"power"`
	ConfigurationDigest string                        `json:"configuration_digest"`
	ProtocolDigest      string                        `json:"protocol_digest"`
}

func NewLiveMigrationDestinationFinishResult(plan LiveMigrationPlan,
	perform LiveMigrationSourcePerformResult, cookie []byte, domainUUID string,
	power domain.PowerState, configurationDigest string) (LiveMigrationDestinationFinishResult, error) {
	result := LiveMigrationDestinationFinishResult{SessionID: plan.SessionID,
		PhaseOperationID: plan.Operations.DestinationFinish,
		PerformDigest:    perform.ProtocolDigest, Cookie: cookie, DomainUUID: domainUUID,
		Power: power, ConfigurationDigest: configurationDigest}
	result.ProtocolDigest = liveMigrationProtocolDigest([]byte(result.PerformDigest), result.Cookie,
		[]byte(result.DomainUUID), []byte(result.Power), []byte(result.ConfigurationDigest))
	if result.Validate(plan, perform) != nil {
		return LiveMigrationDestinationFinishResult{}, fmt.Errorf("Live migration destination finish result is invalid")
	}
	return result, nil
}

func (result LiveMigrationDestinationFinishResult) Validate(plan LiveMigrationPlan,
	perform LiveMigrationSourcePerformResult) error {
	if plan.Validate() != nil || result.SessionID != plan.SessionID ||
		result.PhaseOperationID != plan.Operations.DestinationFinish ||
		result.PerformDigest != perform.ProtocolDigest ||
		len(result.Cookie) > maximumLiveMigrationCookieBytes ||
		result.DomainUUID != plan.Target.Native.DomainUUID || result.Power != domain.PowerStatePaused ||
		!digestPattern.MatchString(result.ConfigurationDigest) ||
		!digestPattern.MatchString(result.ProtocolDigest) ||
		result.ProtocolDigest != liveMigrationProtocolDigest([]byte(result.PerformDigest), result.Cookie,
			[]byte(result.DomainUUID), []byte(result.Power), []byte(result.ConfigurationDigest)) {
		return fmt.Errorf("Live migration destination finish result is invalid")
	}
	return nil
}

type LiveMigrationSourceConfirmRequest struct {
	Plan        LiveMigrationPlan                     `json:"plan"`
	Source      LiveMigrationSourceBeginResult        `json:"source"`
	Destination LiveMigrationDestinationPrepareResult `json:"destination"`
	Perform     LiveMigrationSourcePerformResult      `json:"perform"`
	Finish      LiveMigrationDestinationFinishResult  `json:"finish"`
}

func (request LiveMigrationSourceConfirmRequest) Validate() error {
	if request.Destination.Validate(request.Plan, request.Source) != nil ||
		request.Perform.Validate(request.Plan, request.Destination) != nil ||
		request.Finish.Validate(request.Plan, request.Perform) != nil {
		return fmt.Errorf("Live migration source confirmation is invalid")
	}
	return nil
}

type LiveMigrationSourceConfirmResult struct {
	SessionID        domain.LiveMigrationSessionID `json:"session_id"`
	PhaseOperationID domain.OperationID            `json:"phase_operation_id"`
	FinishDigest     string                        `json:"finish_digest"`
	Confirmed        bool                          `json:"confirmed"`
	SourcePower      domain.PowerState             `json:"source_power"`
}

func (result LiveMigrationSourceConfirmResult) Validate(plan LiveMigrationPlan,
	finish LiveMigrationDestinationFinishResult) error {
	if plan.Validate() != nil || result.SessionID != plan.SessionID ||
		result.PhaseOperationID != plan.Operations.SourceConfirm ||
		result.FinishDigest != finish.ProtocolDigest || !result.Confirmed ||
		result.SourcePower != domain.PowerStateStopped {
		return fmt.Errorf("Live migration source confirmation result is invalid")
	}
	return nil
}

type LiveMigrationDestinationResumeRequest struct {
	Plan        LiveMigrationPlan                     `json:"plan"`
	Source      LiveMigrationSourceBeginResult        `json:"source"`
	Destination LiveMigrationDestinationPrepareResult `json:"destination"`
	Perform     LiveMigrationSourcePerformResult      `json:"perform"`
	Finish      LiveMigrationDestinationFinishResult  `json:"finish"`
	Confirm     LiveMigrationSourceConfirmResult      `json:"confirm"`
}

func (request LiveMigrationDestinationResumeRequest) Validate() error {
	if request.Destination.Validate(request.Plan, request.Source) != nil ||
		request.Perform.Validate(request.Plan, request.Destination) != nil ||
		request.Finish.Validate(request.Plan, request.Perform) != nil ||
		request.Confirm.Validate(request.Plan, request.Finish) != nil {
		return fmt.Errorf("Live migration destination resume request is invalid")
	}
	return nil
}

type LiveMigrationDestinationResumeResult struct {
	SessionID           domain.LiveMigrationSessionID `json:"session_id"`
	PhaseOperationID    domain.OperationID            `json:"phase_operation_id"`
	FinishDigest        string                        `json:"finish_digest"`
	Target              ServerTarget                  `json:"target"`
	BindingGeneration   uint64                        `json:"binding_generation"`
	Power               domain.PowerState             `json:"power"`
	ConfigurationDigest string                        `json:"configuration_digest"`
}

func (result LiveMigrationDestinationResumeResult) Validate(plan LiveMigrationPlan,
	finish LiveMigrationDestinationFinishResult) error {
	if plan.Validate() != nil || result.SessionID != plan.SessionID ||
		result.PhaseOperationID != plan.Operations.DestinationResume ||
		result.FinishDigest != finish.ProtocolDigest ||
		!result.Target.Equal(plan.Target) || result.BindingGeneration != plan.DestinationGeneration ||
		result.Power != domain.PowerStateRunning || !digestPattern.MatchString(result.ConfigurationDigest) {
		return fmt.Errorf("Live migration destination resume result is invalid")
	}
	return nil
}

func liveMigrationProtocolDigest(parts ...[]byte) string {
	hasher := sha256.New()
	for _, part := range parts {
		writeDigestPart(hasher, part)
	}
	return "sha256:" + hex.EncodeToString(hasher.Sum(nil))
}

func writeDigestPart(hasher hash.Hash, part []byte) {
	var length [8]byte
	binary.BigEndian.PutUint64(length[:], uint64(len(part)))
	_, _ = hasher.Write(length[:])
	_, _ = hasher.Write(part)
}

func loopbackMigrationTarget(value string) bool {
	const prefix = "tcp://127.0.0.1:"
	if len(value) <= len(prefix) || value[:len(prefix)] != prefix {
		return false
	}
	for _, character := range value[len(prefix):] {
		if character < '0' || character > '9' {
			return false
		}
	}
	return value[len(prefix):] != "0"
}

func LiveMigrationSourceBeginInputDigest(request LiveMigrationSourceBeginRequest) (string, error) {
	if request.Validate() != nil {
		return "", fmt.Errorf("Live migration source begin request is invalid")
	}
	return liveMigrationPhaseInputDigest(MethodLiveMigrationSourceBegin, request)
}

func LiveMigrationDestinationPrepareInputDigest(request LiveMigrationDestinationPrepareRequest) (string, error) {
	if request.Validate() != nil {
		return "", fmt.Errorf("Live migration destination prepare request is invalid")
	}
	return liveMigrationPhaseInputDigest(MethodLiveMigrationDestinationPrepare, request)
}

func LiveMigrationSourcePerformInputDigest(request LiveMigrationSourcePerformRequest) (string, error) {
	if request.Validate() != nil {
		return "", fmt.Errorf("Live migration source perform request is invalid")
	}
	return liveMigrationPhaseInputDigest(MethodLiveMigrationSourcePerform, request)
}

func LiveMigrationDestinationFinishInputDigest(request LiveMigrationDestinationFinishRequest) (string, error) {
	if request.Validate() != nil {
		return "", fmt.Errorf("Live migration destination finish request is invalid")
	}
	return liveMigrationPhaseInputDigest(MethodLiveMigrationDestinationFinish, request)
}

func LiveMigrationSourceConfirmInputDigest(request LiveMigrationSourceConfirmRequest) (string, error) {
	if request.Validate() != nil {
		return "", fmt.Errorf("Live migration source confirmation is invalid")
	}
	return liveMigrationPhaseInputDigest(MethodLiveMigrationSourceConfirm, request)
}

func LiveMigrationDestinationResumeInputDigest(request LiveMigrationDestinationResumeRequest) (string, error) {
	if request.Validate() != nil {
		return "", fmt.Errorf("Live migration destination resume request is invalid")
	}
	return liveMigrationPhaseInputDigest(MethodLiveMigrationDestinationResume, request)
}

func liveMigrationPhaseInputDigest(method Method, request any) (string, error) {
	raw, err := json.Marshal(request)
	if err != nil {
		return "", err
	}
	hasher := sha256.New()
	writeDigestPart(hasher, []byte("virtoka-node:live-migration-phase:v1"))
	writeDigestPart(hasher, []byte(method))
	writeDigestPart(hasher, raw)
	return "sha256:" + hex.EncodeToString(hasher.Sum(nil)), nil
}
