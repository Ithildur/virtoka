// Package state owns crash-recoverable Node identity, lease, and Operation facts.
package state

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Ithildur/virtoka/internal/credential"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const schemaVersion = 7

var (
	// ErrConflict means an immutable identity or active resource lock differs.
	ErrConflict = errors.New("node state conflict")
	// ErrLeaseHeld means another lineage or a newer process epoch owns control.
	ErrLeaseHeld = errors.New("controller lease is held")
	// ErrLeaseInvalid means a privileged request did not prove the current lease.
	ErrLeaseInvalid = errors.New("controller lease is invalid")
)

// Identity is the persistent, profile-fixed Node installation fact.
type Identity struct {
	SchemaVersion    uint32               `json:"schema_version"`
	InstallationID   string               `json:"installation_id"`
	Profile          domain.NodeProfile   `json:"profile"`
	Version          string               `json:"version"`
	ReleaseDigest    string               `json:"release_digest"`
	BusinessProtocol nodeproto.Protocol   `json:"business_protocol"`
	Capabilities     domain.CapabilitySet `json:"capabilities"`
	CreatedAt        time.Time            `json:"created_at"`
}

// HostState is the current kernel boot incarnation observed by this Node
// installation. It is separate from immutable installation identity because a
// normal Host reboot must not create a new Node identity.
type HostState struct {
	SchemaVersion   uint32        `json:"schema_version"`
	BootID          string        `json:"boot_id"`
	ObservedAt      time.Time     `json:"observed_at"`
	OnBootCompleted bool          `json:"on_boot_completed"`
	OnBootPlanned   bool          `json:"on_boot_planned,omitzero"`
	OnBootQueue     []OnBootEntry `json:"on_boot_queue,omitempty"`
}

// Resource identifies a local backend lock independently of Manager process state.
type Resource struct {
	Kind       domain.ResourceKind `json:"kind"`
	ID         string              `json:"id"`
	Generation uint64              `json:"generation,omitempty"`
}

// Operation is one durable Node intent and Provider outcome.
type Operation struct {
	RetainedVolume    *nodeproto.VolumeRetention `json:"retained_volume,omitempty"`
	Deletion          *nodeproto.DeletionReview  `json:"deletion,omitempty"`
	SchemaVersion     uint32                     `json:"schema_version"`
	ID                domain.OperationID         `json:"id"`
	InputDigest       string                     `json:"input_digest"`
	Method            nodeproto.Method           `json:"method"`
	BindingGeneration uint64                     `json:"binding_generation"`
	Intent            json.RawMessage            `json:"intent"`
	Resources         []Resource                 `json:"resources"`
	State             domain.OperationState      `json:"state"`
	Phase             string                     `json:"phase"`
	ProviderTaskRef   string                     `json:"provider_task_ref,omitempty"`
	ErrorCode         string                     `json:"error_code,omitempty"`
	LastRetryToken    uint32                     `json:"last_retry_token,omitempty"`
	Result            json.RawMessage            `json:"result,omitempty"`
	CreatedAt         time.Time                  `json:"created_at"`
	UpdatedAt         time.Time                  `json:"updated_at"`
}

// Lease is persisted without its bearer token.
type Lease struct {
	SchemaVersion   uint32    `json:"schema_version"`
	ID              string    `json:"id"`
	PanelInstanceID string    `json:"panel_instance_id"`
	ControllerEpoch uint64    `json:"controller_epoch"`
	TokenHash       string    `json:"token_hash"`
	IssuedAt        time.Time `json:"issued_at"`
	ExpiresAt       time.Time `json:"expires_at"`
}

// Store serializes Node facts through atomic fsync+rename writes.
type Store struct {
	root                string
	operations          string
	artifacts           string
	liveMigrationPhases string
	liveMigrations      map[domain.LiveMigrationSessionID]liveMigrationFacts
	artifactKey         *credential.Keyring
	now                 func() time.Time
	mu                  sync.Mutex
	identity            Identity
	host                HostState
	lease               *Lease
	update              *ReleaseUpdate
	removal             *Removal
	appliedHost         *domain.AppliedHostState
	nicPolicySlot       uint8
	journal             map[domain.OperationID]Operation
	journalFailures     chan error
	executionKey        *credential.Keyring
	scheduleMu          sync.Mutex // Serializes schedule replacement and preparation; acquired before mu.
	schedules           scheduleState
	scheduledRuns       map[domain.OperationID]scheduledRun
	scheduledCursor     domain.OperationID
}

// Open initializes or validates one fixed-profile state directory.
func Open(root, installationID string, profile domain.NodeProfile, nodeVersion, releaseDigest string, capabilities domain.CapabilitySet) (*Store, error) {
	if root == "" || !filepath.IsAbs(root) || !safeIdentifier(installationID) || profile.ProviderKind() == "" || !safeVersion(nodeVersion) ||
		!validDigest(releaseDigest) {
		return nil, fmt.Errorf("absolute state directory, fixed profile, version, and signed release are required")
	}
	if err := capabilities.Validate(); err != nil {
		return nil, err
	}
	operations := filepath.Join(root, "operations")
	store := &Store{
		root:            root,
		operations:      operations,
		now:             time.Now,
		journal:         make(map[domain.OperationID]Operation),
		journalFailures: make(chan error, 1),
	}
	identityPath := filepath.Join(root, "identity.json")
	_, err := os.Lstat(identityPath)
	initialize := errors.Is(err, os.ErrNotExist)
	if initialize {
		if err := secureDirectory(root, 0o700); err != nil {
			return nil, err
		}
		if err := secureDirectory(operations, 0o700); err != nil {
			return nil, err
		}
		store.identity = Identity{
			SchemaVersion: schemaVersion, InstallationID: installationID,
			Profile: profile, Version: nodeVersion,
			ReleaseDigest: releaseDigest, BusinessProtocol: nodeproto.ProtocolBusinessV1,
			Capabilities: slices.Clone(capabilities), CreatedAt: time.Now().UTC(),
		}
		if err := store.loadJournal(); err != nil {
			return nil, err
		}
		if err := store.loadReleaseUpdate(); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	} else if err := store.loadReleaseState(profile); err != nil {
		return nil, err
	}
	if store.identity.InstallationID != installationID || store.identity.BusinessProtocol != nodeproto.ProtocolBusinessV1 {
		return nil, fmt.Errorf("Node identity schema or profile is incompatible")
	}
	identity, transition, err := store.configuredRelease(nodeVersion, releaseDigest, capabilities)
	if err != nil {
		return nil, err
	}
	// Durable release and journal validation precedes startup writes. The
	// same loaded facts are then used to activate the configured release.
	if profile == domain.NodeProfileNativeQEMU {
		store.artifacts = filepath.Join(root, "provider-artifacts")
		if err := secureDirectory(store.artifacts, 0o700); err != nil {
			return nil, err
		}
		store.liveMigrationPhases = filepath.Join(root, "live-migration-phases")
		if err := secureDirectory(store.liveMigrationPhases, 0o700); err != nil {
			return nil, err
		}
		keyPath := filepath.Join(root, "provider-artifact.key")
		if _, err := os.Lstat(keyPath); errors.Is(err, os.ErrNotExist) {
			store.artifactKey, err = credential.CreateKeyring(keyPath)
			if err == nil {
				err = os.Chmod(keyPath, 0o600)
			}
			if err != nil {
				return nil, fmt.Errorf("create Node Provider artifact key: %w", err)
			}
		} else if err != nil {
			return nil, err
		} else {
			store.artifactKey, err = credential.LoadKeyring(keyPath)
			if err != nil {
				return nil, fmt.Errorf("load Node Provider artifact key: %w", err)
			}
		}
	}
	if initialize {
		if err := store.writeEnvelope(identityPath, store.identity); err != nil {
			return nil, err
		}
	}
	if err := store.loadHostState(); err != nil {
		return nil, err
	}
	if err := store.loadRemoval(); err != nil {
		return nil, err
	}
	if err := store.loadAppliedHostState(); err != nil {
		return nil, err
	}
	if err := store.commitConfiguredRelease(identity, transition); err != nil {
		return nil, err
	}
	if err := store.loadLease(); err != nil {
		return nil, err
	}
	if err := store.loadSchedules(); err != nil {
		return nil, err
	}
	return store, nil
}

// HostBootID returns the current kernel boot identity captured during Node
// startup. It remains stable for the process lifetime.
func (store *Store) HostBootID() string {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.host.BootID
}

// OnBootPending reports whether this kernel boot still needs its automatic VM
// startup pass. Opening the Store does not acknowledge a successful pass.
func (store *Store) OnBootPending() bool {
	store.mu.Lock()
	defer store.mu.Unlock()
	return !store.host.OnBootCompleted
}

// CompleteOnBoot closes an empty or fully consumed startup queue.
// Individual failures remain in the Host fact and are not automatically retried.
func (store *Store) CompleteOnBoot() error {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.host.OnBootCompleted {
		return nil
	}
	if store.host.OnBootPlanned && !onBootQueueFinished(store.host.OnBootQueue) {
		return ErrConflict
	}
	next := store.host
	next.OnBootCompleted = true
	if err := store.writeEnvelope(filepath.Join(store.root, "host.json"), next); err != nil {
		return fmt.Errorf("persist Host onboot completion: %w", err)
	}
	store.host = next
	return nil
}

func (store *Store) loadHostState() error {
	bootID, err := readHostBootID()
	if err != nil {
		return fmt.Errorf("read Host boot identity: %w", err)
	}
	path := filepath.Join(store.root, "host.json")
	var previous HostState
	err = readEnvelope(path, &previous)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return fmt.Errorf("read Host state: %w", err)
	case previous.SchemaVersion != schemaVersion || !validBootID(previous.BootID) || previous.ObservedAt.IsZero():
		return fmt.Errorf("Host state is invalid")
	}
	store.host = HostState{SchemaVersion: schemaVersion, BootID: bootID, ObservedAt: store.now().UTC()}
	if previous.BootID == bootID {
		if err := validateOnBootQueue(previous); err != nil {
			return err
		}
		store.host = previous
		for i := range store.host.OnBootQueue {
			entry := &store.host.OnBootQueue[i]
			if entry.State == domain.OperationStateRunning {
				entry.State, entry.Error = domain.OperationStateUncertain, "Node restarted during startup; automatic retry is disabled"
				entry.FinishedAt = store.now().UTC()
			}
		}
		if store.host.OnBootPlanned {
			store.host.OnBootCompleted = onBootQueueFinished(store.host.OnBootQueue)
		}
	}
	if err := store.writeEnvelope(path, store.host); err != nil {
		return fmt.Errorf("persist Host state: %w", err)
	}
	return nil
}

func readHostBootID() (string, error) {
	raw, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", err
	}
	value := strings.TrimSpace(string(raw))
	if !validBootID(value) {
		return "", fmt.Errorf("boot ID is invalid")
	}
	return value, nil
}

func validBootID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for index, character := range value {
		if index == 8 || index == 13 || index == 18 || index == 23 {
			if character != '-' {
				return false
			}
			continue
		}
		if character < '0' || character > '9' {
			if character < 'a' || character > 'f' {
				return false
			}
		}
	}
	return true
}

// Identity returns a detached immutable snapshot.
func (store *Store) Identity() Identity {
	store.mu.Lock()
	defer store.mu.Unlock()
	identity := store.identity
	identity.Capabilities = slices.Clone(identity.Capabilities)
	return identity
}

// AcquireLease lets a later process epoch of the same Panel lineage fence its
// predecessor immediately. Another lineage and stale epochs must wait for the
// current lease to expire. The same epoch may rotate its bearer after a lost
// response because no other caller can own the discarded token.
func (store *Store) AcquireLease(panelID string, epoch uint64, ttl time.Duration) (nodeproto.LeaseResponse, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if panelID == "" || epoch == 0 || ttl < 30*time.Second || ttl > 5*time.Minute {
		return nodeproto.LeaseResponse{}, fmt.Errorf("lease identity or TTL is invalid")
	}
	now := store.now().UTC()
	if store.lease != nil && now.Before(store.lease.ExpiresAt) {
		if store.lease.PanelInstanceID != panelID || epoch < store.lease.ControllerEpoch {
			return nodeproto.LeaseResponse{}, ErrLeaseHeld
		}
	}
	leaseID, err := randomID("lease")
	if err != nil {
		return nodeproto.LeaseResponse{}, err
	}
	token, err := randomToken()
	if err != nil {
		return nodeproto.LeaseResponse{}, err
	}
	lease := Lease{
		SchemaVersion: schemaVersion, ID: leaseID, PanelInstanceID: panelID,
		ControllerEpoch: epoch, TokenHash: hashLeaseToken(token), IssuedAt: now,
		ExpiresAt: now.Add(ttl),
	}
	if err := store.writeEnvelope(filepath.Join(store.root, "lease.json"), lease); err != nil {
		return nodeproto.LeaseResponse{}, err
	}
	store.lease = &lease
	return nodeproto.LeaseResponse{LeaseID: lease.ID, Token: token, ExpiresAt: lease.ExpiresAt}, nil
}

// RenewLease extends only the exact current lease; it never steals control.
func (store *Store) RenewLease(request nodeproto.LeaseRenewRequest) (nodeproto.LeaseResponse, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	now := store.now().UTC()
	if request.RequestedTTL < 30*time.Second || request.RequestedTTL > 5*time.Minute ||
		store.lease == nil || !now.Before(store.lease.ExpiresAt) ||
		request.LeaseID != store.lease.ID || request.PanelInstanceID != store.lease.PanelInstanceID ||
		request.ControllerEpoch != store.lease.ControllerEpoch || !sameSecretHash(hashLeaseToken(request.LeaseToken), store.lease.TokenHash) {
		return nodeproto.LeaseResponse{}, ErrLeaseInvalid
	}
	updated := *store.lease
	updated.IssuedAt = now
	updated.ExpiresAt = now.Add(request.RequestedTTL)
	if err := store.writeEnvelope(filepath.Join(store.root, "lease.json"), updated); err != nil {
		return nodeproto.LeaseResponse{}, err
	}
	store.lease = &updated
	return nodeproto.LeaseResponse{LeaseID: updated.ID, Token: request.LeaseToken, ExpiresAt: updated.ExpiresAt}, nil
}

// VerifyLease gates every privileged business request.
func (store *Store) VerifyLease(id, token string) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.lease == nil || !store.now().UTC().Before(store.lease.ExpiresAt) ||
		id != store.lease.ID || !sameSecretHash(hashLeaseToken(token), store.lease.TokenHash) {
		return ErrLeaseInvalid
	}
	return nil
}

// BeginOperation durably records intent before a Provider call and derives local locks.
func (store *Store) BeginOperation(operation Operation) (Operation, bool, error) {
	return store.BeginOperationWithInput(operation, nil)
}

// OperationActive reports execution ownership without copying the intent.
// An uncertain result stays active until a terminal fact exists.
func (store *Store) OperationActive(id domain.OperationID) bool {
	store.mu.Lock()
	defer store.mu.Unlock()
	operation, exists := store.journal[id]
	return exists && !operation.State.Terminal()
}

// BeginOperationWithInput atomically checks admission and seals recovery input
// before publishing the redacted intent. Replays cannot replace accepted input.
func (store *Store) BeginOperationWithInput(operation Operation, payload []byte) (Operation, bool, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if operation.ID == "" || operation.InputDigest == "" || operation.Method == "" ||
		operation.BindingGeneration == 0 || len(operation.Resources) == 0 || len(operation.Resources) > 16 {
		return Operation{}, false, fmt.Errorf("Node Operation intent is invalid")
	}
	if !safeIdentifier(string(operation.ID)) || !validDigest(operation.InputDigest) || !journalMethod(operation.Method) {
		return Operation{}, false, fmt.Errorf("Node Operation method is not registered")
	}
	resources, err := canonicalResources(operation.Resources)
	if err != nil {
		return Operation{}, false, err
	}
	intent, err := canonicalIntent(operation.Method, operation.Intent)
	if err != nil {
		return Operation{}, false, err
	}
	if existing, exists := store.journal[operation.ID]; exists {
		if existing.InputDigest != operation.InputDigest || existing.Method != operation.Method ||
			existing.BindingGeneration != operation.BindingGeneration ||
			!bytes.Equal(existing.Intent, intent) || !slices.Equal(existing.Resources, resources) {
			return Operation{}, false, ErrConflict
		}
		if !existing.State.Terminal() {
			if err := store.saveExecutionInput(existing, payload); err != nil {
				return Operation{}, false, err
			}
		}
		return cloneOperation(existing), true, nil
	}
	if store.removal != nil {
		return Operation{}, false, ErrConflict
	}
	if slices.Contains(resources, HostTopologyResource()) {
		busy, err := store.migrationTopologyBusy()
		if err != nil {
			return Operation{}, false, err
		}
		if busy {
			return Operation{}, false, ErrConflict
		}
	}
	if err := store.checkMigrationStart(operation); err != nil {
		return Operation{}, false, err
	}
	for _, existing := range store.journal {
		if existing.State.Terminal() {
			continue
		}
		if released, err := store.migrationSourceLockReleased(existing, operation); err != nil {
			return Operation{}, false, err
		} else if released {
			continue
		}
		for _, left := range resources {
			for _, right := range existing.Resources {
				if left == right {
					return Operation{}, false, ErrConflict
				}
			}
		}
	}
	if err := store.supersedeOnBoot(resources); err != nil {
		return Operation{}, false, err
	}
	now := store.now().UTC()
	operation.SchemaVersion = schemaVersion
	operation.Intent = intent
	operation.Resources = resources
	operation.State = domain.OperationStateQueued
	operation.Phase = "intent_durable"
	operation.ProviderTaskRef = ""
	operation.ErrorCode = ""
	operation.Result = nil
	operation.CreatedAt = now
	operation.UpdatedAt = now
	if err := store.saveExecutionInput(operation, payload); err != nil {
		return Operation{}, false, err
	}
	if err := store.writeEnvelope(store.operationPath(operation.ID), operation); err != nil {
		return Operation{}, false, err
	}
	store.journal[operation.ID] = operation
	return cloneOperation(operation), false, nil
}

// RecordProviderAcceptance persists a Provider task identity before acknowledging dispatch.
func (store *Store) RecordProviderAcceptance(id domain.OperationID, providerTaskRef string) (Operation, error) {
	return store.RecordProviderAcceptanceAt(id, providerTaskRef, "provider_accepted")
}

// BeginProviderDispatch persists the at-most-once boundary before the first
// Provider write. A queued intent may be resumed up to this boundary; once the
// boundary is durable, only Provider read-back or explicit resolution may
// advance it.
func (store *Store) BeginProviderDispatch(id domain.OperationID, expectedPhase, phase, errorCode string) (Operation, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	operation, exists := store.journal[id]
	if !exists {
		return Operation{}, os.ErrNotExist
	}
	if err := store.checkMigrationStart(operation); err != nil {
		return Operation{}, err
	}
	if source, found, err := migrationSource(operation); err != nil {
		return Operation{}, err
	} else if found && store.sourceRolledBack(source) {
		return Operation{}, ErrConflict
	}
	if operation.State != domain.OperationStateQueued || operation.ProviderTaskRef != "" ||
		operation.Phase != expectedPhase || !safePhase(expectedPhase) || !safePhase(phase) ||
		!safePhase(errorCode) {
		return Operation{}, ErrConflict
	}
	operation.State = domain.OperationStateUncertain
	operation.Phase = phase
	operation.ErrorCode = errorCode
	operation.UpdatedAt = store.now().UTC()
	if err := store.writeEnvelope(store.operationPath(id), operation); err != nil {
		return Operation{}, err
	}
	store.journal[id] = operation
	return cloneOperation(operation), nil
}

// BeginMigrationCleanup consumes an initial dispatch or a newer explicit
// cleanup confirmation without changing operation identity or resource locks.
func (store *Store) BeginMigrationCleanup(id domain.OperationID, method nodeproto.Method,
	originalDigest string, retryToken uint32, phase, errorCode string) (Operation, bool, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	operation, exists := store.journal[id]
	if !exists {
		return Operation{}, false, os.ErrNotExist
	}
	if (method != nodeproto.MethodNativeMigrationCleanup && method != nodeproto.MethodCrossMigrationCleanup &&
		method != nodeproto.MethodLiveMigrationEndpointCleanup) || operation.Method != method || operation.InputDigest != originalDigest ||
		!safePhase(phase) || !safePhase(errorCode) {
		return Operation{}, false, ErrConflict
	}
	initial := operation.State == domain.OperationStateQueued && operation.Phase == "intent_durable"
	if !initial && (retryToken == 0 || retryToken <= operation.LastRetryToken ||
		operation.State != domain.OperationStateUncertain ||
		(operation.Phase != errorCode && operation.Phase != "provider_acceptance_unknown")) {
		return cloneOperation(operation), false, nil
	}
	operation.State = domain.OperationStateUncertain
	operation.Phase = phase
	operation.ErrorCode = errorCode
	operation.Result = nil
	operation.LastRetryToken = retryToken
	operation.UpdatedAt = store.now().UTC()
	if err := store.writeEnvelope(store.operationPath(id), operation); err != nil {
		return Operation{}, false, err
	}
	store.journal[id] = operation
	return cloneOperation(operation), true, nil
}

// RecordProviderAcceptanceAfterDispatch closes the first Provider dispatch
// boundary. It never accepts a second task identity for the same attempt.
func (store *Store) RecordProviderAcceptanceAfterDispatch(id domain.OperationID, expectedPhase, providerTaskRef, phase string) (Operation, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	operation, exists := store.journal[id]
	if !exists {
		return Operation{}, os.ErrNotExist
	}
	if operation.State != domain.OperationStateUncertain || operation.ProviderTaskRef != "" ||
		operation.Phase != expectedPhase || providerTaskRef == "" || len(providerTaskRef) > 512 ||
		strings.ContainsAny(providerTaskRef, "\x00\r\n") || !safePhase(expectedPhase) || !safePhase(phase) {
		return Operation{}, ErrConflict
	}
	operation.State = domain.OperationStateRunning
	operation.Phase = phase
	operation.ProviderTaskRef = providerTaskRef
	operation.ErrorCode = ""
	operation.UpdatedAt = store.now().UTC()
	if err := store.writeEnvelope(store.operationPath(id), operation); err != nil {
		return Operation{}, err
	}
	store.journal[id] = operation
	return cloneOperation(operation), nil
}

// RecordProviderAcceptanceAt persists the first Provider task together with a
// typed multi-step phase. The phase is journal state, not Provider text.
func (store *Store) RecordProviderAcceptanceAt(id domain.OperationID, providerTaskRef, phase string) (Operation, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	operation, exists := store.journal[id]
	if !exists {
		return Operation{}, os.ErrNotExist
	}
	if operation.State != domain.OperationStateQueued || providerTaskRef == "" || len(providerTaskRef) > 512 ||
		strings.ContainsAny(providerTaskRef, "\x00\r\n") || !safePhase(phase) {
		return Operation{}, ErrConflict
	}
	operation.State = domain.OperationStateRunning
	operation.Phase = phase
	operation.ProviderTaskRef = providerTaskRef
	operation.UpdatedAt = store.now().UTC()
	if err := store.writeEnvelope(store.operationPath(id), operation); err != nil {
		return Operation{}, err
	}
	store.journal[id] = operation
	return cloneOperation(operation), nil
}

// BeginProviderTaskDispatch persists the at-most-once boundary before a
// multi-step Operation invokes its next Provider write. The Operation remains
// locked and uncertain until an accepted task reference is durably recorded.
func (store *Store) BeginProviderTaskDispatch(id domain.OperationID, previous, expectedPhase, phase, errorCode string) (Operation, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	operation, exists := store.journal[id]
	if !exists {
		return Operation{}, os.ErrNotExist
	}
	if (operation.State != domain.OperationStateRunning && operation.State != domain.OperationStateUncertain) ||
		operation.ProviderTaskRef != previous ||
		operation.Phase != expectedPhase || previous == "" || !safePhase(expectedPhase) ||
		!safePhase(phase) || !safePhase(errorCode) {
		return Operation{}, ErrConflict
	}
	operation.State = domain.OperationStateUncertain
	operation.Phase = phase
	operation.ErrorCode = errorCode
	operation.UpdatedAt = store.now().UTC()
	if err := store.writeEnvelope(store.operationPath(id), operation); err != nil {
		return Operation{}, err
	}
	store.journal[id] = operation
	return cloneOperation(operation), nil
}

// RecordProviderTaskAcceptance closes a persisted multi-step dispatch boundary.
// Matching the previous task and uncertain phase prevents concurrent
// reconcilers from recording different Provider work for the same Operation.
func (store *Store) RecordProviderTaskAcceptance(id domain.OperationID, previous, expectedPhase, next, phase string) (Operation, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	operation, exists := store.journal[id]
	if !exists {
		return Operation{}, os.ErrNotExist
	}
	if operation.State != domain.OperationStateUncertain || operation.ProviderTaskRef != previous ||
		operation.Phase != expectedPhase || previous == "" || next == "" || len(next) > 512 ||
		strings.ContainsAny(next, "\x00\r\n") || !safePhase(expectedPhase) || !safePhase(phase) {
		return Operation{}, ErrConflict
	}
	operation.State = domain.OperationStateRunning
	operation.ProviderTaskRef = next
	operation.Phase = phase
	operation.ErrorCode = ""
	operation.UpdatedAt = store.now().UTC()
	if err := store.writeEnvelope(store.operationPath(id), operation); err != nil {
		return Operation{}, err
	}
	store.journal[id] = operation
	return cloneOperation(operation), nil
}

// RequestOperationCancel durably records cancellation before the Provider
// abort endpoint is called. Repeated identical requests return the current
// fact without issuing a second abort implicitly. The caller identifies queued
// methods whose first write is protected by BeginProviderDispatch; cancellation
// of those intents competes with dispatch under the same journal lock.
func (store *Store) RequestOperationCancel(id domain.OperationID, inputDigest, providerTaskRef string,
	replayable func(nodeproto.Method) bool) (Operation, bool, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	operation, exists := store.journal[id]
	if !exists {
		return Operation{}, false, os.ErrNotExist
	}
	if operation.InputDigest != inputDigest || operation.ProviderTaskRef != providerTaskRef {
		return Operation{}, false, ErrConflict
	}
	if operation.State.Terminal() || operation.State == domain.OperationStateCancelRequested {
		return cloneOperation(operation), false, nil
	}
	if operation.State == domain.OperationStateQueued && operation.Phase == "intent_durable" &&
		providerTaskRef == "" && replayable != nil && replayable(operation.Method) {
		operation.State, operation.Phase = domain.OperationStateCancelled, "cancelled_before_dispatch"
		operation.UpdatedAt = store.now().UTC()
		if err := store.writeEnvelope(store.operationPath(id), operation); err != nil {
			return Operation{}, false, err
		}
		store.journal[id] = operation
		return cloneOperation(operation), false, nil
	}
	if operation.State != domain.OperationStateRunning || providerTaskRef == "" {
		return Operation{}, false, ErrConflict
	}
	operation.State = domain.OperationStateCancelRequested
	operation.Phase = "cancel_requested"
	operation.UpdatedAt = store.now().UTC()
	if err := store.writeEnvelope(store.operationPath(id), operation); err != nil {
		return Operation{}, false, err
	}
	store.journal[id] = operation
	return cloneOperation(operation), true, nil
}

// RecordCancellationAccepted distinguishes a Provider-confirmed abort request
// from a transport-uncertain attempt so task reconciliation can report an
// actual cancellation instead of guessing from a failed task.
func (store *Store) RecordCancellationAccepted(id domain.OperationID) (Operation, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	operation, exists := store.journal[id]
	if !exists {
		return Operation{}, os.ErrNotExist
	}
	if operation.State != domain.OperationStateCancelRequested {
		return Operation{}, ErrConflict
	}
	if operation.Phase == "provider_cancel_accepted" {
		return cloneOperation(operation), nil
	}
	if operation.Phase != "cancel_requested" {
		return Operation{}, ErrConflict
	}
	operation.Phase = "provider_cancel_accepted"
	operation.UpdatedAt = store.now().UTC()
	if err := store.writeEnvelope(store.operationPath(id), operation); err != nil {
		return Operation{}, err
	}
	store.journal[id] = operation
	return cloneOperation(operation), nil
}

// FinishOperation records terminal or uncertain truth; terminal facts never reopen.
func (store *Store) FinishOperation(id domain.OperationID, state domain.OperationState, phase, errorCode string) (Operation, error) {
	return store.finishOperation(id, state, phase, errorCode, nil)
}

// FinishOperationWithResult atomically persists a bounded typed Provider
// result with terminal success so reconnect never has to reconstruct it.
func (store *Store) FinishOperationWithResult(id domain.OperationID, state domain.OperationState, phase, errorCode string, result json.RawMessage) (Operation, error) {
	return store.finishOperation(id, state, phase, errorCode, result)
}

// FinishProviderTask commits a completed task against its current cancellation
// evidence. A poll snapshot cannot overwrite a later accepted cancellation.
func (store *Store) FinishProviderTask(id domain.OperationID, taskRef string, succeeded bool) (Operation, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	operation, exists := store.journal[id]
	if !exists {
		return Operation{}, os.ErrNotExist
	}
	if taskRef == "" || operation.ProviderTaskRef != taskRef {
		return Operation{}, ErrConflict
	}
	state, phase, code := domain.OperationStateSucceeded, "provider_succeeded", ""
	if !succeeded {
		if operation.State == domain.OperationStateCancelRequested && operation.Phase == "provider_cancel_accepted" {
			state, phase = domain.OperationStateCancelled, "provider_cancelled"
		} else {
			state, phase, code = domain.OperationStateFailed, "provider_failed", "provider_task_failed"
		}
	}
	return store.finishOperationLocked(operation, state, phase, code, nil)
}

func (store *Store) finishOperation(id domain.OperationID, state domain.OperationState, phase, errorCode string, result json.RawMessage) (Operation, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	operation, exists := store.journal[id]
	if !exists {
		return Operation{}, os.ErrNotExist
	}
	return store.finishOperationLocked(operation, state, phase, errorCode, result)
}

func (store *Store) finishOperationLocked(operation Operation, state domain.OperationState, phase, errorCode string, result json.RawMessage) (Operation, error) {
	if operation.State.Terminal() ||
		state != domain.OperationStateSucceeded && state != domain.OperationStateFailed &&
			state != domain.OperationStateCancelled && state != domain.OperationStateUncertain ||
		(state == domain.OperationStateFailed || state == domain.OperationStateUncertain) && errorCode == "" {
		return Operation{}, ErrConflict
	}
	if !safePhase(phase) || errorCode != "" && !safePhase(errorCode) {
		return Operation{}, fmt.Errorf("Node Operation phase or error code is invalid")
	}
	canonicalResult, err := canonicalOperationResult(result)
	if err != nil || state != domain.OperationStateSucceeded && len(canonicalResult) != 0 {
		return Operation{}, fmt.Errorf("Node Operation result is invalid")
	}
	if operation.Method == nodeproto.MethodServerProvision && state == domain.OperationStateSucceeded {
		if !validProvisionResult(canonicalResult) {
			return Operation{}, fmt.Errorf("Node provision result is invalid")
		}
	}
	if operation.Method == nodeproto.MethodServerConfigure && state == domain.OperationStateSucceeded {
		if !validConfigurationResult(canonicalResult) {
			return Operation{}, fmt.Errorf("Node configuration result is invalid")
		}
	}
	if operation.Method == nodeproto.MethodServerImport && state == domain.OperationStateSucceeded {
		if !validImportResult(canonicalResult) {
			return Operation{}, fmt.Errorf("Node import result is invalid")
		}
	}
	if operation.Method == nodeproto.MethodServerRebind && state == domain.OperationStateSucceeded {
		if !validRebindResult(canonicalResult) {
			return Operation{}, fmt.Errorf("Node rebind result is invalid")
		}
	}
	if operation.Method == nodeproto.MethodServerReinstall && state == domain.OperationStateSucceeded {
		if !validReinstallResult(canonicalResult) {
			return Operation{}, fmt.Errorf("Node reinstall result is invalid")
		}
	}
	if operation.Method == nodeproto.MethodBackupCreate && state == domain.OperationStateSucceeded {
		if !validBackupCreateResult(canonicalResult) {
			return Operation{}, fmt.Errorf("Node Backup result is invalid")
		}
	}
	if operation.Method == nodeproto.MethodBackupVerify && state == domain.OperationStateSucceeded {
		if !validBackupVerifyResult(canonicalResult) {
			return Operation{}, fmt.Errorf("Node Backup verify result is invalid")
		}
	}
	if operation.Method == nodeproto.MethodBackupDelete && state == domain.OperationStateSucceeded {
		if !validBackupDeleteResult(canonicalResult) {
			return Operation{}, fmt.Errorf("Node Backup delete result is invalid")
		}
	}
	if operation.Method == nodeproto.MethodBackupRestore && state == domain.OperationStateSucceeded {
		if !validBackupRestoreResult(canonicalResult) {
			return Operation{}, fmt.Errorf("Node Backup restore result is invalid")
		}
	}
	operation.State = state
	operation.Phase = phase
	operation.ErrorCode = errorCode
	operation.Result = canonicalResult
	operation.UpdatedAt = store.now().UTC()
	if err := store.writeEnvelope(store.operationPath(operation.ID), operation); err != nil {
		return Operation{}, err
	}
	store.journal[operation.ID] = operation
	return cloneOperation(operation), nil
}

// Operation returns one detached journal fact for reconnect reconciliation.
func (store *Store) Operation(id domain.OperationID) (Operation, bool) {
	store.mu.Lock()
	defer store.mu.Unlock()
	operation, exists := store.journal[id]
	return cloneOperation(operation), exists
}

// ActiveOperations returns queued, running, and uncertain journal facts for
// startup reconciliation. Uncertain records intentionally keep their locks.
func (store *Store) ActiveOperations() []Operation {
	store.mu.Lock()
	defer store.mu.Unlock()
	var operations []Operation
	for _, operation := range store.journal {
		if operation.State.Terminal() {
			continue
		}
		operations = append(operations, cloneOperation(operation))
	}
	slices.SortFunc(operations, func(left, right Operation) int {
		return strings.Compare(string(left.ID), string(right.ID))
	})
	return operations
}

// TerminalOperations returns completed journal owners of one method for cleanup.
func (store *Store) TerminalOperations(method nodeproto.Method) []Operation {
	store.mu.Lock()
	defer store.mu.Unlock()
	var operations []Operation
	for _, operation := range store.journal {
		if operation.Method == method && operation.State.Terminal() {
			operations = append(operations, cloneOperation(operation))
		}
	}
	return operations
}

func cloneOperation(operation Operation) Operation {
	if operation.RetainedVolume != nil {
		review := *operation.RetainedVolume
		review.Object.BackingChain = slices.Clone(review.Object.BackingChain)
		review.Object.Bitmaps = slices.Clone(review.Object.Bitmaps)
		operation.RetainedVolume = &review
	}
	if operation.Deletion != nil {
		review := *operation.Deletion
		review.Observation.Tasks = slices.Clone(review.Observation.Tasks)
		review.Observation.RemainingVolumes = slices.Clone(review.Observation.RemainingVolumes)
		operation.Deletion = &review
	}
	operation.Resources = slices.Clone(operation.Resources)
	operation.Intent = slices.Clone(operation.Intent)
	operation.Result = slices.Clone(operation.Result)
	return operation
}

// RecoverInterruptedIntents preserves queued work whose caller persists a
// dispatch boundary before Provider writes. Other interrupted intents may
// already have crossed that boundary and require observation before replay.
func (store *Store) RecoverInterruptedIntents(replayable func(nodeproto.Method) bool) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	for id, operation := range store.journal {
		if operation.State != domain.OperationStateQueued {
			continue
		}
		if replayable != nil && replayable(operation.Method) {
			continue
		}
		var input executionInput
		if err := readEnvelope(store.executionInputPath(id), &input); err == nil {
			if input.Method != operation.Method || input.Digest != operation.InputDigest {
				return fmt.Errorf("execution input differs from accepted intent")
			}
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		operation.State = domain.OperationStateUncertain
		operation.Phase = "dispatch_interrupted"
		operation.ErrorCode = "provider_acceptance_unknown"
		operation.UpdatedAt = store.now().UTC()
		if err := store.writeEnvelope(store.operationPath(id), operation); err != nil {
			return fmt.Errorf("recover interrupted Node Operation %q: %w", id, err)
		}
		store.journal[id] = operation
	}
	return nil
}

func (store *Store) loadLease() error {
	path := filepath.Join(store.root, "lease.json")
	var lease Lease
	if err := readEnvelope(path, &lease); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("read controller lease: %w", err)
	}
	if lease.SchemaVersion != schemaVersion || !safeIdentifier(lease.ID) || !safeIdentifier(lease.PanelInstanceID) ||
		lease.ControllerEpoch == 0 || !validDigest(lease.TokenHash) || !lease.ExpiresAt.After(lease.IssuedAt) ||
		lease.ExpiresAt.Sub(lease.IssuedAt) > 5*time.Minute {
		return fmt.Errorf("stored controller lease is invalid")
	}
	store.lease = &lease
	return nil
}

func (store *Store) loadJournal() error {
	entries, err := os.ReadDir(store.operations)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		// A temporary envelope has not crossed the rename commit boundary.
		if !entry.IsDir() && strings.HasPrefix(entry.Name(), ".state-") {
			continue
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			return fmt.Errorf("unexpected Node journal entry %q", entry.Name())
		}
		var operation Operation
		if err := readEnvelope(filepath.Join(store.operations, entry.Name()), &operation); err != nil {
			return fmt.Errorf("read Node journal %q: %w", entry.Name(), err)
		}
		resources, resourceErr := canonicalResources(operation.Resources)
		if operation.SchemaVersion != schemaVersion || !safeIdentifier(string(operation.ID)) ||
			entry.Name() != string(operation.ID)+".json" || !validDigest(operation.InputDigest) ||
			!journalMethod(operation.Method) || operation.BindingGeneration == 0 || resourceErr != nil ||
			!slices.Equal(resources, operation.Resources) || !validStoredOperation(operation) {
			return fmt.Errorf("Node journal entry %q is invalid", entry.Name())
		}
		if _, duplicate := store.journal[operation.ID]; duplicate {
			return fmt.Errorf("duplicate Node Operation %q", operation.ID)
		}
		store.journal[operation.ID] = operation
	}
	return nil
}

func (store *Store) operationPath(id domain.OperationID) string {
	return filepath.Join(store.operations, string(id)+".json")
}

// JournalFailures reports the first durable mutation failure. The Daemon owns
// recovery by exiting and reopening the journal from disk.
func (store *Store) JournalFailures() <-chan error { return store.journalFailures }

func (store *Store) reportJournalFailure(path string, err error) {
	if err == nil {
		return
	}
	select {
	case store.journalFailures <- fmt.Errorf("persist %s: %w", filepath.Base(path), err):
	default:
	}
}

func (store *Store) writeEnvelope(path string, value any) error {
	err := writeEnvelope(path, value)
	store.reportJournalFailure(path, err)
	return err
}

func canonicalResources(resources []Resource) ([]Resource, error) {
	if len(resources) == 0 || len(resources) > 16 {
		return nil, fmt.Errorf("Node Operation resources are empty or exceed the limit")
	}
	canonical := slices.Clone(resources)
	slices.SortFunc(canonical, func(left, right Resource) int {
		if left.Kind != right.Kind {
			return strings.Compare(string(left.Kind), string(right.Kind))
		}
		if left.ID != right.ID {
			return strings.Compare(left.ID, right.ID)
		}
		return cmp.Compare(left.Generation, right.Generation)
	})
	for index, resource := range canonical {
		if !resource.Kind.Valid() || !safeIdentifier(resource.ID) || index > 0 && resource == canonical[index-1] {
			return nil, fmt.Errorf("Node Operation resource is invalid or duplicated")
		}
	}
	return canonical, nil
}

func secureDirectory(path string, mode os.FileMode) error {
	if err := os.MkdirAll(path, mode); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || !ok || stat.Uid != 0 {
		return fmt.Errorf("Node state path %q is not a real directory", path)
	}
	if err := os.Chmod(path, mode); err != nil {
		return err
	}
	return nil
}

type envelope struct {
	Payload  json.RawMessage `json:"payload"`
	Checksum string          `json:"checksum"`
}

func writeEnvelope(path string, value any) error {
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(payload)
	raw, err := json.Marshal(envelope{Payload: payload, Checksum: "sha256:" + hex.EncodeToString(digest[:])})
	if err != nil {
		return err
	}
	directory := filepath.Dir(path)
	temporary, err := os.CreateTemp(directory, ".state-*")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	committed := false
	defer func() {
		_ = temporary.Close()
		if !committed {
			_ = os.Remove(temporaryPath)
		}
	}()
	if err := temporary.Chmod(0o600); err != nil {
		return err
	}
	if _, err := temporary.Write(raw); err != nil {
		return err
	}
	if err := temporary.Sync(); err != nil {
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		return err
	}
	dir, err := os.Open(directory)
	if err != nil {
		return err
	}
	if err := dir.Sync(); err != nil {
		_ = dir.Close()
		return err
	}
	if err := dir.Close(); err != nil {
		return err
	}
	committed = true
	return nil
}

func readEnvelope(path string, output any) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0o077 != 0 ||
		!ok || stat.Uid != 0 {
		return fmt.Errorf("state file %q has unsafe type or permissions", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var stored envelope
	if err := json.Unmarshal(raw, &stored); err != nil {
		return err
	}
	digest := sha256.Sum256(stored.Payload)
	if stored.Checksum != "sha256:"+hex.EncodeToString(digest[:]) {
		return fmt.Errorf("state checksum does not match")
	}
	decoder := json.NewDecoder(bytes.NewReader(stored.Payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(output); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return fmt.Errorf("state payload contains trailing data")
	}
	return nil
}

func randomID(prefix string) (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return prefix + "_" + hex.EncodeToString(raw[:]), nil
}

func randomToken() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func hashLeaseToken(token string) string {
	digest := sha256.Sum256(append([]byte("virtoka-node:controller-lease:v1\x00"), token...))
	return "sha256:" + hex.EncodeToString(digest[:])
}

var identifierPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,160}$`)

func safeIdentifier(value string) bool {
	return identifierPattern.MatchString(value)
}

func validDigest(value string) bool {
	if !strings.HasPrefix(value, "sha256:") || len(value) != 71 {
		return false
	}
	_, err := hex.DecodeString(strings.TrimPrefix(value, "sha256:"))
	return err == nil
}

func sameSecretHash(left, right string) bool {
	return len(left) == len(right) && subtle.ConstantTimeCompare([]byte(left), []byte(right)) == 1
}

func journalMethod(method nodeproto.Method) bool {
	switch method {
	case nodeproto.MethodPVEGuestUnlock, nodeproto.MethodServerProvision, nodeproto.MethodServerImport, nodeproto.MethodServerStart, nodeproto.MethodServerShutdown,
		nodeproto.MethodServerPowerOff, nodeproto.MethodServerReboot,
		nodeproto.MethodServerConfigure, nodeproto.MethodServerNormalize, nodeproto.MethodServerReinstall,
		nodeproto.MethodServerRescue, nodeproto.MethodServerDestroy, nodeproto.MethodServerMigrate,
		nodeproto.MethodServerRebind, nodeproto.MethodServerPasswordReset,
		nodeproto.MethodServerVolumeGrow, nodeproto.MethodServerVolumeChange,
		nodeproto.MethodServerNICChange, nodeproto.MethodServerMediaMount, nodeproto.MethodServerMediaEject,
		nodeproto.MethodBackupCreate, nodeproto.MethodBackupVerify, nodeproto.MethodBackupDelete, nodeproto.MethodBackupRestore, nodeproto.MethodImageImport,
		nodeproto.MethodImageDelete, nodeproto.MethodHostNetworkApply, nodeproto.MethodNICPolicyApply,
		nodeproto.MethodNativeMigrationSourcePrepare, nodeproto.MethodNativeMigrationDestinationPrepare,
		nodeproto.MethodNativeMigrationDestinationActivate, nodeproto.MethodNativeMigrationCleanup,
		nodeproto.MethodCrossMigrationSourcePrepare, nodeproto.MethodCrossMigrationDestinationPrepare,
		nodeproto.MethodCrossMigrationDestinationActivate, nodeproto.MethodCrossMigrationCleanup,
		nodeproto.MethodLiveMigrationEndpointRecover, nodeproto.MethodLiveMigrationEndpointCleanup:
		return true
	default:
		return false
	}
}

func validStoredOperation(operation Operation) bool {
	if operation.CreatedAt.IsZero() || operation.UpdatedAt.Before(operation.CreatedAt) ||
		!safePhase(operation.Phase) || operation.ErrorCode != "" && !safePhase(operation.ErrorCode) ||
		len(operation.ProviderTaskRef) > 512 || strings.ContainsAny(operation.ProviderTaskRef, "\x00\r\n") {
		return false
	}
	if _, err := canonicalIntent(operation.Method, operation.Intent); err != nil {
		return false
	}
	result, err := canonicalOperationResult(operation.Result)
	if err != nil || !bytes.Equal(result, operation.Result) ||
		operation.State != domain.OperationStateSucceeded && len(result) != 0 {
		return false
	}
	if operation.Method == nodeproto.MethodServerProvision && operation.State == domain.OperationStateSucceeded {
		if !validProvisionResult(result) {
			return false
		}
	}
	if operation.Method == nodeproto.MethodServerConfigure && operation.State == domain.OperationStateSucceeded {
		if !validConfigurationResult(result) {
			return false
		}
	}
	if operation.Method == nodeproto.MethodServerNormalize && operation.State == domain.OperationStateSucceeded {
		if !validNormalizationResult(result) {
			return false
		}
	}
	if operation.Method == nodeproto.MethodServerImport && operation.State == domain.OperationStateSucceeded {
		if !validImportResult(result) {
			return false
		}
	}
	if operation.Method == nodeproto.MethodServerRebind && operation.State == domain.OperationStateSucceeded {
		if !validRebindResult(result) {
			return false
		}
	}
	if operation.Method == nodeproto.MethodServerReinstall && operation.State == domain.OperationStateSucceeded {
		if !validReinstallResult(result) {
			return false
		}
	}
	if operation.Method == nodeproto.MethodBackupCreate && operation.State == domain.OperationStateSucceeded {
		if !validBackupCreateResult(result) {
			return false
		}
	}
	if operation.Method == nodeproto.MethodBackupVerify && operation.State == domain.OperationStateSucceeded {
		if !validBackupVerifyResult(result) {
			return false
		}
	}
	if operation.Method == nodeproto.MethodBackupDelete && operation.State == domain.OperationStateSucceeded {
		if !validBackupDeleteResult(result) {
			return false
		}
	}
	if operation.Method == nodeproto.MethodBackupRestore && operation.State == domain.OperationStateSucceeded {
		if !validBackupRestoreResult(result) {
			return false
		}
	}
	if operation.Method == nodeproto.MethodHostNetworkApply && operation.State == domain.OperationStateSucceeded {
		if !validHostNetworkResult(result) {
			return false
		}
	}
	switch operation.State {
	case domain.OperationStateQueued:
		return operation.ProviderTaskRef == "" && operation.ErrorCode == ""
	case domain.OperationStateRunning:
		return operation.ProviderTaskRef != "" && operation.ErrorCode == ""
	case domain.OperationStateCancelRequested:
		return operation.ProviderTaskRef != ""
	case domain.OperationStateSucceeded, domain.OperationStateCancelled:
		return operation.ErrorCode == ""
	case domain.OperationStateFailed, domain.OperationStateUncertain:
		return operation.ErrorCode != ""
	default:
		return false
	}
}

func validProvisionResult(raw json.RawMessage) bool {
	pve, pveErr := nodeproto.DecodePayload[nodeproto.PVEProvisionResult](raw, 64<<10)
	if pveErr == nil && pve.Validate() == nil {
		return true
	}
	native, nativeErr := nodeproto.DecodePayload[nodeproto.NativeProvisionResult](raw, 64<<10)
	return nativeErr == nil && native.Validate() == nil
}

func validImportResult(raw json.RawMessage) bool {
	pve, pveErr := nodeproto.DecodePayload[nodeproto.PVEImportResult](raw, 1<<20)
	if pveErr == nil && pve.Validate() == nil {
		return true
	}
	native, nativeErr := nodeproto.DecodePayload[nodeproto.NativeImportResult](raw, 1<<20)
	return nativeErr == nil && native.Validate() == nil
}

func validRebindResult(raw json.RawMessage) bool {
	result, err := nodeproto.DecodePayload[nodeproto.PVERebindResult](raw, 1<<20)
	return err == nil && result.Inspection.Validate() == nil
}

func validReinstallResult(raw json.RawMessage) bool {
	result, err := nodeproto.DecodePayload[nodeproto.ServerReinstallResult](raw, 64<<10)
	return err == nil && result.Validate() == nil
}

func validConfigurationResult(raw json.RawMessage) bool {
	pve, pveErr := nodeproto.DecodePayload[nodeproto.PVEConfigureResult](raw, 64<<10)
	if pveErr == nil && pve.Validate() == nil {
		return true
	}
	native, nativeErr := nodeproto.DecodePayload[nodeproto.NativeConfigureResult](raw, 64<<10)
	return nativeErr == nil && native.Validate() == nil
}

func validNormalizationResult(raw json.RawMessage) bool {
	result, err := nodeproto.DecodePayload[nodeproto.NativeNormalizationResult](raw, 64<<10)
	return err == nil && result.Validate() == nil
}

func validBackupCreateResult(raw json.RawMessage) bool {
	result, err := nodeproto.DecodePayload[nodeproto.BackupCreateResult](raw, 64<<10)
	return err == nil && result.Validate() == nil
}

func validBackupVerifyResult(raw json.RawMessage) bool {
	result, err := nodeproto.DecodePayload[nodeproto.BackupVerifyResult](raw, 64<<10)
	return err == nil && result.Validate() == nil
}

func validBackupDeleteResult(raw json.RawMessage) bool {
	result, err := nodeproto.DecodePayload[nodeproto.BackupDeleteResult](raw, 64<<10)
	return err == nil && result.Validate() == nil
}

func validBackupRestoreResult(raw json.RawMessage) bool {
	result, err := nodeproto.DecodePayload[nodeproto.BackupRestoreResult](raw, 64<<10)
	return err == nil && result.Validate() == nil
}

func validHostNetworkResult(raw json.RawMessage) bool {
	result, err := nodeproto.DecodePayload[nodeproto.HostNetworkApplyResult](raw, 1<<20)
	return err == nil && result.Validate() == nil
}

func canonicalIntent(method nodeproto.Method, raw json.RawMessage) (json.RawMessage, error) {
	spec, ok := nodeproto.LookupMethod(nodeproto.ProtocolBusinessV1, method)
	if !ok || len(raw) == 0 || len(raw) > int(spec.MaximumPayload) {
		return nil, fmt.Errorf("Node Operation intent is empty or too large")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, fmt.Errorf("Node Operation intent is invalid")
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return nil, fmt.Errorf("Node Operation intent contains trailing data")
	}
	canonical, err := json.Marshal(value)
	if err != nil || len(canonical) > int(spec.MaximumPayload) {
		return nil, fmt.Errorf("Node Operation intent cannot be encoded")
	}
	return canonical, nil
}

func canonicalOperationResult(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if len(raw) > 1<<20 {
		return nil, fmt.Errorf("Node Operation result is too large")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, fmt.Errorf("Node Operation result is invalid")
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return nil, fmt.Errorf("Node Operation result contains trailing data")
	}
	canonical, err := json.Marshal(value)
	if err != nil || len(canonical) > 1<<20 {
		return nil, fmt.Errorf("Node Operation result cannot be encoded")
	}
	return canonical, nil
}

var phasePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

func safePhase(value string) bool {
	return phasePattern.MatchString(value)
}
