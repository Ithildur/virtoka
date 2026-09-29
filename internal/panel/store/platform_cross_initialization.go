package store

import (
	"fmt"
	"reflect"

	"github.com/Ithildur/virtoka/internal/nodeproto"
)

func crossMigrationInitialization(plan CrossMigrationPlan) (nodeproto.CrossMigrationInitialization, error) {
	seed := nodeproto.CrossMigrationInitialization{}
	if plan.CurrentTarget.PVE != nil {
		seed.Source.PVE = &nodeproto.PVEDataTransferObject{Kind: nodeproto.PVEDataTransferDisk,
			OperationID: plan.OperationID, ObjectID: "initialization", Generation: plan.CurrentGeneration}
	} else {
		for _, volume := range plan.SourceNativeVolumes {
			if volume.Role == "cloud_init" {
				seed.Source.Native = &nodeproto.NativeDataTransferObject{Kind: nodeproto.NativeDataTransferVolume,
					Location: &volume.Location, ObjectPath: volume.ObjectPath}
			}
		}
	}
	if plan.NativeDestination != nil {
		volume := plan.NativeDestination.CloudInitVolume
		seed.Destination.Native = &nodeproto.NativeDataTransferObject{Kind: nodeproto.NativeDataTransferVolume,
			Location: &volume.Location, ObjectPath: nodeproto.CrossMigrationSeedSpool(plan.OperationID)}
	} else {
		seed.Destination.PVE = &nodeproto.PVEDataTransferObject{Kind: nodeproto.PVEDataTransferDisk,
			OperationID: plan.OperationID, ObjectID: "initialization", Generation: plan.DestinationGeneration}
	}
	if seed.Source.Validate() != nil || seed.Destination.Validate() != nil {
		return seed, fmt.Errorf("migration initialization endpoint is unavailable")
	}
	return seed, nil
}

func sameCrossInitialization(plan CrossMigrationPlan, result nodeproto.CrossMigrationInitialization) bool {
	wanted, err := crossMigrationInitialization(plan)
	return err == nil && reflect.DeepEqual(wanted.Source, result.Source) && reflect.DeepEqual(wanted.Destination, result.Destination)
}
