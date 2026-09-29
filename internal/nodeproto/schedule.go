package nodeproto

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// Schedule is a durable authorization to execute local backup creation.
// Payload may contain repository credentials and must be encrypted at rest.
type Schedule struct {
	ID              string    `json:"id"`
	Revision        uint64    `json:"revision"`
	AnchorAt        time.Time `json:"anchor_at"`
	IntervalSeconds uint32    `json:"interval_seconds"`
	Method          Method    `json:"method"`
	Payload         []byte    `json:"payload"`
	FullAfter       time.Time `json:"full_after,omitzero"`
}

// ScheduleSync replaces the current local plan set after a controller write.
// Removing a plan prevents future occurrences; accepted work keeps its owner.
type ScheduleSync struct {
	InstallationID string     `json:"installation_id"`
	Generation     uint64     `json:"generation"`
	Schedules      []Schedule `json:"schedules"`
}

// ScheduleStatus distinguishes desired configuration from a durable Node ACK.
type ScheduleStatus struct {
	Generation      uint64   `json:"generation"`
	ActiveRevisions []uint64 `json:"active_revisions"`
}

// ScheduleRun identifies one occurrence independently of connection retries.
type ScheduleRun struct {
	ScheduleID  string          `json:"schedule_id"`
	Revision    uint64          `json:"revision"`
	ScheduledAt time.Time       `json:"scheduled_at"`
	Method      Method          `json:"method"`
	Operation   OperationStatus `json:"operation"`
	Intent      []byte          `json:"intent"`
}

// ScheduleReceipts pulls a bounded set and acknowledges committed occurrences.
type ScheduleReceipts struct {
	After       domain.OperationID   `json:"after,omitempty"`
	Acknowledge []domain.OperationID `json:"acknowledge,omitempty"`
	Limit       uint32               `json:"limit"`
}

// ScheduleReceiptPage reports both applied configuration and occurrence facts.
type ScheduleReceiptPage struct {
	Generation      uint64             `json:"generation"`
	ActiveRevisions []uint64           `json:"active_revisions"`
	Runs            []ScheduleRun      `json:"runs"`
	Next            domain.OperationID `json:"next,omitempty"`
}

// Validate checks the fixed local action and its immutable execution template.
func (schedule Schedule) Validate() error {
	if !nodeIdentifierPattern.MatchString(schedule.ID) || schedule.Revision == 0 || schedule.AnchorAt.IsZero() ||
		schedule.IntervalSeconds != 0 && (schedule.IntervalSeconds < 60 || schedule.IntervalSeconds > 366*24*3600) {
		return fmt.Errorf("schedule identity or cadence is invalid")
	}
	frame, err := schedule.FrameAt(schedule.AnchorAt)
	clear(frame.Payload)
	return err
}

// OccurrenceID is stable across process restarts and retransmission.
func (schedule Schedule) OccurrenceID(at time.Time) domain.OperationID {
	hash := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d\x00%s", schedule.ID, schedule.Revision, at.UTC().Format(time.RFC3339Nano))))
	return domain.OperationID("local_" + hex.EncodeToString(hash[:]))
}

// FrameAt derives a single task without consulting the controller or its lease.
func (schedule Schedule) FrameAt(at time.Time) (Frame, error) {
	return schedule.frameAt(at, true)
}

// IntentAt derives the secret-free occurrence used to verify a local receipt.
func (schedule Schedule) IntentAt(at time.Time) (Frame, error) {
	return schedule.frameAt(at, false)
}

func (schedule Schedule) frameAt(at time.Time, withSecrets bool) (Frame, error) {
	if schedule.Method != MethodBackupCreate {
		return Frame{}, fmt.Errorf("only backup creation can be scheduled locally")
	}
	var request BackupCreateRequest
	if err := json.Unmarshal(schedule.Payload, &request); err != nil {
		return Frame{}, err
	}
	defer request.Repository.Secrets.Clear()
	id := schedule.OccurrenceID(at)
	request.Operation.OperationID = id
	request.BackupID = domain.BackupID("backup_" + string(id))
	if !schedule.FullAfter.IsZero() && !at.Before(schedule.FullAfter) {
		request.Method = domain.BackupMethodFull
		request.BaseBackupID, request.BaseCheckpoint, request.ChainDepth = "", "", 0
	}
	if request.Method == domain.BackupMethodFull {
		request.ChainRootID = request.BackupID
	}
	if request.Checkpoint != "" {
		request.Checkpoint = "checkpoint_" + string(id)
	}
	if request.Repository.Driver == domain.BackupRepositoryPBS {
		request.BackupTimeUnix = at.Unix()
	}
	var err error
	request.Operation.InputDigest, err = BackupCreateInputDigest(request)
	if err != nil {
		return Frame{}, err
	}
	if withSecrets {
		err = request.Validate()
	} else {
		request.Repository.ClearSecrets()
		err = request.ValidateIntent()
	}
	if err != nil {
		return Frame{}, err
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return Frame{}, err
	}
	return Frame{Header: Header{Protocol: ProtocolBusinessV1, Method: schedule.Method, OperationID: string(id)}, Payload: payload}, nil
}
