package controller

import (
	"fmt"
	"strings"
)

// An autoscaler may patch the Deployments and StatefulSets of its application, for example
// to change their container resources with a rollout. A patch could also change what their
// pods run: their image and command, the secrets they mount, their service account or their
// privileges. An admission policy, bound to the service account of the controller, lets its
// changes through only when the pods would run exactly as before, apart from the resources
// of their containers. The workload itself may still change its replicas, its update
// strategy, its labels and its annotations. The controller may not change its own
// Deployment at all, so it cannot loosen what confines it.

// podFields are the fields of a pod spec that must not change, every field but containers
// as of Kubernetes 1.33. A field the cluster does not know would make the policy reject
// every change, so fields added later are not listed.
var podFields = []string{
	"volumes", "initContainers", "ephemeralContainers", "restartPolicy", "terminationGracePeriodSeconds",
	"activeDeadlineSeconds", "dnsPolicy", "nodeSelector", "serviceAccountName", "serviceAccount",
	"automountServiceAccountToken", "nodeName", "hostNetwork", "hostPID", "hostIPC", "shareProcessNamespace",
	"securityContext", "imagePullSecrets", "hostname", "subdomain", "affinity", "schedulerName", "tolerations",
	"hostAliases", "priorityClassName", "priority", "dnsConfig", "readinessGates", "runtimeClassName",
	"enableServiceLinks", "preemptionPolicy", "overhead", "topologySpreadConstraints", "setHostnameAsFQDN",
	"os", "hostUsers", "schedulingGates", "resourceClaims", "resources",
}

// containerFields are the fields of a container that must not change: every field but its
// resources and how they are resized.
var containerFields = []string{
	"image", "command", "args", "workingDir", "ports", "envFrom", "env", "restartPolicy", "volumeMounts",
	"volumeDevices", "livenessProbe", "readinessProbe", "startupProbe", "lifecycle", "terminationMessagePath",
	"terminationMessagePolicy", "imagePullPolicy", "securityContext", "stdin", "stdinOnce", "tty",
}

// policyName names the cluster-wide policy of a run after the run and its namespace.
func policyName(namespace, name string) string {
	return name + "-" + namespace
}

// admissionPolicy returns the policy of a run and its binding to the application namespace.
// Besides the workloads, it covers their scale subresource and the HorizontalPodAutoscalers
// the controller creates, so that the controller cannot scale itself, directly or through
// an autoscaler: two controllers would scale the same workloads.
// It also bounds the replicas the controller asks for, directly or through an autoscaler,
// to replicaLimit, unless a workload already runs more: code that is not an autoscaler
// cannot fill the cluster with pods. The bound is a safety ceiling, not the maximum of the
// run, which the autoscaler reads and keeps by itself, as it sees fit.
func admissionPolicy(namespace, name string, replicaLimit int, metadata map[string]any) []map[string]any {
	policyMetadata := map[string]any{"name": policyName(namespace, name), "labels": metadata["labels"], "annotations": metadata["annotations"]}
	user := "system:serviceaccount:" + namespace + ":" + name
	policy := map[string]any{
		"apiVersion": "admissionregistration.k8s.io/v1", "kind": "ValidatingAdmissionPolicy", "metadata": policyMetadata,
		"spec": map[string]any{
			"failurePolicy": "Fail",
			"matchConstraints": map[string]any{
				"namespaceSelector": map[string]any{"matchLabels": map[string]string{"kubernetes.io/metadata.name": namespace}},
				"resourceRules": []map[string]any{
					{"apiGroups": []string{"apps"}, "apiVersions": []string{"*"}, "resources": []string{"deployments", "statefulsets", "deployments/scale", "statefulsets/scale"}, "operations": []string{"UPDATE"}},
					{"apiGroups": []string{"autoscaling"}, "apiVersions": []string{"*"}, "resources": []string{"horizontalpodautoscalers"}, "operations": []string{"CREATE", "UPDATE"}},
				},
			},
			"matchConditions": []map[string]string{{"name": "autoscaler", "expression": fmt.Sprintf("request.userInfo.username == %q", user)}},
			"variables": []map[string]string{
				{"name": "new", "expression": "object.spec.template"},
				{"name": "old", "expression": "oldObject.spec.template"},
				// workload holds for a change to a Deployment or StatefulSet itself, not to its scale.
				{"name": "workload", "expression": "request.resource.resource != 'horizontalpodautoscalers' && request.subResource == ''"},
				{"name": "replicas", "expression": replicasOf("object")},
				{"name": "previous", "expression": "oldObject == null ? 0 : " + replicasOf("oldObject")},
			},
			"validations": []map[string]string{
				{"expression": fmt.Sprintf("request.resource.resource == 'horizontalpodautoscalers' ? !(object.spec.scaleTargetRef.kind == 'Deployment' && object.spec.scaleTargetRef.name == %q) : object.metadata.name != %q", name, name),
					"message": "The autoscaler may not change or scale its own controller."},
				{"expression": fmt.Sprintf("variables.replicas <= %d || variables.replicas <= variables.previous", replicaLimit),
					"message": fmt.Sprintf("The autoscaler may not ask for more than %d replicas of a workload.", replicaLimit)},
				{"expression": "!variables.workload || object.spec.selector == oldObject.spec.selector", "message": "The autoscaler may not change the selector of a workload."},
				{"expression": "!variables.workload || " + unchanged("variables.new", "variables.old", "metadata"), "message": "The autoscaler may not change the labels or annotations of the pods."},
				{"expression": "!variables.workload || " + podUnchanged(), "message": "The autoscaler may change only the resources of the containers in the pod template."},
				{"expression": "!variables.workload || " + containersUnchanged(), "message": "The autoscaler may change only the resources of the containers in the pod template."},
			},
		},
	}
	binding := map[string]any{
		"apiVersion": "admissionregistration.k8s.io/v1", "kind": "ValidatingAdmissionPolicyBinding", "metadata": policyMetadata,
		"spec": map[string]any{"policyName": policyName(namespace, name), "validationActions": []string{"Deny"}},
	}
	return []map[string]any{policy, binding}
}

// replicasOf is a CEL expression for the replicas an object asks for: the maximum of an
// autoscaler, or the replicas of a workload or of its scale, 1 when left out.
func replicasOf(object string) string {
	return fmt.Sprintf("request.resource.resource == 'horizontalpodautoscalers' ? %[1]s.spec.maxReplicas : (has(%[1]s.spec.replicas) ? %[1]s.spec.replicas : 1)", object)
}

// replicaCeiling bounds the replicas of a workload.
const replicaCeiling = 100

// replicaLimit is the ceiling, or the maximum of the run when it allows more.
func replicaLimit(settings Settings) int {
	return max(settings.MaxReplicas, replicaCeiling)
}

// unchanged is a CEL expression that holds when the field is equal in both objects, or
// absent from both.
func unchanged(current, previous, field string) string {
	return fmt.Sprintf("(has(%[1]s.%[3]s) ? has(%[2]s.%[3]s) && %[1]s.%[3]s == %[2]s.%[3]s : !has(%[2]s.%[3]s))", current, previous, field)
}

func podUnchanged() string {
	conditions := make([]string, len(podFields))
	for index, field := range podFields {
		conditions[index] = unchanged("variables.new.spec", "variables.old.spec", field)
	}
	return strings.Join(conditions, " && ")
}

// containersUnchanged holds when the template has the same containers, by name, each with
// the same fields apart from its resources.
func containersUnchanged() string {
	conditions := make([]string, len(containerFields))
	for index, field := range containerFields {
		conditions[index] = unchanged("c", "o", field)
	}
	return "variables.new.spec.containers.size() == variables.old.spec.containers.size() && " +
		"variables.new.spec.containers.all(c, variables.old.spec.containers.exists(o, o.name == c.name && " + strings.Join(conditions, " && ") + "))"
}
