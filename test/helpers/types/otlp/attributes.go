package otlp

import (
	"sort"

	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/receivers/operators"
)

// The data model attribute names reference the constants of the otelc api
// operators package, the single source of truth shared with the config
// generation, so the tests cannot drift from what the generator emits
const (
	// (DEPRECATED) Common Resource attributes
	LogSource               = operators.AttrLogSource
	LogType                 = operators.AttrLogType
	KubernetesContainerName = operators.AttrKubernetesContainer
	KubernetesHost          = operators.AttrKubernetesHost
	KubernetesPodName       = operators.AttrKubernetesPodName
	KubernetesNamespaceName = operators.AttrKubernetesNamespace
	OpenshiftClusterID      = operators.AttrOpenshiftClusterID
	Level                   = "level"

	// Common Resource attributes
	OpenshiftClusterUID  = operators.AttrOpenshiftClusterUID
	OpenshiftLogSource   = operators.AttrOpenshiftLogSource
	OpenshiftLogType     = operators.AttrOpenshiftLogType
	OpenshiftLabelPrefix = "openshift.label."

	// Common to container, node(journal), auditd
	K8sNodeName = operators.AttrK8sNodeName

	// Container Resource Attributes
	K8sNamespaceName = operators.AttrK8sNamespaceName
	K8sContainerName = operators.AttrK8sContainerName
	K8sPodName       = operators.AttrK8sPodName
	K8sPodID         = operators.AttrK8sPodUID

	// Container LogRecord Resource Attributes
	LogIOStream = "log.iostream"

	// Container Resource Attribute for the container restart count
	K8sContainerRestartCount = "k8s.container.restart_count"

	// Journal Resource Attributes
	ProcessExeName     = "process.executable.name"
	ProcessExePath     = "process.executable.path"
	ProcessCommandLine = "process.command_line"
	ProcessPID         = "process.pid"
	ServiceName        = "service.name"

	// Journal LogRecord Attributes
	SystemdPrefix = "systemd."

	// Audit OVN LogRecord Attributes
	K8sOVNComponent = "k8s.ovn.component"

	// Auditd LogRecord Attributes
	AuditdType = "auditd.type"

	// Common LogRecord Attributes
	LogSequence = "log.sequence"
)

func (r Resource) Attribute(name string) AttributeValue {
	for _, a := range r.Attributes {
		if a.Key == name {
			return a.Value
		}
	}
	return AttributeValue{}
}

func (l LogRecord) Attribute(name string) AttributeValue {
	for _, a := range l.Attributes {
		if a.Key == name {
			return a.Value
		}
	}
	return AttributeValue{}
}

func CollectNames(attrs []Attribute) (names []string) {
	for _, a := range attrs {
		names = append(names, a.Key)
	}
	sort.Strings(names)
	return names
}
