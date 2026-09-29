package state

import (
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// HostTopologyResource covers the complete local topology, independently of
// component revisions. NIC policy has its own resource and may advance while
// an interrupted migration is being resolved.
func HostTopologyResource() Resource {
	return Resource{Kind: domain.ResourceKindHostNetwork, ID: "topology"}
}

// These are projections of encrypted phase facts, not a second journal.
// Finish releases topology ownership; Resume separately grants activation.
type liveMigrationFacts struct {
	source      domain.OwnershipMarker
	destination domain.OwnershipMarker
	dispatched  bool
	finished    bool
	resumed     bool
}

// All projection reads and writes share Store.mu with ordinary Operations.
// The projection is needed for topology mutation and startup activation.
// Protocol cookies and XML are not retained in this index.
func (store *Store) loadLiveMigrations() error {
	if store.liveMigrations != nil || store.liveMigrationPhases == "" {
		return nil
	}
	entries, err := os.ReadDir(store.liveMigrationPhases)
	if err != nil {
		return err
	}
	store.liveMigrations = make(map[domain.LiveMigrationSessionID]liveMigrationFacts)
	for _, entry := range entries {
		// writeEnvelope commits by rename. A process exit can leave its
		// unpublished temporary file, which is not a dispatched phase fact.
		if !entry.IsDir() && strings.HasPrefix(entry.Name(), ".state-") {
			continue
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			store.liveMigrations = nil
			return fmt.Errorf("unexpected Node migration phase entry %q", entry.Name())
		}
		phase, err := store.readLiveMigrationPhase(filepath.Join(store.liveMigrationPhases, entry.Name()))
		if err != nil {
			store.liveMigrations = nil
			return err
		}
		store.indexLiveMigration(phase)
		clear(phase.Result)
	}
	return nil
}

func (store *Store) indexLiveMigration(phase LiveMigrationPhase) {
	state := store.liveMigrations[phase.SessionID]
	switch phase.Method {
	case nodeproto.MethodLiveMigrationSourceBegin:
		if phase.State != LiveMigrationPhaseIntent {
			state.source = phase.Marker
		}
	case nodeproto.MethodLiveMigrationDestinationPrepare:
		state.dispatched = state.dispatched || phase.State != LiveMigrationPhaseIntent
		if phase.State != LiveMigrationPhaseIntent {
			state.destination = phase.Marker
		}
	case nodeproto.MethodLiveMigrationDestinationFinish:
		state.finished = state.finished || phase.State == LiveMigrationPhaseSucceeded
	case nodeproto.MethodLiveMigrationDestinationResume:
		state.resumed = state.resumed || phase.State == LiveMigrationPhaseSucceeded
	default:
		return
	}
	store.liveMigrations[phase.SessionID] = state
}

func (store *Store) migrationTopologyBusy() (bool, error) {
	if err := store.loadLiveMigrations(); err != nil {
		return false, err
	}
	for id, state := range store.liveMigrations {
		if state.dispatched && !state.finished &&
			!store.liveMigrationEndpointResolved(id, nodeproto.DataTransferDestination) {
			return true, nil
		}
	}
	return false, nil
}

func (store *Store) allowLiveMigrationDispatch(phase LiveMigrationPhase) error {
	role := nodeproto.DataTransferSource
	switch phase.Method {
	case nodeproto.MethodLiveMigrationDestinationPrepare, nodeproto.MethodLiveMigrationDestinationFinish,
		nodeproto.MethodLiveMigrationDestinationResume:
		role = nodeproto.DataTransferDestination
	}
	if store.liveMigrationEndpointResolved(phase.SessionID, role) {
		return ErrConflict
	}
	if phase.Method != nodeproto.MethodLiveMigrationDestinationPrepare {
		return nil
	}
	if err := store.loadLiveMigrations(); err != nil {
		return err
	}
	if store.liveMigrations[phase.SessionID].finished {
		return ErrConflict
	}
	for _, operation := range store.journal {
		if !operation.State.Terminal() && slices.Contains(operation.Resources, HostTopologyResource()) {
			return ErrConflict
		}
	}
	return nil
}

func (store *Store) liveMigrationEndpointResolved(id domain.LiveMigrationSessionID,
	role nodeproto.DataTransferRole) bool {
	for _, operation := range store.journal {
		if operation.State != domain.OperationStateSucceeded ||
			operation.Method != nodeproto.MethodLiveMigrationEndpointRecover &&
				operation.Method != nodeproto.MethodLiveMigrationEndpointCleanup {
			continue
		}
		var result nodeproto.LiveMigrationEndpointResult
		if json.Unmarshal(operation.Result, &result) != nil || result.Validate() != nil ||
			result.SessionID != id || result.Role != role {
			continue
		}
		if operation.Method == nodeproto.MethodLiveMigrationEndpointCleanup && result.Removed ||
			operation.Method == nodeproto.MethodLiveMigrationEndpointRecover &&
				result.Power == domain.PowerStateRunning && !result.Autostart {
			return true
		}
	}
	return false
}
