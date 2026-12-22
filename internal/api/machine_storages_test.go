package api

import (
	"reflect"
	"slices"
	"testing"
)

func TestMachineStoragesFollowTheMachineOrder(t *testing.T) {
	input := managedKubernetesClusterInput{Name: "roma", ControlPlanes: 1, ManagementPool: managedNodePoolInput{Name: "management", Count: 1}, ApplicationPools: []managedNodePoolInput{{Name: "app", Count: 1}}}
	if storages, err := managedClusterMachineStorages(&input); storages != nil || err != nil {
		t.Fatalf("machines without their own storage: %v %v", storages, err)
	}
	input.MachineStorages = map[string]string{"roma-app-1": " local-disk ", "roma-management-1": ""}
	storages, err := managedClusterMachineStorages(&input)
	if err != nil || !slices.Equal(storages, []string{"", "", "local-disk"}) || !reflect.DeepEqual(input.MachineStorages, map[string]string{"roma-app-1": "local-disk"}) {
		t.Fatalf("storages %q, saved %v, %v", storages, input.MachineStorages, err)
	}
	for _, invalid := range []map[string]string{{"roma-app-2": "local-disk"}, {"roma-app-1": "../etc"}, {"roma-app-1": "a b"}} {
		input.MachineStorages = invalid
		if _, err := managedClusterMachineStorages(&input); err == nil {
			t.Errorf("%v was accepted", invalid)
		}
	}
}
