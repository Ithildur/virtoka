package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Ithildur/virtoka/internal/credential"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

type executionInput struct {
	Method  nodeproto.Method    `json:"method"`
	Digest  string              `json:"digest"`
	Payload credential.Envelope `json:"payload"`
}

// Startup is the only safe point to remove inputs written before a crashed
// admission: live RPCs may still be between input persistence and journaling.
func (store *Store) cleanExecutionInputs() error {
	root := filepath.Join(store.root, "execution-inputs")
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".state-") {
			continue
		}
		id := domain.OperationID(strings.TrimSuffix(entry.Name(), ".json"))
		if entry.IsDir() || !safeIdentifier(string(id)) || entry.Name() != string(id)+".json" {
			return fmt.Errorf("invalid execution input record")
		}
		if err := store.DiscardExecutionInput(id); err != nil {
			return err
		}
	}
	return nil
}

func (store *Store) saveExecutionInput(operation Operation, payload []byte) error {
	if len(payload) == 0 {
		return nil
	}
	if _, local := store.scheduledRuns[operation.ID]; local {
		return nil
	}
	if len(payload) > 16<<20 {
		return fmt.Errorf("execution input is invalid")
	}
	var input executionInput
	if err := readEnvelope(store.executionInputPath(operation.ID), &input); err == nil {
		if input.Method != operation.Method || input.Digest != operation.InputDigest {
			return ErrConflict
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	envelope, err := store.executionKey.Seal("node-execution-input", []string{store.identity.InstallationID, string(operation.ID), operation.InputDigest, string(operation.Method)}, payload)
	if err != nil {
		return err
	}
	return store.writeEnvelope(store.executionInputPath(operation.ID), executionInput{Method: operation.Method, Digest: operation.InputDigest, Payload: envelope})
}

func (store *Store) executionInputPath(id domain.OperationID) string {
	return filepath.Join(store.root, "execution-inputs", string(id)+".json")
}

// ExecutionInput opens only the exact accepted operation's recovery material.
// The caller owns and clears the returned bytes.
func (store *Store) ExecutionInput(operation Operation) ([]byte, bool, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if !safeIdentifier(string(operation.ID)) {
		return nil, false, ErrConflict
	}
	var input executionInput
	if err := readEnvelope(store.executionInputPath(operation.ID), &input); errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	} else if err != nil {
		return nil, false, err
	}
	if input.Method != operation.Method || input.Digest != operation.InputDigest {
		return nil, false, ErrConflict
	}
	payload, err := store.executionKey.Open(input.Payload, "node-execution-input", []string{store.identity.InstallationID, string(operation.ID), operation.InputDigest, string(operation.Method)})
	return payload, true, err
}

// DiscardExecutionInput removes material only after rejection or a terminal fact.
func (store *Store) DiscardExecutionInput(id domain.OperationID) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	if !safeIdentifier(string(id)) {
		return ErrConflict
	}
	if operation, exists := store.journal[id]; exists && !operation.State.Terminal() {
		return nil
	}
	err := os.Remove(store.executionInputPath(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	directory, err := os.Open(filepath.Join(store.root, "execution-inputs"))
	if err != nil {
		return err
	}
	err = directory.Sync()
	closeErr := directory.Close()
	if err != nil {
		return err
	}
	return closeErr
}
