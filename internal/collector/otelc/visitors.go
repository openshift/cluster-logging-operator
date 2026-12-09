package otelc

import (
	"strings"

	"github.com/openshift/cluster-logging-operator/internal/collector/common"
	"github.com/openshift/cluster-logging-operator/internal/constants"
	"github.com/openshift/cluster-logging-operator/internal/factory"
	"github.com/openshift/cluster-logging-operator/internal/runtime"
	corev1 "k8s.io/api/core/v1"
)

const (
	// TelemetryPort is the port the otelc collector serves its own telemetry
	// on, unlike the vector metrics port
	TelemetryPort = int32(8888)
)

// ContainerVisitor modifies the collector container with the otelc
// implementation specific changes: the collector serves its own telemetry on
// :8888, unlike the vector metrics port of the CLO metrics stack (which is
// not reconciled for the otelc collector)
func ContainerVisitor(collectorContainer *corev1.Container) {
	collectorContainer.Ports = []corev1.ContainerPort{
		{
			Name:          constants.MetricsPortName,
			ContainerPort: TelemetryPort,
			Protocol:      corev1.ProtocolTCP,
		},
	}
}

// CollectorVisitor customizes the collector pod for the otelc
// implementation: the node name env var the generated config expands, and
// remounting the output configmap volumes at the paths the generated
// configuration references. The collector configuration itself is not
// mounted from a config map: it is carried by the OpenTelemetryCollector
// custom resource, and the OpenTelemetry operator distributes it to the
// workload
func CollectorVisitor(collectorContainer *corev1.Container, podSpec *corev1.PodSpec, resNames *factory.ForwarderResourceNames, namespace, logLevel string) {
	// the generated config expands ${env:NODE_NAME}; OPENSHIFT_CLUSTER_ID is
	// already set by the factory
	collectorContainer.Env = append(collectorContainer.Env, corev1.EnvVar{
		Name: common.OtelcEnvVarNodeName,
		ValueFrom: &corev1.EnvVarSource{
			FieldRef: &corev1.ObjectFieldSelector{
				APIVersion: "v1",
				FieldPath:  "spec.nodeName",
			},
		},
	})

	// the generated otelc configuration references configmap entries at the
	// OpenTelemetry operator's mount convention (see
	// common.OtelConfigMapPath), unlike the vector configuration which reads
	// them from the CLO's configmap directory: remount the output configmap
	// volumes there, so the paths are correct wherever the pod spec is
	// deployed, whether as the OpenTelemetryCollector CR's volumes or a
	// directly deployed daemonset's. Secrets, the trusted CA bundle, and the
	// collector config volume keep their factory mounts
	configMapNames := map[string]string{}
	for _, volume := range podSpec.Volumes {
		if volume.VolumeSource.ConfigMap != nil {
			configMapNames[volume.Name] = volume.VolumeSource.ConfigMap.LocalObjectReference.Name
		}
	}
	for i, mount := range collectorContainer.VolumeMounts {
		configMapName, isConfigMapVolume := configMapNames[mount.Name]
		if !isConfigMapVolume || !strings.HasPrefix(mount.MountPath, constants.ConfigMapBaseDir) {
			continue
		}
		collectorContainer.VolumeMounts[i].MountPath = common.OtelConfigMapVolumePath(configMapName)
	}
}

// PodLogExcludeLabel is a no-op for the otelc implementation. The vector
// visitor labels the collector pod vector.dev/exclude so its own logs are
// not collected (a feedback loop through the forwarder); the filelog
// receiver has no label-based source exclusion to leverage, so the otelc
// input generation excludes the collector pod's log files by glob instead
// (see the otelc input factory's collectorPodExclusion)
func PodLogExcludeLabel(o runtime.Object) {
	// intentionally empty
}
