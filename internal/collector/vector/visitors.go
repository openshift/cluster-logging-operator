package vector

import (
	"github.com/openshift/cluster-logging-operator/internal/collector/common"
	"github.com/openshift/cluster-logging-operator/internal/constants"
	"github.com/openshift/cluster-logging-operator/internal/factory"
	"github.com/openshift/cluster-logging-operator/internal/runtime"
	"github.com/openshift/cluster-logging-operator/internal/utils"
	corev1 "k8s.io/api/core/v1"
)

const (
	// metricsVolumeName and metricsVolumePath hold the CLO metrics stack
	// secret mounted by the vector collector: the metrics service, secret
	// and monitors are reconciled for the vector collector only
	metricsVolumeName = "metrics"
	metricsVolumePath = "/etc/collector/metrics"
)

// ContainerVisitor modifies the collector container with the vector
// implementation specific changes: the metrics port and volume mount of the
// CLO metrics stack, and the env vars the generated vector configuration
// expands for its Kubernetes node and pod metadata and the file descriptor
// limit raise
func ContainerVisitor(collectorContainer *corev1.Container) {
	collectorContainer.Ports = []corev1.ContainerPort{
		{
			Name:          constants.MetricsPortName,
			ContainerPort: constants.MetricsPort,
			Protocol:      corev1.ProtocolTCP,
		},
	}

	collectorContainer.VolumeMounts = append(collectorContainer.VolumeMounts,
		corev1.VolumeMount{Name: metricsVolumeName, ReadOnly: true, MountPath: metricsVolumePath},
	)

	collectorContainer.Env = append(collectorContainer.Env,
		corev1.EnvVar{Name: "K8S_NODE_NAME", ValueFrom: &corev1.EnvVarSource{
			FieldRef: &corev1.ObjectFieldSelector{APIVersion: "v1", FieldPath: "spec.nodeName"},
		}},
		corev1.EnvVar{Name: "NODE_IPV4", ValueFrom: &corev1.EnvVarSource{
			FieldRef: &corev1.ObjectFieldSelector{APIVersion: "v1", FieldPath: "status.hostIP"},
		}},
		corev1.EnvVar{Name: "POD_IP", ValueFrom: &corev1.EnvVarSource{
			FieldRef: &corev1.ObjectFieldSelector{APIVersion: "v1", FieldPath: "status.podIP"},
		}},
		corev1.EnvVar{Name: "POD_IPS", ValueFrom: &corev1.EnvVarSource{
			FieldRef: &corev1.ObjectFieldSelector{APIVersion: "v1", FieldPath: "status.podIPs"},
		}},
		corev1.EnvVar{Name: "VECTOR_RAISE_FD_LIMIT", Value: "true"},
	)
}

func CollectorVisitor(collectorContainer *corev1.Container, podSpec *corev1.PodSpec, resNames *factory.ForwarderResourceNames, namespace, logLevel string) {
	collectorContainer.Env = append(collectorContainer.Env,
		corev1.EnvVar{Name: "VECTOR_LOG", Value: logLevel},
		corev1.EnvVar{Name: "KUBERNETES_SERVICE_HOST", Value: "kubernetes.default.svc"},
		corev1.EnvVar{
			Name: "VECTOR_SELF_NODE_NAME",
			ValueFrom: &corev1.EnvVarSource{
				FieldRef: &corev1.ObjectFieldSelector{
					APIVersion: "v1", FieldPath: "spec.nodeName",
				},
			},
		},
	)

	dataPath := GetDataPath(namespace, resNames.ForwarderName)
	collectorContainer.VolumeMounts = append(collectorContainer.VolumeMounts,
		corev1.VolumeMount{Name: common.ConfigVolumeName, ReadOnly: true, MountPath: vectorConfigPath},
		corev1.VolumeMount{Name: common.DataDir, ReadOnly: false, MountPath: dataPath},
		corev1.VolumeMount{Name: common.EntrypointVolumeName, ReadOnly: true, MountPath: entrypointValue, SubPath: RunVectorFile},
	)

	collectorContainer.Command = []string{"sh"}
	collectorContainer.Args = []string{entrypointValue}

	podSpec.Volumes = append(podSpec.Volumes,
		corev1.Volume{Name: common.ConfigVolumeName, VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: resNames.ConfigMap}}}},
		corev1.Volume{Name: common.DataDir, VolumeSource: corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: dataPath}}},
		corev1.Volume{Name: common.EntrypointVolumeName, VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: resNames.ConfigMap}}}},
		corev1.Volume{Name: metricsVolumeName, VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: resNames.SecretMetrics}}},
	)
}

// PodLogExcludeLabel by default, the kubernetes_logs source will skip logs from the Pods that have a vector.dev/exclude: "true" label.
func PodLogExcludeLabel(o runtime.Object) {
	utils.AddLabels(runtime.Meta(o), map[string]string{"vector.dev/exclude": "true"})
}
