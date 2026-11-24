package common

// The environment variables the otelc collector expands at runtime. They are
// shared by the OpenTelemetryCollector CR creation (which sets them on the
// collector container) and the otelc config generation (which references
// them in the receiver operators), so both sides agree on the names
const (
	// OtelcEnvVarNodeName is the node name, from the pod's spec.nodeName
	OtelcEnvVarNodeName = "NODE_NAME"

	// OtelcEnvVarClusterUID is the UID of the cluster the collector runs on
	OtelcEnvVarClusterUID = "OPENSHIFT_CLUSTER_ID"
)
