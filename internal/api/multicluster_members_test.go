package api

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"kubephos.dev/kubephos/internal/domain"
)

func TestMultiClusterAcceptsUpToEightMembers(t *testing.T) {
	input := managedKubernetesClusterInput{Name: "fleet", Mode: "multi"}
	for index := 1; index <= maxMultiClusterMembers+1; index++ {
		input.Members = append(input.Members, managedKubernetesClusterInput{Name: fmt.Sprintf("fleet-%d", index), ClusterID: index, PodCIDR: fmt.Sprintf("10.%d.0.0/16", 63+index), ServiceCIDR: fmt.Sprintf("10.%d.0.0/16", 127+index)})
	}
	if err := validateMultiClusterMembers(managedKubernetesClusterInput{Name: input.Name, Members: input.Members[:maxMultiClusterMembers]}); err != nil {
		t.Fatalf("rejected %d members: %v", maxMultiClusterMembers, err)
	}
	if err := validateMultiClusterMembers(input); err == nil {
		t.Fatal("accepted more members than the managed mesh supports")
	}
}

func TestMemberInputKeepsItsOwnConnection(t *testing.T) {
	environment := managedKubernetesClusterInput{WorkspaceID: "ws", ConnectionID: "minis", TemplateID: "tpl-minis", HarborID: "harbor-minis", NFSID: "nfs-minis", ScrapeInterval: "15s", Retention: "15d", HostMetricsTargets: []string{"192.168.1.100:9100"}, Components: []string{"cilium"}}
	inherited := multiClusterMemberInput(environment, managedKubernetesClusterInput{Name: "edge"})
	if inherited.ConnectionID != "minis" || inherited.HarborID != "harbor-minis" || inherited.Networking != "cilium" || inherited.ControlPlaneZones[0] != "edge" {
		t.Fatalf("member did not inherit the environment: %+v", inherited)
	}
	own := multiClusterMemberInput(environment, managedKubernetesClusterInput{Name: "cloud", ConnectionID: "pve", TemplateID: "tpl-pve", HarborID: "harbor-pve", NFSID: "nfs-pve"})
	if own.ConnectionID != "pve" || own.TemplateID != "tpl-pve" || own.HarborID != "harbor-pve" || own.NFSID != "nfs-pve" || own.WorkspaceID != "ws" || own.Retention != "15d" || len(own.HostMetricsTargets) != 1 {
		t.Fatalf("member lost its own infrastructure: %+v", own)
	}
}

func TestClaimsCountMembersOnTheirOwnConnection(t *testing.T) {
	var spec map[string]any
	if err := json.Unmarshal([]byte(`{"mode":"multi","members":[{"connectionId":"minis","baseVMID":100},{"baseVMID":200},{"connectionId":"pve","baseVMID":300}]}`), &spec); err != nil {
		t.Fatal(err)
	}
	vmids := func(connection string) []int {
		result := []int{}
		for _, claim := range provisioningClaimSpecs(spec, "minis", connection) {
			result = append(result, intField(claim, "baseVMID"))
		}
		return result
	}
	if got := vmids("minis"); !slices.Equal(got, []int{100, 200}) {
		t.Fatalf("minis claims: %v", got)
	}
	if got := vmids("pve"); !slices.Equal(got, []int{300}) {
		t.Fatalf("pve claims: %v", got)
	}
	single := map[string]any{"baseVMID": 400}
	if len(provisioningClaimSpecs(single, "minis", "pve")) != 0 || len(provisioningClaimSpecs(single, "minis", "minis")) != 1 {
		t.Fatal("single cluster claims leaked across connections")
	}
}

func TestClusterDependenciesKeepEveryDistinctService(t *testing.T) {
	got := managedClusterDependencies("cluster", []string{"tpl", "harbor", "nfs", "tpl", "harbor", "nfs", "tpl-pve", "harbor-pve", "nfs-pve"})
	if len(got) != 6 || got[3].DependsOnID != "tpl-pve" || got[3].Relation != "machine-template" || got[5].Relation != "shared-storage" {
		t.Fatalf("dependencies: %+v", got)
	}
}

// meshEnvironmentFixture is the saved workflow of a two member environment.
func meshEnvironmentFixture() domain.PipelineDefinition {
	definition := domain.PipelineDefinition{Result: domain.PipelineOutput{Stage: "mesh", Output: "cluster-environment"}}
	members := []map[string]any{}
	bindings := []domain.PipelineBinding{}
	for index := 1; index <= 2; index++ {
		prefix := fmt.Sprintf("c%d-", index)
		for _, stage := range memberStagesFixture().Stages {
			stage.ID = prefix + stage.ID
			for i := range stage.Bindings {
				stage.Bindings[i].FromStage = prefix + stage.Bindings[i].FromStage
			}
			definition.Stages = append(definition.Stages, stage)
		}
		members = append(members, map[string]any{"name": fmt.Sprintf("fleet-%d", index), "clusterId": index, "podCIDR": fmt.Sprintf("10.%d.0.0/16", 63+index), "connectionRef": "", "observabilityRef": "", "platformRef": "", "inventoryRef": ""})
		for _, binding := range meshMemberBindings {
			bindings = append(bindings, domain.PipelineBinding{Path: fmt.Sprintf("/members/%d/%s", index-1, binding.field), FromStage: prefix + binding.stage, FromOutput: binding.output})
		}
	}
	definition.Stages = append(definition.Stages, domain.PipelineStage{ID: "mesh", PluginID: meshPluginID, Spec: marshalRaw(map[string]any{"name": "fleet", "members": members}), Bindings: bindings})
	return withParallelClusterProvisioning(withSharedMultiClusterSSHKey(definition, 2), 2)
}

func memberStagesFixture() domain.PipelineDefinition {
	return domain.PipelineDefinition{Stages: []domain.PipelineStage{
		{ID: "machines", PluginID: "io.kubephos.infrastructure.proxmox.topology", Spec: marshalRaw(map[string]any{"connectionRef": "pve", "node": "pve3", "machineAccessRef": ""})},
		{ID: "kubernetes", PluginID: "io.kubephos.cluster.k3s.bootstrap", Spec: marshalRaw(map[string]any{}), Bindings: []domain.PipelineBinding{{Path: "/machineSetRef", FromStage: "machines", FromOutput: "machine-set"}}},
		{ID: "storage", PluginID: "storage", Spec: marshalRaw(map[string]any{})},
		{ID: "observability", PluginID: "observability", Spec: marshalRaw(map[string]any{})},
		{ID: "platform", PluginID: "platform", Spec: marshalRaw(map[string]any{})},
	}}
}

func TestMemberAdditionExtendsTheMesh(t *testing.T) {
	source := meshEnvironmentFixture()
	definition, err := memberAdditionDefinition(source, memberStagesFixture(), managedKubernetesClusterInput{Name: "fleet-cloud", ClusterID: 7, PodCIDR: "10.70.0.0/16"})
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, stage := range definition.Stages {
		ids = append(ids, stage.ID)
	}
	if len(ids) != 16 || ids[len(ids)-1] != "mesh" || !slices.Contains(ids, "c3-platform") || !slices.Contains(ids, "c1-machines") {
		t.Fatalf("stages: %v", ids)
	}
	mesh := definition.Stages[len(definition.Stages)-1]
	var spec struct {
		Members []struct {
			Name      string `json:"name"`
			ClusterID int    `json:"clusterId"`
		} `json:"members"`
	}
	if err := json.Unmarshal(mesh.Spec, &spec); err != nil || len(spec.Members) != 3 || spec.Members[2].Name != "fleet-cloud" || spec.Members[2].ClusterID != 7 {
		t.Fatalf("mesh members: %s", mesh.Spec)
	}
	if !slices.ContainsFunc(mesh.Bindings, func(binding domain.PipelineBinding) bool {
		return binding.Path == "/members/2/connectionRef" && binding.FromStage == "c3-kubernetes"
	}) || !slices.Contains(mesh.DependsOn, "c3-platform") {
		t.Fatalf("mesh does not wait for the new member: %+v %v", mesh.Bindings, mesh.DependsOn)
	}
	for _, stage := range definition.Stages {
		if stage.ID == "c3-machines" {
			if !slices.ContainsFunc(stage.Bindings, func(binding domain.PipelineBinding) bool {
				return binding.Path == "/machineAccessRef" && binding.FromStage == "c1-machines"
			}) {
				t.Fatalf("new member does not share the environment SSH key: %+v", stage.Bindings)
			}
		}
		if stage.ID == "c3-kubernetes" && stage.Bindings[0].FromStage != "c3-machines" {
			t.Fatalf("new member binding not prefixed: %+v", stage.Bindings)
		}
	}
	if _, err := memberAdditionDefinition(definition, memberStagesFixture(), managedKubernetesClusterInput{Name: "again"}); err != nil {
		t.Fatalf("a fourth member could not be added: %v", err)
	}
}

func TestMemberRemovalRestoresThePreviousMesh(t *testing.T) {
	source := meshEnvironmentFixture()
	added, err := memberAdditionDefinition(source, memberStagesFixture(), managedKubernetesClusterInput{Name: "fleet-cloud", ClusterID: 7, PodCIDR: "10.70.0.0/16"})
	if err != nil {
		t.Fatal(err)
	}
	removed, err := memberRemovalDefinition(added, 3, 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, stage := range removed.Stages {
		if strings.HasPrefix(stage.ID, "c3-") {
			t.Fatalf("removed member stage kept: %s", stage.ID)
		}
	}
	mesh := removed.Stages[len(removed.Stages)-1]
	if mesh.ID != "mesh" || len(mesh.Bindings) != 2*len(meshMemberBindings) || slices.ContainsFunc(mesh.DependsOn, func(dependency string) bool { return strings.HasPrefix(dependency, "c3-") }) {
		t.Fatalf("mesh still refers to the removed member: %+v %v", mesh.Bindings, mesh.DependsOn)
	}
	if _, err := memberRemovalDefinition(source, 2, 1); err == nil {
		t.Fatal("removed a member from a two member environment")
	}
}
