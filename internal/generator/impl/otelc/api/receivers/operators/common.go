package operators

// TimestampConfig defines how to parse timestamps
type TimestampConfig struct {
	ParseFrom  string `yaml:"parse_from"`            // Field containing the timestamp
	Layout     string `yaml:"layout,omitempty"`      // strptime layout
	LayoutType string `yaml:"layout_type,omitempty"` // "strptime", "gotime", "epoch"
	Location   string `yaml:"location,omitempty"`    // Timezone location (e.g., "UTC")
}

// SeverityConfig defines how to parse log severity/level
type SeverityConfig struct {
	ParseFrom string            `yaml:"parse_from"`        // Field containing severity
	Mapping   map[string]string `yaml:"mapping,omitempty"` // Map values to standard severities
}

// RouteEntry defines a routing rule
type RouteEntry struct {
	Output string `yaml:"output"` // Operator ID to route to
	Expr   string `yaml:"expr"`   // Boolean expression for routing
}

// Data model resource attribute names, keyed to
// https://github.com/rhobs/observability-data-model/blob/main/cluster-logging.md.
// Use with ResourceAttribute to build the stanza field expressions
const (
	AttrK8sNamespaceName = "k8s.namespace.name"
	AttrK8sPodName       = "k8s.pod.name"
	AttrK8sPodUID        = "k8s.pod.uid"
	AttrK8sContainerName = "k8s.container.name"
	AttrK8sNodeName      = "k8s.node.name"

	// AttrK8sPodLabelFmt prefixes a pod label key: k8s.pod.label.<key>
	AttrK8sPodLabelFmt = "k8s.pod.label."

	// MetadataFrom identifies the Kubernetes object a field extract reads
	MetadataFromPod        = "pod"
	AttrOpenshiftClusterID = "openshift.cluster_id"

	AttrOpenshiftClusterUID = "openshift.cluster.uid"
	AttrOpenshiftLogSource  = "openshift.log.source"
	AttrOpenshiftLogType    = "openshift.log.type"

	// Deprecated ViaQ compatibility attribute names
	AttrLogType             = "log_type"
	AttrLogSource           = "log_source"
	AttrKubernetesNamespace = "kubernetes.namespace_name"
	AttrKubernetesPodName   = "kubernetes.pod_name"
	AttrKubernetesContainer = "kubernetes.container_name"
	AttrKubernetesHost      = "kubernetes.host"
)
