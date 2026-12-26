package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"sort"
	"strconv"
	"strings"

	"kubephos.dev/kubephos/internal/autoscalersource"
)

const (
	controllerLabel = "kubephos.dev/autoscaler"
	containerName   = "autoscaler"
	// The Prometheus of KubePhos observability, which the controller may query.
	prometheusNamespace = "kubephos-observability"
	prometheusURL       = "http://kubephos-observability-kub-prometheus.kubephos-observability.svc:9090"
	prometheusPort      = 9090
	// An unprivileged user, for images that would otherwise run as root.
	runAsUser = 65532
)

// ownedObject is a resource of a run: a kind and its name.
type ownedObject struct {
	kind, name string
}

// ownedObjects are the resources of a run, in the order they are removed: the controller
// first, its permissions next, and the admission policy that confines them only after
// those. All but the cluster-wide policy are named after the run, in the application
// namespace. With Cilium, a Cilium policy lets the controller reach the Kubernetes API,
// which Cilium does not match by address.
func ownedObjects(namespace, name string, cilium bool) []ownedObject {
	objects := []ownedObject{{"deployment", name}}
	if cilium {
		objects = append(objects, ownedObject{"ciliumnetworkpolicy", name})
	}
	return append(objects,
		ownedObject{"networkpolicy", name}, ownedObject{"rolebinding", name}, ownedObject{"role", name},
		ownedObject{"validatingadmissionpolicybinding", policyName(namespace, name)},
		ownedObject{"validatingadmissionpolicy", policyName(namespace, name)},
		ownedObject{"serviceaccount", name})
}

// permissionRules are the role rules of each permission an autoscaler may ask for, in the
// application namespace only: scale workloads, resize pods in place, manage the
// autoscalers it relies on, and read pod metrics. Nothing outside the namespace, and no
// secrets. A published image gets them all; an image built from a repository gets those
// its descriptor asks for.
var permissionRules = map[string][]map[string]any{
	"scale-workloads": {
		{"apiGroups": []string{"apps"}, "resources": []string{"deployments", "statefulsets"}, "verbs": []string{"get", "list", "watch", "patch"}},
		{"apiGroups": []string{"apps"}, "resources": []string{"deployments/scale", "statefulsets/scale"}, "verbs": []string{"get", "update", "patch"}},
	},
	"resize-pods":  {{"apiGroups": []string{""}, "resources": []string{"pods/resize"}, "verbs": []string{"update", "patch"}}},
	"manage-hpas":  {{"apiGroups": []string{"autoscaling"}, "resources": []string{"horizontalpodautoscalers"}, "verbs": []string{"get", "list", "watch", "create", "update", "patch", "delete", "deletecollection"}}},
	"read-metrics": {{"apiGroups": []string{"metrics.k8s.io"}, "resources": []string{"pods"}, "verbs": []string{"get", "list"}}},
}

// readPods lets an autoscaler that scales or resizes see the pods it acts on.
var readPods = map[string]any{"apiGroups": []string{""}, "resources": []string{"pods"}, "verbs": []string{"get", "list", "watch"}}

// rules returns the role rules of the permissions, in a stable order.
func rules(permissions []string) []map[string]any {
	result := []map[string]any{}
	if slices.Contains(permissions, "scale-workloads") || slices.Contains(permissions, "resize-pods") {
		result = append(result, readPods)
	}
	for _, permission := range autoscalersource.Permissions {
		if slices.Contains(permissions, permission) {
			result = append(result, permissionRules[permission]...)
		}
	}
	return result
}

// network is what the network policies of a run depend on in the cluster: the addresses
// the Kubernetes API is served from, and whether Cilium enforces the policies.
type network struct {
	API    []endpoint
	Cilium bool
}

// endpoint is an address the Kubernetes API is served from.
type endpoint struct {
	IP   string
	Port int
}

// resources renders the controller of a run and what confines it: its service account and
// role, network policies that let it reach only the Kubernetes API, the cluster DNS and
// Prometheus, and a deployment whose pod runs unprivileged on a read-only file system.
func resources(input stepInput, application applicationDeployment, binding targetBinding, cluster network) ([]byte, error) {
	if err := input.Settings.validateBounds(); err != nil {
		return nil, err
	}
	parameters, err := parameterVariables(input.Parameters)
	if err != nil {
		return nil, err
	}
	namespace := application.Spec.Namespace
	labels := map[string]string{"app.kubernetes.io/name": "kubephos-autoscaler", "app.kubernetes.io/managed-by": "kubephos", controllerLabel: input.Name}
	metadata := map[string]any{"name": input.Name, "namespace": namespace, "labels": labels, "annotations": map[string]string{ownershipKey: input.Marker}}
	// The admission policy comes first, so that the permissions are never granted without it.
	objects := admissionPolicy(namespace, input.Name, replicaLimit(input.Settings), metadata)
	objects = append(objects, []map[string]any{
		{"apiVersion": "v1", "kind": "ServiceAccount", "metadata": metadata},
		{"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "Role", "metadata": metadata, "rules": rules(input.Permissions)},
		{"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "RoleBinding", "metadata": metadata,
			"subjects": []map[string]string{{"kind": "ServiceAccount", "name": input.Name, "namespace": namespace}},
			"roleRef":  map[string]string{"apiGroup": "rbac.authorization.k8s.io", "kind": "Role", "name": input.Name}},
		{"apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicy", "metadata": metadata, "spec": networkPolicy(input.Name, cluster.API)},
		{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": metadata, "spec": deployment(input, labels, append(contractVariables(input, application, binding), parameters...))},
	}...)
	if cluster.Cilium {
		objects = append(objects, map[string]any{"apiVersion": "cilium.io/v2", "kind": "CiliumNetworkPolicy", "metadata": metadata, "spec": map[string]any{
			"endpointSelector": map[string]any{"matchLabels": map[string]string{controllerLabel: input.Name}},
			"egress":           []map[string]any{{"toEntities": []string{"kube-apiserver"}}},
		}})
	}
	parts := make([]string, len(objects))
	for index, object := range objects {
		value, _ := json.Marshal(object)
		parts[index] = string(value)
	}
	return []byte(strings.Join(parts, "\n---\n")), nil
}

// networkPolicy lets nothing reach the controller, and the controller reach only the
// Kubernetes API, the cluster DNS and Prometheus: no other workload, and not the Internet.
func networkPolicy(name string, api []endpoint) map[string]any {
	egress := []map[string]any{
		{"to": []map[string]any{{"namespaceSelector": map[string]any{"matchLabels": map[string]string{"kubernetes.io/metadata.name": "kube-system"}}}},
			"ports": []map[string]any{{"protocol": "UDP", "port": 53}, {"protocol": "TCP", "port": 53}}},
		{"to": []map[string]any{{"namespaceSelector": map[string]any{"matchLabels": map[string]string{"kubernetes.io/metadata.name": prometheusNamespace}}}},
			"ports": []map[string]any{{"protocol": "TCP", "port": prometheusPort}}},
	}
	for _, address := range api {
		egress = append(egress, map[string]any{"to": []map[string]any{{"ipBlock": map[string]string{"cidr": hostCIDR(address.IP)}}},
			"ports": []map[string]any{{"protocol": "TCP", "port": address.Port}}})
	}
	return map[string]any{"podSelector": map[string]any{"matchLabels": map[string]string{controllerLabel: name}}, "policyTypes": []string{"Ingress", "Egress"}, "ingress": []any{}, "egress": egress}
}

func hostCIDR(ip string) string {
	if parsed := net.ParseIP(ip); parsed != nil && parsed.To4() == nil {
		return ip + "/128"
	}
	return ip + "/32"
}

// deployment runs one controller at a time, never two: an update stops the old pod before
// the new one starts, so two controllers never scale the same workloads. The pod stays out
// of the service mesh and off the application nodes.
func deployment(input stepInput, labels map[string]string, environment []map[string]string) map[string]any {
	container := map[string]any{
		"name": containerName, "image": input.Image, "imagePullPolicy": "IfNotPresent", "env": environment,
		"volumeMounts":    []map[string]any{{"name": "scratch", "mountPath": "/tmp"}, {"name": "data", "mountPath": "/data"}},
		"resources":       map[string]any{"requests": map[string]string{"cpu": "100m", "memory": "128Mi"}, "limits": map[string]string{"cpu": "1", "memory": "512Mi"}},
		"securityContext": map[string]any{"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true, "capabilities": map[string]any{"drop": []string{"ALL"}}},
	}
	pod := map[string]any{
		"serviceAccountName": input.Name,
		"enableServiceLinks": false,
		// The pod runs in a user namespace of its own: its users are not users of the node,
		// so code that escaped the container would have no rights there.
		"hostUsers":       false,
		"nodeSelector":    map[string]string{"kubephos.dev/role": "management"},
		"securityContext": map[string]any{"runAsNonRoot": true, "runAsUser": runAsUser, "runAsGroup": runAsUser, "fsGroup": runAsUser, "seccompProfile": map[string]string{"type": "RuntimeDefault"}},
		"containers":      []map[string]any{container},
		// /tmp and /data are the only writable folders, emptied after each run: many programs
		// keep their files in /data, and run as they are.
		"volumes": []map[string]any{{"name": "scratch", "emptyDir": map[string]string{"sizeLimit": "1Gi"}}, {"name": "data", "emptyDir": map[string]string{"sizeLimit": "1Gi"}}},
	}
	podLabels := map[string]string{"istio.io/dataplane-mode": "none"}
	for key, value := range labels {
		podLabels[key] = value
	}
	return map[string]any{
		"replicas": 1, "strategy": map[string]string{"type": "Recreate"},
		"selector": map[string]any{"matchLabels": map[string]string{controllerLabel: input.Name}},
		"template": map[string]any{"metadata": map[string]any{"labels": podLabels, "annotations": map[string]string{ownershipKey: input.Marker, "sidecar.istio.io/inject": "false"}}, "spec": pod},
	}
}

// contractVariables tell the controller what it scales and within which bounds; they are
// documented in docs/autoscaler-controller.md.
func contractVariables(input stepInput, application applicationDeployment, binding targetBinding) []map[string]string {
	targets := make([]string, len(binding.Spec.Targets))
	for index, target := range binding.Spec.Targets {
		targets[index] = target.Name
	}
	variables := []map[string]string{
		{"name": "KUBEPHOS_NAMESPACE", "value": application.Spec.Namespace},
		{"name": "KUBEPHOS_TARGETS", "value": strings.Join(targets, ",")},
		{"name": "KUBEPHOS_INTERVAL_SECONDS", "value": strconv.Itoa(input.IntervalSeconds)},
	}
	// Bounds left out are not passed: the autoscaler keeps its own.
	if input.MinReplicas != 0 {
		variables = append(variables, map[string]string{"name": "KUBEPHOS_MIN_REPLICAS", "value": strconv.Itoa(input.MinReplicas)})
	}
	if input.MaxReplicas != 0 {
		variables = append(variables, map[string]string{"name": "KUBEPHOS_MAX_REPLICAS", "value": strconv.Itoa(input.MaxReplicas)})
	}
	return append(variables,
		map[string]string{"name": "KUBEPHOS_PROMETHEUS_URL", "value": prometheusURL},
		map[string]string{"name": "HOME", "value": "/tmp"},
	)
}

// parameterVariables turns the parameters, a JSON object of names and plain values, into
// environment variables in name order. Names starting with KUBEPHOS_, and HOME, are
// reserved for the contract.
func parameterVariables(raw string) ([]map[string]string, error) {
	if strings.TrimSpace(raw) == "" {
		raw = "{}"
	}
	var values map[string]json.RawMessage
	if len(raw) > 131072 || json.Unmarshal([]byte(raw), &values) != nil || values == nil {
		return nil, errors.New("autoscaler parameters must be a JSON object up to 128 KiB")
	}
	if len(values) > 200 {
		return nil, errors.New("autoscaler parameters may hold up to 200 values")
	}
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)
	variables := make([]map[string]string, 0, len(names))
	for _, name := range names {
		if !autoscalersource.ValidParameterName(name) {
			return nil, fmt.Errorf("parameter %q must be a variable name of letters, digits and underscores, not starting with KUBEPHOS_", name)
		}
		value, err := plainValue(values[name])
		if err != nil {
			return nil, fmt.Errorf("parameter %s: %w", name, err)
		}
		variables = append(variables, map[string]string{"name": name, "value": value})
	}
	return variables, nil
}

// Environment returns the configured parameters over the defaults, as the environment
// variables the autoscaler gets.
func Environment(defaults, configured string) (map[string]string, error) {
	merged, err := mergeParameters(defaults, configured)
	if err != nil {
		return nil, err
	}
	variables, err := parameterVariables(merged)
	if err != nil {
		return nil, err
	}
	environment := make(map[string]string, len(variables))
	for _, variable := range variables {
		environment[variable["name"]] = variable["value"]
	}
	return environment, nil
}

// mergeParameters returns the configured parameters over the defaults of a built image.
func mergeParameters(defaults, configured string) (string, error) {
	merged := map[string]json.RawMessage{}
	for _, raw := range []string{defaults, configured} {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		var values map[string]json.RawMessage
		if json.Unmarshal([]byte(raw), &values) != nil {
			return "", errors.New("autoscaler parameters must be a JSON object")
		}
		for name, value := range values {
			merged[name] = value
		}
	}
	raw, err := json.Marshal(merged)
	return string(raw), err
}

// plainValue returns a string as it is, and a number or a boolean as written.
func plainValue(raw json.RawMessage) (string, error) {
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return "", errors.New("the value is not valid JSON")
	}
	switch typed := value.(type) {
	case string:
		return typed, nil
	case float64, bool:
		return strings.TrimSpace(string(raw)), nil
	default:
		return "", errors.New("the value must be a string, a number or a boolean")
	}
}
