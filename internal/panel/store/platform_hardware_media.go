package store

import (
	"context"
	"encoding/json/v2"
	"errors"

	"github.com/Ithildur/virtoka/internal/domain"
)

func readHardwareMedia(ctx context.Context, reader sqlReader, serverID domain.ServerID, slot uint8) (string, domain.HardwareMediaTarget, error) {
	goal := domain.HardwareMediaTarget{Slot: slot}
	var assignment string
	err := reader.QueryRowContext(ctx, `SELECT media.id, copy.revision_id FROM server_media_assignments media
		JOIN image_copies copy ON copy.id = media.image_copy_id WHERE media.server_id = ? AND media.slot = ?
		AND media.state NOT IN ('ejected', 'failed')`, serverID, slot).Scan(&assignment, &goal.ImageRevisionID)
	if errorsIsNoRows(err) {
		return "", goal, nil
	}
	if err != nil {
		return "", goal, err
	}
	return assignment, goal, nil
}

func (tx *PlatformTx) hardwareMediaTarget(ctx context.Context, serverID domain.ServerID, input domain.OperationCreate) (domain.HardwareMediaTarget, error) {
	var goal domain.HardwareMediaTarget
	if input.Type == domain.OperationTypeServerMediaMount {
		var selection domain.MountMediaIntent
		if err := json.Unmarshal(input.Input, &selection); err != nil {
			return goal, err
		}
		if selection.ImageRevisionID == "" || selection.Slot > 3 {
			return goal, ErrInvalid
		}
		goal.Slot, goal.ImageRevisionID = selection.Slot, selection.ImageRevisionID
		if err := tx.requirePlanMedia(ctx, serverID, goal.ImageRevisionID); err != nil {
			return goal, err
		}
	} else {
		var selection domain.EjectMediaIntent
		if err := json.Unmarshal(input.Input, &selection); err != nil {
			return goal, err
		}
		assignment, err := tx.getMediaAssignment(ctx, selection.AssignmentID)
		if err != nil {
			return goal, err
		}
		if assignment.ServerID != serverID || assignment.BindingGeneration != input.BindingGeneration || assignment.State != domain.MediaAssignmentMounted {
			return goal, ErrConflict
		}
		goal.Slot = assignment.Slot
	}
	return goal, nil
}

// PrepareShutdownMedia pins the application's ISO copies and holds shutdown until they are ready.
func (s *Platform) PrepareShutdownMedia(ctx context.Context, stop domain.Operation, binding domain.ServerBinding) (domain.Operation, bool, error) {
	ready := true
	err := s.Write(ctx, func(tx *PlatformTx) error {
		rows, err := tx.rw.QueryContext(ctx, `SELECT change.id, change.target_json #>> '{media,image_revision_id}', COALESCE(copy.state, '')
			FROM native_hardware_steps step JOIN native_hardware_changes change ON change.application_id = step.application_id
			LEFT JOIN image_copies copy ON copy.id = change.image_copy_id
			WHERE step.operation_id = ? AND change.target_json #>> '{media,image_revision_id}' IS NOT NULL
			ORDER BY change.id`, stop.ID)
		if err != nil {
			return err
		}
		type selection struct {
			change   domain.OperationID
			revision domain.ImageRevisionID
			state    string
		}
		var selections []selection
		for rows.Next() {
			var item selection
			if err := rows.Scan(&item.change, &item.revision, &item.state); err != nil {
				rows.Close()
				return err
			}
			selections = append(selections, item)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, item := range selections {
			var failure string
			if item.state == "" {
				copy, _, err := tx.prepareMediaCopy(ctx, stop, binding, item.revision)
				if err == nil {
					if _, err := tx.rw.ExecContext(ctx, `UPDATE native_hardware_changes SET image_copy_id = ? WHERE id = ?`, copy.ID, item.change); err != nil {
						return err
					}
					item.state = copy.State
				} else if errors.Is(err, ErrConflict) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrInvalid) {
					failure = err.Error()
				} else {
					return err
				}
			}
			switch item.state {
			case "ready":
			case "staging":
				ready = false
			default:
				ready = false
				stop, err = tx.FinishOperation(ctx, stop.ID, domain.OperationStateQueued, OperationFinish{
					State: domain.OperationStateFailed, Phase: "image_copy_failed", ErrorCode: "image_copy_failed", ErrorMessage: failure})
				return err
			}
		}
		return nil
	})
	return stop, ready && err == nil, err
}
