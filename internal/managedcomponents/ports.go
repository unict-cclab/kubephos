package managedcomponents

// NodePorts of the dashboards and APIs of the managed components, on every node of the
// cluster. They sit in 30000-30085, the band of the default NodePort range that Kubernetes
// keeps for fixed ports: a Service that lets Kubernetes choose its port gets one above
// that band first, so it cannot take one of these before the component installs. The
// Cilium ports (Hubble 31235, cluster mesh 32379) are set when the cluster boots, before
// any other Service, and keep their values.
const (
	KialiPort          = 30001
	JaegerPort         = 30002
	HeadlampPort       = 30003
	GrafanaPort        = 30004
	PrometheusPort     = 30005
	ClusterLensPort    = 30006
	LokiPort           = 30007
	ChaosDashboardPort = 30008
)
