package state

import (
	"encoding/json/v2"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// OnBootExclusions returns incarnations whose migration has not granted local
// activation. The user's OnBoot preference and the Provider XML stay unchanged.
// Cleanup never grants activation; only an explicit recovery or destination
// resume may restore it for the exact incarnation.
func (store *Store) OnBootExclusions() ([]domain.OwnershipMarker, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.localActivationExclusions()
}

func (store *Store) localActivationExclusions() ([]domain.OwnershipMarker, error) {
	if err := store.loadLiveMigrations(); err != nil {
		return nil, err
	}
	var excluded []domain.OwnershipMarker
	for id, facts := range store.liveMigrations {
		if facts.source.Generation != 0 && !store.liveMigrationRecovered(id, nodeproto.DataTransferSource, facts.source) {
			excluded = append(excluded, facts.source)
		}
		if facts.destination.Generation != 0 && !facts.resumed &&
			!store.liveMigrationRecovered(id, nodeproto.DataTransferDestination, facts.destination) {
			excluded = append(excluded, facts.destination)
		}
	}
	for _, operation := range store.journal {
		source, found, err := migrationSource(operation)
		if err != nil {
			return nil, err
		}
		if found && source.target.Native != nil && sourceDispatched(operation) && !store.sourceRolledBack(source) {
			excluded = append(excluded, domain.OwnershipMarker{ServerID: source.target.ServerID,
				IncarnationID: source.target.IncarnationID, Generation: source.generation})
		}
	}
	return excluded, nil
}

func (store *Store) liveMigrationRecovered(id domain.LiveMigrationSessionID,
	role nodeproto.DataTransferRole, marker domain.OwnershipMarker) bool {
	for _, operation := range store.journal {
		if operation.State != domain.OperationStateSucceeded || operation.Method != nodeproto.MethodLiveMigrationEndpointRecover {
			continue
		}
		var result nodeproto.LiveMigrationEndpointResult
		if json.Unmarshal(operation.Result, &result) != nil || result.Validate() != nil {
			continue
		}
		if result.SessionID == id && result.Role == role && result.Power == domain.PowerStateRunning && !result.Autostart &&
			result.Target.ServerID == marker.ServerID && result.Target.IncarnationID == marker.IncarnationID &&
			result.Generation == marker.Generation {
			return true
		}
	}
	return false
}
