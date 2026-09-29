package state

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Ithildur/virtoka/internal/credential"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const providerArtifactDomain = "node-provider-artifact-v1"

type sealedProviderArtifacts struct {
	SchemaVersion uint32             `json:"schema_version"`
	OperationID   domain.OperationID `json:"operation_id"`
	Digest        string             `json:"digest"`
	CipherVersion uint32             `json:"cipher_version"`
	KeyVersion    uint32             `json:"key_version"`
	Ciphertext    []byte             `json:"ciphertext"`
}

// SaveProviderArtifacts persists one exact transient Provider definition
// encrypted outside the ordinary Operation journal. It is idempotent only for
// the same operation and artifact digest.
func (store *Store) SaveProviderArtifacts(operationID domain.OperationID,
	set nodeproto.NativeProviderArtifactSet) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.artifactKey == nil || !safeIdentifier(string(operationID)) || set.Validate() != nil {
		return fmt.Errorf("Node Provider artifact identity is invalid")
	}
	path := store.providerArtifactPath(operationID)
	if _, err := os.Lstat(path); err == nil {
		stored, readErr := store.readProviderArtifacts(path, operationID, set.Digest)
		clearProviderArtifactSet(stored)
		return readErr
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	raw, err := json.Marshal(set)
	if err != nil {
		return err
	}
	defer clear(raw)
	envelope, err := store.artifactKey.Seal(providerArtifactDomain,
		[]string{string(operationID), set.Digest}, raw)
	if err != nil {
		return err
	}
	sealed := sealedProviderArtifacts{SchemaVersion: schemaVersion, OperationID: operationID,
		Digest: set.Digest, CipherVersion: envelope.CipherVersion,
		KeyVersion: envelope.KeyVersion, Ciphertext: envelope.Ciphertext}
	return store.writeEnvelope(path, sealed)
}

// ProviderArtifacts opens the exact encrypted artifact set needed to resume a
// Provider operation after process or network recovery. The caller owns and
// clears the returned Data slices.
func (store *Store) ProviderArtifacts(operationID domain.OperationID) (nodeproto.NativeProviderArtifactSet, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.artifactKey == nil || !safeIdentifier(string(operationID)) {
		return nodeproto.NativeProviderArtifactSet{}, fmt.Errorf("Node Provider artifact identity is invalid")
	}
	return store.readProviderArtifacts(store.providerArtifactPath(operationID), operationID, "")
}

func (store *Store) readProviderArtifacts(path string, operationID domain.OperationID,
	digest string) (nodeproto.NativeProviderArtifactSet, error) {
	var sealed sealedProviderArtifacts
	if err := readEnvelope(path, &sealed); err != nil {
		return nodeproto.NativeProviderArtifactSet{}, err
	}
	if sealed.SchemaVersion != schemaVersion || sealed.OperationID != operationID ||
		!validDigest(sealed.Digest) || digest != "" && sealed.Digest != digest {
		return nodeproto.NativeProviderArtifactSet{}, ErrConflict
	}
	digest = sealed.Digest
	raw, err := store.artifactKey.Open(credential.Envelope{CipherVersion: sealed.CipherVersion,
		KeyVersion: sealed.KeyVersion, Ciphertext: sealed.Ciphertext}, providerArtifactDomain,
		[]string{string(operationID), digest})
	if err != nil {
		return nodeproto.NativeProviderArtifactSet{}, err
	}
	defer clear(raw)
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var set nodeproto.NativeProviderArtifactSet
	if err := decoder.Decode(&set); err != nil {
		return nodeproto.NativeProviderArtifactSet{}, err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF || set.Validate() != nil || set.Digest != digest {
		clearProviderArtifactSet(set)
		return nodeproto.NativeProviderArtifactSet{}, fmt.Errorf("stored Node Provider artifact is invalid")
	}
	return set, nil
}

// DeleteProviderArtifacts removes completed temporary Provider material.
// Absence is success so crash recovery may repeat final cleanup.
func (store *Store) DeleteProviderArtifacts(operationID domain.OperationID) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.artifactKey == nil || !safeIdentifier(string(operationID)) {
		return fmt.Errorf("Node Provider artifact identity is invalid")
	}
	if err := os.Remove(store.providerArtifactPath(operationID)); err != nil && !errors.Is(err, os.ErrNotExist) {
		store.reportJournalFailure(store.providerArtifactPath(operationID), err)
		return err
	}
	directory, err := os.Open(store.artifacts)
	if err != nil {
		store.reportJournalFailure(store.providerArtifactPath(operationID), err)
		return err
	}
	defer directory.Close()
	err = directory.Sync()
	store.reportJournalFailure(store.providerArtifactPath(operationID), err)
	return err
}

func (store *Store) providerArtifactPath(operationID domain.OperationID) string {
	return filepath.Join(store.artifacts, string(operationID)+".json")
}

func clearProviderArtifactSet(set nodeproto.NativeProviderArtifactSet) {
	for index := range set.Artifacts {
		clear(set.Artifacts[index].Data)
	}
}
