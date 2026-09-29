package nodeproto

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
)

// LiveMigrationEndpointObserveRequest reads one exact source or destination
// incarnation after the coordinator lost a definitive phase result. It never
// authorizes a Provider write.
type LiveMigrationEndpointObserveRequest struct {
	Plan LiveMigrationPlan `json:"plan"`
	Role DataTransferRole  `json:"role"`
}

func (request LiveMigrationEndpointObserveRequest) Validate() error {
	if request.Plan.Validate() != nil ||
		(request.Role != DataTransferSource && request.Role != DataTransferDestination) {
		return fmt.Errorf("Live migration endpoint observation is invalid")
	}
	return nil
}

// LiveMigrationEndpointResult is an exact endpoint and copied-object
// observation. Removed also requires the endpoint's firmware state to be absent.
type LiveMigrationEndpointResult struct {
	SessionID           domain.LiveMigrationSessionID `json:"session_id"`
	ParentOperationID   domain.OperationID            `json:"parent_operation_id"`
	Role                DataTransferRole              `json:"role"`
	Target              ServerTarget                  `json:"target"`
	Generation          uint64                        `json:"generation"`
	Present             bool                          `json:"present"`
	Power               domain.PowerState             `json:"power"`
	Autostart           bool                          `json:"autostart"`
	ConfigurationDigest string                        `json:"configuration_digest,omitempty"`
	VolumeIDs           []string                      `json:"volume_ids,omitempty"`
	Removed             bool                          `json:"removed"`
}

func (result LiveMigrationEndpointResult) Validate() error {
	if !nodeIdentifierPattern.MatchString(string(result.SessionID)) ||
		!nodeIdentifierPattern.MatchString(string(result.ParentOperationID)) ||
		(result.Role != DataTransferSource && result.Role != DataTransferDestination) ||
		result.Target.Validate() != nil || result.Target.Native == nil || result.Generation == 0 ||
		result.Removed && (result.Present || len(result.VolumeIDs) != 0) {
		return fmt.Errorf("Live migration endpoint result is invalid")
	}
	if result.Present {
		if result.Power != domain.PowerStateRunning && result.Power != domain.PowerStatePaused &&
			result.Power != domain.PowerStateStopped || !digestPattern.MatchString(result.ConfigurationDigest) {
			return fmt.Errorf("Live migration endpoint result is invalid")
		}
	} else if result.Power != domain.PowerStateUnknown || result.Autostart || result.ConfigurationDigest != "" {
		return fmt.Errorf("Live migration absent endpoint result is invalid")
	}
	for index, id := range result.VolumeIDs {
		if !nodeIdentifierPattern.MatchString(id) || index > 0 && result.VolumeIDs[index-1] >= id {
			return fmt.Errorf("Live migration endpoint Volume set is invalid")
		}
	}
	return nil
}

// Matches binds a structurally valid observation to one immutable session
// plan and rejects object identities that are not owned by that endpoint.
func (result LiveMigrationEndpointResult) Matches(plan LiveMigrationPlan,
	role DataTransferRole) bool {
	if result.Validate() != nil || plan.Validate() != nil || result.SessionID != plan.SessionID ||
		result.ParentOperationID != plan.OperationID || result.Role != role || !result.Target.Equal(plan.Target) {
		return false
	}
	generation := plan.SourceGeneration
	if role == DataTransferDestination {
		generation = plan.DestinationGeneration
	}
	if result.Generation != generation {
		return false
	}
	wanted := make(map[string]struct{}, len(plan.Volumes))
	for _, volume := range plan.Volumes {
		wanted[volume.VolumeID] = struct{}{}
	}
	for _, id := range result.VolumeIDs {
		if _, exists := wanted[id]; !exists {
			return false
		}
	}
	return true
}

// HasCompleteVolumeSet distinguishes a runnable retained endpoint from a
// partially cleaned endpoint.
func (result LiveMigrationEndpointResult) HasCompleteVolumeSet(plan LiveMigrationPlan) bool {
	return slices.Equal(result.VolumeIDs, liveMigrationVolumeIDs(plan))
}

// LiveMigrationEndpointRecoverRequest makes the selected exact endpoint the
// sole running copy after policy, Binding, and Meter boundaries are committed.
type LiveMigrationEndpointRecoverRequest struct {
	Operation                   OperationMeta     `json:"operation"`
	Plan                        LiveMigrationPlan `json:"plan"`
	Role                        DataTransferRole  `json:"role"`
	ExpectedConfigurationDigest string            `json:"expected_configuration_digest"`
	NICPolicyGeneration         uint64            `json:"nic_policy_generation"`
	NICPolicyDigest             string            `json:"nic_policy_digest"`
}

func (request LiveMigrationEndpointRecoverRequest) Validate() error {
	if request.Operation.Validate() != nil || request.Plan.Validate() != nil ||
		(request.Role != DataTransferSource && request.Role != DataTransferDestination) ||
		request.Operation.OperationID == request.Plan.OperationID ||
		!digestPattern.MatchString(request.ExpectedConfigurationDigest) ||
		request.NICPolicyGeneration == 0 || !digestPattern.MatchString(request.NICPolicyDigest) {
		return fmt.Errorf("Live migration endpoint recovery is invalid")
	}
	generation := request.Plan.SourceGeneration
	if request.Role == DataTransferDestination {
		generation = request.Plan.DestinationGeneration
	}
	if request.Operation.BindingGeneration != generation {
		return fmt.Errorf("Live migration endpoint recovery generation is invalid")
	}
	return nil
}

// LiveMigrationEndpointCleanupRequest deletes only the explicitly discarded
// stopped source or paused/stopped destination and its non-shared objects.
type LiveMigrationEndpointCleanupRequest struct {
	RetryToken                  uint32            `json:"retry_token,omitempty"`
	Operation                   OperationMeta     `json:"operation"`
	Plan                        LiveMigrationPlan `json:"plan"`
	Role                        DataTransferRole  `json:"role"`
	ExpectedConfigurationDigest string            `json:"expected_configuration_digest,omitempty"`
}

func (request LiveMigrationEndpointCleanupRequest) Validate() error {
	if request.Operation.Validate() != nil || request.Plan.Validate() != nil ||
		request.Operation.OperationID == request.Plan.OperationID ||
		(request.Role != DataTransferSource && request.Role != DataTransferDestination) ||
		request.ExpectedConfigurationDigest != "" &&
			!digestPattern.MatchString(request.ExpectedConfigurationDigest) {
		return fmt.Errorf("Live migration endpoint cleanup is invalid")
	}
	generation := request.Plan.SourceGeneration
	if request.Role == DataTransferDestination {
		generation = request.Plan.DestinationGeneration
	}
	if request.Operation.BindingGeneration != generation {
		return fmt.Errorf("Live migration endpoint cleanup generation is invalid")
	}
	return nil
}

func LiveMigrationEndpointRecoverInputDigest(request LiveMigrationEndpointRecoverRequest) (string, error) {
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	if request.Validate() != nil {
		return "", fmt.Errorf("Live migration endpoint recovery is invalid")
	}
	return typedOperationDigest(MethodLiveMigrationEndpointRecover, request)
}

func LiveMigrationEndpointCleanupInputDigest(request LiveMigrationEndpointCleanupRequest) (string, error) {
	request.RetryToken = 0
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	if request.Validate() != nil {
		return "", fmt.Errorf("Live migration endpoint cleanup is invalid")
	}
	return typedOperationDigest(MethodLiveMigrationEndpointCleanup, request)
}

func liveMigrationVolumeIDs(plan LiveMigrationPlan) []string {
	ids := make([]string, 0, len(plan.Volumes))
	for _, volume := range plan.Volumes {
		ids = append(ids, volume.VolumeID)
	}
	slices.Sort(ids)
	return ids
}
