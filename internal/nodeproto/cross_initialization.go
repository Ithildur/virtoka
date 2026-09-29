package nodeproto

import (
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
)

// CrossMigrationInitialization transfers the existing seed, including its
// Guest identity and credentials, over the authenticated data plane. RPC and
// durable operation records contain only endpoints and a content manifest.
type CrossMigrationInitialization struct {
	Source      DataTransferObject    `json:"source"`
	Destination DataTransferObject    `json:"destination"`
	Manifest    domain.ObjectManifest `json:"manifest,omitempty"`
}

func (seed CrossMigrationInitialization) validate(manifest bool) error {
	if seed.Source.Validate() != nil || seed.Destination.Validate() != nil ||
		(seed.Source.PVE == nil) == (seed.Destination.PVE == nil) {
		return fmt.Errorf("invalid initialization endpoints")
	}
	for _, object := range []DataTransferObject{seed.Source, seed.Destination} {
		if object.PVE != nil && (object.PVE.Kind != PVEDataTransferDisk || object.PVE.ObjectID != "initialization") ||
			object.Native != nil && object.Native.Kind != NativeDataTransferVolume {
			return fmt.Errorf("invalid initialization object")
		}
	}
	if !manifest {
		if seed.Manifest != (domain.ObjectManifest{}) {
			return fmt.Errorf("unexpected initialization manifest")
		}
		return nil
	}
	if seed.Manifest.ObjectID != "initialization" || seed.Manifest.SizeBytes == 0 ||
		seed.Manifest.SizeBytes > domain.NativeCloudInitVolumeSize || !digestPattern.MatchString(seed.Manifest.Digest) ||
		seed.Manifest.ChunkSize < 64<<10 || seed.Manifest.ChunkSize > 16<<20 ||
		seed.Manifest.ChunkSize&(seed.Manifest.ChunkSize-1) != 0 {
		return fmt.Errorf("invalid initialization manifest")
	}
	return nil
}

func (seed CrossMigrationInitialization) matches(current, target ServerTarget, operation domain.OperationID, generation uint64) bool {
	if (seed.Source.PVE != nil) != (current.PVE != nil) || (seed.Destination.PVE != nil) != (target.PVE != nil) {
		return false
	}
	if seed.Source.PVE != nil && (seed.Source.PVE.OperationID != operation || seed.Source.PVE.Generation != generation) {
		return false
	}
	return seed.Destination.PVE == nil || seed.Destination.PVE.OperationID == operation && seed.Destination.PVE.Generation == generation+1
}
