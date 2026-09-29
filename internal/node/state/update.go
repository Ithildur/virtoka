package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/version"
)

// ReleaseUpdateState is the local truth for the sole active update transaction.
type ReleaseUpdateState string

const (
	ReleaseUpdateStaging           ReleaseUpdateState = "staging"
	ReleaseUpdateStaged            ReleaseUpdateState = "staged"
	ReleaseUpdateCandidateHealthy  ReleaseUpdateState = "candidate_healthy"
	ReleaseUpdateActivationPending ReleaseUpdateState = "activation_pending"
	ReleaseUpdateCandidateActive   ReleaseUpdateState = "candidate_active"
	ReleaseUpdateRollbackPending   ReleaseUpdateState = "rollback_pending"
	ReleaseUpdateCommitted         ReleaseUpdateState = "committed"
	ReleaseUpdateRolledBack        ReleaseUpdateState = "rolled_back"
	ReleaseUpdateAborted           ReleaseUpdateState = "aborted"
)

// ReleaseUpdate is a crash-recoverable transition between exactly two signed slots.
type ReleaseUpdate struct {
	SchemaVersion           uint32               `json:"schema_version"`
	ID                      string               `json:"id"`
	CandidateDigest         string               `json:"candidate_digest"`
	CandidateArtifactDigest string               `json:"candidate_artifact_digest"`
	CandidateVersion        string               `json:"candidate_version"`
	CandidateCapabilities   domain.CapabilitySet `json:"candidate_capabilities"`
	PreviousDigest          string               `json:"previous_digest"`
	PreviousVersion         string               `json:"previous_version"`
	PreviousCapabilities    domain.CapabilitySet `json:"previous_capabilities"`
	State                   ReleaseUpdateState   `json:"state"`
	CreatedAt               time.Time            `json:"created_at"`
	UpdatedAt               time.Time            `json:"updated_at"`
}

// BeginReleaseUpdate durably records the candidate before accepting stream bytes.
func (store *Store) BeginReleaseUpdate(update ReleaseUpdate) (ReleaseUpdate, bool, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if err := validateCandidate(update, store.identity); err != nil {
		return ReleaseUpdate{}, false, err
	}
	if store.update != nil && !releaseUpdateTerminal(store.update.State) {
		if sameReleaseUpdate(*store.update, update) {
			return cloneReleaseUpdate(*store.update), true, nil
		}
		return ReleaseUpdate{}, false, ErrConflict
	}
	now := store.now().UTC()
	update.SchemaVersion = schemaVersion
	update.PreviousDigest = store.identity.ReleaseDigest
	update.PreviousVersion = store.identity.Version
	update.PreviousCapabilities = slices.Clone(store.identity.Capabilities)
	update.CandidateCapabilities = nil
	update.State = ReleaseUpdateStaging
	update.CreatedAt = now
	update.UpdatedAt = now
	if err := store.writeReleaseUpdate(update); err != nil {
		return ReleaseUpdate{}, false, err
	}
	store.update = &update
	return cloneReleaseUpdate(update), false, nil
}

// MarkReleaseStaged records that the exact artifact slot is fsynced and immutable.
func (store *Store) MarkReleaseStaged(id string) (ReleaseUpdate, error) {
	return store.transitionReleaseUpdate(id, []ReleaseUpdateState{ReleaseUpdateStaging, ReleaseUpdateStaged}, ReleaseUpdateStaged)
}

// MarkReleaseCandidateHealthy records the exact capability contract proved by
// the signed candidate. Normal Daemon restarts reuse this durable fact instead
// of deriving a new contract from transient Provider availability.
func (store *Store) MarkReleaseCandidateHealthy(id string, capabilities domain.CapabilitySet) (ReleaseUpdate, error) {
	if len(capabilities) == 0 || capabilities.Validate() != nil {
		return ReleaseUpdate{}, fmt.Errorf("candidate Node capabilities are invalid")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.update == nil || store.update.ID != id ||
		(store.update.State != ReleaseUpdateStaged && store.update.State != ReleaseUpdateCandidateHealthy) {
		return ReleaseUpdate{}, ErrConflict
	}
	if store.update.State == ReleaseUpdateCandidateHealthy {
		if !slices.Equal(store.update.CandidateCapabilities, capabilities) {
			return ReleaseUpdate{}, ErrConflict
		}
		return cloneReleaseUpdate(*store.update), nil
	}
	updated := cloneReleaseUpdate(*store.update)
	updated.CandidateCapabilities = slices.Clone(capabilities)
	updated.State = ReleaseUpdateCandidateHealthy
	updated.UpdatedAt = store.now().UTC()
	if err := store.writeReleaseUpdate(updated); err != nil {
		return ReleaseUpdate{}, err
	}
	store.update = &updated
	return cloneReleaseUpdate(updated), nil
}

// BeginReleaseActivation records intent before the current symlink changes.
func (store *Store) BeginReleaseActivation(id string) (ReleaseUpdate, error) {
	return store.transitionReleaseUpdate(id,
		[]ReleaseUpdateState{ReleaseUpdateCandidateHealthy, ReleaseUpdateActivationPending},
		ReleaseUpdateActivationPending)
}

// CommitReleaseUpdate permanently closes the only rollback window.
func (store *Store) CommitReleaseUpdate(id string) (ReleaseUpdate, error) {
	return store.transitionReleaseUpdate(id,
		[]ReleaseUpdateState{ReleaseUpdateCandidateActive, ReleaseUpdateCommitted},
		ReleaseUpdateCommitted)
}

// InspectReleaseUpdate reads the durable transaction without opening or changing
// the Daemon's identity, operations, or in-memory state.
func InspectReleaseUpdate(root string) (ReleaseUpdate, error) {
	if !filepath.IsAbs(root) {
		return ReleaseUpdate{}, fmt.Errorf("Node release inspection path is invalid")
	}
	if err := inspectDirectory(root, 0o700); err != nil {
		return ReleaseUpdate{}, err
	}
	var update ReleaseUpdate
	if err := readEnvelope(filepath.Join(root, "release-update.json"), &update); err != nil {
		return ReleaseUpdate{}, err
	}
	if !validReleaseUpdate(update) {
		return ReleaseUpdate{}, fmt.Errorf("stored Node release update is invalid")
	}
	return update, nil
}

// BeginReleaseRollback records intent before the previous symlink is restored.
func (store *Store) BeginReleaseRollback(id string) (ReleaseUpdate, error) {
	return store.transitionReleaseUpdate(id,
		[]ReleaseUpdateState{ReleaseUpdateActivationPending, ReleaseUpdateCandidateActive, ReleaseUpdateRollbackPending},
		ReleaseUpdateRollbackPending)
}

// AbortReleaseUpdate closes a candidate that never became the running release.
func (store *Store) AbortReleaseUpdate(id string) (ReleaseUpdate, error) {
	return store.transitionReleaseUpdate(id,
		[]ReleaseUpdateState{ReleaseUpdateStaging, ReleaseUpdateStaged, ReleaseUpdateCandidateHealthy, ReleaseUpdateAborted},
		ReleaseUpdateAborted)
}

// RecoverReleaseActivation restores the previous identity after the stable
// supervisor has stopped a candidate that never completed its rollback window.
// No Daemon may be running while this function owns the two state envelopes.
func RecoverReleaseActivation(root, id, candidateDigest, previousDigest string) (bool, error) {
	if !filepath.IsAbs(root) || !safeIdentifier(id) || !validDigest(candidateDigest) || !validDigest(previousDigest) {
		return false, fmt.Errorf("Node release recovery identity is invalid")
	}
	update, err := InspectReleaseUpdate(root)
	if err != nil {
		return false, err
	}
	var identity Identity
	if err := readEnvelope(filepath.Join(root, "identity.json"), &identity); err != nil {
		return false, err
	}
	if update.ID != id || update.CandidateDigest != candidateDigest ||
		update.PreviousDigest != previousDigest {
		return false, fmt.Errorf("Node release recovery does not match durable state")
	}
	if update.State == ReleaseUpdateCommitted {
		return false, nil
	}
	if update.State != ReleaseUpdateActivationPending && update.State != ReleaseUpdateCandidateActive &&
		update.State != ReleaseUpdateRollbackPending && update.State != ReleaseUpdateRolledBack {
		return false, fmt.Errorf("Node release recovery is not legal from %q", update.State)
	}
	if identity.ReleaseDigest != update.CandidateDigest && identity.ReleaseDigest != update.PreviousDigest {
		return false, fmt.Errorf("Node identity is outside the release recovery transaction")
	}
	identity.Version = update.PreviousVersion
	identity.ReleaseDigest = update.PreviousDigest
	identity.Capabilities = slices.Clone(update.PreviousCapabilities)
	if err := writeEnvelope(filepath.Join(root, "identity.json"), identity); err != nil {
		return false, err
	}
	if update.State != ReleaseUpdateRolledBack {
		update.State = ReleaseUpdateRolledBack
		update.UpdatedAt = time.Now().UTC()
		if err := writeEnvelope(filepath.Join(root, "release-update.json"), update); err != nil {
			return false, err
		}
	}
	return true, nil
}

// ReleaseUpdate returns a detached snapshot of the local update journal.
func (store *Store) ReleaseUpdate() (ReleaseUpdate, bool) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.update == nil {
		return ReleaseUpdate{}, false
	}
	return cloneReleaseUpdate(*store.update), true
}

// BusinessAllowed keeps a candidate Node inside the maintenance surface until
// the release transaction commits or rolls back. Lease acquisition/renewal is
// the sole business-v1 exception because privileged maintenance calls still
// require a current controller lease after Daemon restart.
func (store *Store) BusinessAllowed(method nodeproto.Method) bool {
	store.mu.Lock()
	defer store.mu.Unlock()
	if method == nodeproto.MethodLeaseAcquire || method == nodeproto.MethodLeaseRenew {
		return true
	}
	if store.removal != nil {
		return false
	}
	if store.update == nil {
		return true
	}
	switch store.update.State {
	case ReleaseUpdateActivationPending, ReleaseUpdateCandidateActive, ReleaseUpdateRollbackPending:
		return false
	default:
		return true
	}
}

func (store *Store) transitionReleaseUpdate(id string, allowed []ReleaseUpdateState, next ReleaseUpdateState) (ReleaseUpdate, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.update == nil || store.update.ID != id || !slices.Contains(allowed, store.update.State) {
		return ReleaseUpdate{}, ErrConflict
	}
	if store.update.State == next {
		return cloneReleaseUpdate(*store.update), nil
	}
	updated := cloneReleaseUpdate(*store.update)
	updated.State = next
	updated.UpdatedAt = store.now().UTC()
	if err := store.writeReleaseUpdate(updated); err != nil {
		return ReleaseUpdate{}, err
	}
	store.update = &updated
	return cloneReleaseUpdate(updated), nil
}

// configuredRelease validates the running binary against durable facts without
// writing them. A transition can also finish an interrupted identity write.
func (store *Store) configuredRelease(version, digest string,
	capabilities domain.CapabilitySet) (Identity, *ReleaseUpdate, error) {
	identity := store.identity
	current := identity.Version == version && identity.ReleaseDigest == digest
	if current && !slices.Equal(identity.Capabilities, capabilities) {
		return Identity{}, nil, fmt.Errorf("configured Node capabilities differ from durable release contract")
	}
	if store.update == nil {
		if current {
			return identity, nil, nil
		}
		return Identity{}, nil, fmt.Errorf("configured Node release does not match durable identity")
	}
	updated := cloneReleaseUpdate(*store.update)
	switch {
	case updated.State == ReleaseUpdateActivationPending &&
		updated.CandidateVersion == version && updated.CandidateDigest == digest:
		if !current && !slices.Equal(updated.CandidateCapabilities, capabilities) {
			return Identity{}, nil, fmt.Errorf("configured Node capabilities differ from candidate contract")
		}
		updated.State = ReleaseUpdateCandidateActive
	case updated.State == ReleaseUpdateRollbackPending &&
		updated.PreviousVersion == version && updated.PreviousDigest == digest:
		if !current && !slices.Equal(updated.PreviousCapabilities, capabilities) {
			return Identity{}, nil, fmt.Errorf("configured Node capabilities differ from rollback contract")
		}
		updated.State = ReleaseUpdateRolledBack
	default:
		if current {
			return identity, nil, nil
		}
		return Identity{}, nil, fmt.Errorf("configured Node release does not match the active update transition")
	}
	identity.Version = version
	identity.ReleaseDigest = digest
	identity.Capabilities = slices.Clone(capabilities)
	return identity, &updated, nil
}

func (store *Store) commitConfiguredRelease(identity Identity, transition *ReleaseUpdate) error {
	if transition == nil {
		return nil
	}
	if identity.Version != store.identity.Version ||
		identity.ReleaseDigest != store.identity.ReleaseDigest {
		if err := store.writeEnvelope(filepath.Join(store.root, "identity.json"), identity); err != nil {
			return err
		}
		store.identity = identity
	}
	transition.UpdatedAt = store.now().UTC()
	if err := store.writeReleaseUpdate(*transition); err != nil {
		return err
	}
	store.update = transition
	return nil
}

func (store *Store) loadReleaseUpdate() error {
	update, err := InspectReleaseUpdate(store.root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("read Node release update: %w", err)
	}
	store.update = &update
	return nil
}

func (store *Store) writeReleaseUpdate(update ReleaseUpdate) error {
	return store.writeEnvelope(filepath.Join(store.root, "release-update.json"), update)
}

func validateCandidate(update ReleaseUpdate, identity Identity) error {
	if !safeIdentifier(update.ID) || !version.Newer(update.CandidateVersion, identity.Version) ||
		!validDigest(update.CandidateDigest) || !validDigest(update.CandidateArtifactDigest) ||
		!safeVersion(update.CandidateVersion) {
		return fmt.Errorf("Node release candidate is invalid")
	}
	return nil
}

func validReleaseUpdate(update ReleaseUpdate) bool {
	if update.SchemaVersion != schemaVersion || !safeIdentifier(update.ID) ||
		!version.Newer(update.CandidateVersion, update.PreviousVersion) ||
		!validDigest(update.CandidateDigest) || !validDigest(update.CandidateArtifactDigest) ||
		!validDigest(update.PreviousDigest) || !safeVersion(update.CandidateVersion) ||
		!safeVersion(update.PreviousVersion) || update.CreatedAt.IsZero() || update.UpdatedAt.Before(update.CreatedAt) {
		return false
	}
	if len(update.PreviousCapabilities) == 0 || update.PreviousCapabilities.Validate() != nil ||
		update.CandidateCapabilities.Validate() != nil {
		return false
	}
	if update.State != ReleaseUpdateStaging && update.State != ReleaseUpdateStaged &&
		update.State != ReleaseUpdateAborted &&
		len(update.CandidateCapabilities) == 0 {
		return false
	}
	switch update.State {
	case ReleaseUpdateStaging, ReleaseUpdateStaged, ReleaseUpdateCandidateHealthy,
		ReleaseUpdateActivationPending, ReleaseUpdateCandidateActive,
		ReleaseUpdateRollbackPending, ReleaseUpdateCommitted, ReleaseUpdateRolledBack,
		ReleaseUpdateAborted:
		return true
	default:
		return false
	}
}

func sameReleaseUpdate(left, right ReleaseUpdate) bool {
	return left.ID == right.ID &&
		left.CandidateDigest == right.CandidateDigest &&
		left.CandidateArtifactDigest == right.CandidateArtifactDigest &&
		left.CandidateVersion == right.CandidateVersion
}

func cloneReleaseUpdate(update ReleaseUpdate) ReleaseUpdate {
	update.CandidateCapabilities = slices.Clone(update.CandidateCapabilities)
	update.PreviousCapabilities = slices.Clone(update.PreviousCapabilities)
	return update
}

func releaseUpdateTerminal(state ReleaseUpdateState) bool {
	return state == ReleaseUpdateCommitted || state == ReleaseUpdateRolledBack || state == ReleaseUpdateAborted
}

func safeVersion(value string) bool {
	return len(value) <= 64 && version.Validate(value) == nil
}

// Inspection is the read-only candidate view of durable Node state.
type Inspection struct {
	Identity Identity
	Update   *ReleaseUpdate
}

// Inspect validates identity, journal, and update envelopes without changing state.
func Inspect(root string, profile domain.NodeProfile) (Inspection, error) {
	if !filepath.IsAbs(root) || profile.ProviderKind() == "" {
		return Inspection{}, fmt.Errorf("Node inspection target is invalid")
	}
	store := &Store{root: root, operations: filepath.Join(root, "operations"), journal: make(map[domain.OperationID]Operation)}
	if err := store.loadReleaseState(profile); err != nil {
		return Inspection{}, err
	}
	inspection := Inspection{Identity: store.Identity()}
	if store.update != nil {
		update := cloneReleaseUpdate(*store.update)
		inspection.Update = &update
	}
	return inspection, nil
}

func (store *Store) loadReleaseState(profile domain.NodeProfile) error {
	if err := inspectDirectory(store.root, 0o700); err != nil {
		return err
	}
	if err := inspectDirectory(store.operations, 0o700); err != nil {
		return err
	}
	if err := readEnvelope(filepath.Join(store.root, "identity.json"), &store.identity); err != nil {
		return err
	}
	if store.identity.SchemaVersion != schemaVersion || store.identity.Profile != profile ||
		!safeIdentifier(store.identity.InstallationID) || !safeVersion(store.identity.Version) ||
		!validDigest(store.identity.ReleaseDigest) ||
		store.identity.BusinessProtocol == "" || store.identity.Capabilities.Validate() != nil {
		return fmt.Errorf("Node identity is invalid")
	}
	if err := store.loadJournal(); err != nil {
		return err
	}
	if err := store.loadReleaseUpdate(); err != nil {
		return err
	}
	return nil
}

func inspectDirectory(path string, mode os.FileMode) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || stat.Uid != 0 || info.Mode().Perm() != mode {
		return fmt.Errorf("Node state directory is unsafe")
	}
	return nil
}
