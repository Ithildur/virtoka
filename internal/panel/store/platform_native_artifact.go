package store

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const nativeProviderArtifactEncryptionDomain = "native-provider-artifact-v1"

// NativeProviderArtifactRef is the non-secret identity of one encrypted,
// upstream-native Provider document.
type NativeProviderArtifactRef struct {
	ID                  string             `json:"id"`
	ServerID            domain.ServerID    `json:"server_id"`
	BindingGeneration   uint64             `json:"binding_generation"`
	SourceOperationID   domain.OperationID `json:"source_operation_id"`
	ConfigurationDigest string             `json:"configuration_digest"`
	ArtifactSetDigest   string             `json:"artifact_set_digest"`
	Kind                string             `json:"kind"`
	Name                string             `json:"name"`
	Dependencies        []string           `json:"dependencies,omitempty"`
	MediaType           string             `json:"media_type"`
	FormatVersion       uint32             `json:"format_version"`
	Digest              string             `json:"digest"`
	PlaintextSize       uint64             `json:"plaintext_size"`
	CreatedAt           time.Time          `json:"created_at"`
}

func (tx *PlatformTx) storeNativeProviderArtifacts(ctx context.Context, operationID domain.OperationID,
	serverID domain.ServerID, generation uint64, configurationDigest string,
	set nodeproto.NativeProviderArtifactSet) ([]NativeProviderArtifactRef, error) {
	if operationID == "" || serverID == "" || generation == 0 || !validDigest(configurationDigest) ||
		set.Validate() != nil {
		return nil, fmt.Errorf("%w: Native Provider artifact identity is invalid", ErrInvalid)
	}
	refs := make([]NativeProviderArtifactRef, 0, len(set.Artifacts))
	for _, artifact := range set.Artifacts {
		ref, err := tx.storeNativeProviderArtifact(ctx, operationID, serverID, generation,
			configurationDigest, set.Digest, artifact)
		if err != nil {
			return nil, err
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

func (tx *PlatformTx) storeNativeProviderArtifact(ctx context.Context, operationID domain.OperationID,
	serverID domain.ServerID, generation uint64, configurationDigest, setDigest string,
	artifact nodeproto.NativeProviderArtifact) (NativeProviderArtifactRef, error) {
	id, err := newID("provider-artifact")
	if err != nil {
		return NativeProviderArtifactRef{}, err
	}
	ref := NativeProviderArtifactRef{ID: id, ServerID: serverID, BindingGeneration: generation,
		SourceOperationID: operationID, ConfigurationDigest: configurationDigest,
		ArtifactSetDigest: setDigest, Kind: artifact.Kind, Name: artifact.Name,
		Dependencies: slices.Clone(artifact.Dependencies),
		MediaType:    artifact.MediaType, FormatVersion: artifact.FormatVersion,
		Digest: artifact.Digest, PlaintextSize: uint64(len(artifact.Data)), CreatedAt: tx.now}
	if ref.Dependencies == nil {
		ref.Dependencies = []string{}
	}
	dependencies, err := json.Marshal(ref.Dependencies)
	if err != nil {
		return NativeProviderArtifactRef{}, err
	}
	envelope, err := tx.keyring.Seal(nativeProviderArtifactEncryptionDomain, nativeProviderArtifactAAD(ref), artifact.Data)
	if err != nil {
		return NativeProviderArtifactRef{}, err
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO native_provider_artifacts (
		id, server_id, binding_generation, source_operation_id, configuration_digest,
		artifact_set_digest, kind, name, dependencies_json, media_type,
		format_version, digest, plaintext_size, ciphertext,
		cipher_version, key_version, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, ref.ID, ref.ServerID,
		ref.BindingGeneration, ref.SourceOperationID, ref.ConfigurationDigest,
		ref.ArtifactSetDigest, ref.Kind, ref.Name, string(dependencies), ref.MediaType,
		ref.FormatVersion, ref.Digest, ref.PlaintextSize, envelope.Ciphertext,
		envelope.CipherVersion, envelope.KeyVersion, databaseTime(ref.CreatedAt)); err != nil {
		return NativeProviderArtifactRef{}, dbError(err)
	}
	return ref, nil
}

func nativeProviderArtifactAAD(ref NativeProviderArtifactRef) []string {
	return []string{ref.ID, string(ref.ServerID), strconv.FormatUint(ref.BindingGeneration, 10),
		string(ref.SourceOperationID), ref.ConfigurationDigest, ref.ArtifactSetDigest,
		ref.Kind, ref.Name, nativeProviderArtifactDependenciesJSON(ref.Dependencies), ref.MediaType,
		strconv.FormatUint(uint64(ref.FormatVersion), 10), ref.Digest,
		strconv.FormatUint(ref.PlaintextSize, 10)}
}

func nativeProviderArtifactDependenciesJSON(dependencies []string) string {
	raw, _ := json.Marshal(dependencies)
	return string(raw)
}
