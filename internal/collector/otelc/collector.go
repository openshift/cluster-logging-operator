package otelc

import (
	"fmt"

	otelv1beta1 "github.com/open-telemetry/opentelemetry-operator/apis/v1beta1"
	configv1 "github.com/openshift/api/config/v1"
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	internalobs "github.com/openshift/cluster-logging-operator/internal/api/observability"
	"github.com/openshift/cluster-logging-operator/internal/constants"
	"github.com/openshift/cluster-logging-operator/internal/runtime"
	otelruntime "github.com/openshift/cluster-logging-operator/internal/runtime/opentelemetry"
	"github.com/openshift/cluster-logging-operator/internal/utils"
	"github.com/openshift/cluster-logging-operator/internal/utils/yaml"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// PodSpecFactory is the subset of the collector factory
// (internal/collector) the otelc implementation derives its custom resource
// from: the collector factory wires this package's visitors when the
// forwarder selects the otel collector, so it cannot be imported here
// directly without a dependency cycle, and this interface decouples the two
type PodSpecFactory interface {
	// NewPodSpec returns the collector pod spec the fields of the
	// OpenTelemetryCollector custom resource are derived from
	NewPodSpec(trustedCABundle *corev1.ConfigMap, spec obs.ClusterLogForwarderSpec, clusterID string, tlsProfileSpec configv1.TLSProfileSpec, namespace string) *corev1.PodSpec

	// MaxUnavailable returns the resolved maxUnavailable rollout setting:
	// spec.collector.maxUnavailable, the annotation fallback, or the
	// documented default
	MaxUnavailable() intstr.IntOrString

	// ConfigMapHash returns the content hash of the output configmaps
	// mounted by the collector
	ConfigMapHash() string
}

// NewOpenTelemetryCollector returns the OpenTelemetryCollector custom
// resource the OpenTelemetry operator deploys the otelc collector workload
// from. The custom resource's pod-level fields (node selector, tolerations,
// affinity, volumes, service account, termination grace period, priority
// class) and container-level fields (env, volume mounts, resources,
// security context) are derived from the pod spec the collector factory
// generates, so the workload the OpenTelemetry operator deploys matches the
// workload this operator would deploy itself. The image is deliberately not
// set: the OpenTelemetry operator deploys the image it is configured with.
// The collector configuration is carried as the structured spec.config the
// operator distributes to the workload. In daemonset mode the resolved
// maxUnavailable rollout setting is carried into the daemonset update
// strategy, like the daemonsets this operator deploys itself, and the
// content hash of the mounted output configmaps rides in the pod template
// annotations, so the otel operator rolls the workload when their content
// changes
func NewOpenTelemetryCollector(f PodSpecFactory, forwarder obs.ClusterLogForwarder, name, config, clusterID string, trustedCABundle *corev1.ConfigMap, tlsProfileSpec configv1.TLSProfileSpec, ownerRef metav1.OwnerReference) (*otelv1beta1.OpenTelemetryCollector, error) {

	mode := otelv1beta1.ModeDaemonSet
	if internalobs.DeployAsDeployment(forwarder) {
		mode = otelv1beta1.ModeDeployment
	}

	// the generated config is a YAML string; the CR carries it as the
	// structured collector configuration
	var collectorConfig otelv1beta1.Config
	if err := yaml.Unmarshal([]byte(config), &collectorConfig); err != nil {
		return nil, fmt.Errorf("unable to unmarshal the generated otelc config: %w", err)
	}

	podSpec := f.NewPodSpec(trustedCABundle, forwarder.Spec, clusterID, tlsProfileSpec, forwarder.Namespace)

	return otelruntime.NewOpenTelemetryCollector(forwarder.Namespace, name, runtime.Initialize, func(otelcol *otelv1beta1.OpenTelemetryCollector) {
		runtime.SetCommonLabels(otelcol, constants.ComponentNameOtelc, forwarder.Name, constants.CollectorName)
		utils.AddOwnerRefToObject(otelcol, ownerRef)
		otelcol.Spec = collectorSpec(mode, collectorConfig, podSpec)
		if mode == otelv1beta1.ModeDaemonSet {
			// the resolved maxUnavailable rollout setting, not expressible
			// in a pod spec, maps to the otel operator's daemonset update
			// strategy
			maxUnavailable := f.MaxUnavailable()
			otelcol.Spec.DaemonSetUpdateStrategy = appsv1.DaemonSetUpdateStrategy{
				RollingUpdate: &appsv1.RollingUpdateDaemonSet{
					MaxUnavailable: &maxUnavailable,
				},
			}
		}
		// roll the workload when the mounted output configmap content
		// changes, mirroring the annotation on the daemonsets this operator
		// deploys itself. The trusted CA bundle hash keeps riding in the
		// container environment, as before
		otelcol.Spec.PodAnnotations = map[string]string{
			constants.AnnotationConfigMapHash: f.ConfigMapHash(),
		}
	}), nil
}

// collectorSpec maps the generated collector pod spec onto the fields the
// OpenTelemetryCollector custom resource expresses: the fields the otel
// operator's CR cannot carry (the pod spec as a whole, and the main
// container it manages) are projected onto their CR counterparts. The
// implementation specific changes are already applied by the factory's
// visitors, so the pod spec maps as generated
func collectorSpec(mode otelv1beta1.Mode, config otelv1beta1.Config, podSpec *corev1.PodSpec) otelv1beta1.OpenTelemetryCollectorSpec {
	spec := otelv1beta1.OpenTelemetryCollectorSpec{
		Mode:   mode,
		Config: config,
		OpenTelemetryCommonFields: otelv1beta1.OpenTelemetryCommonFields{
			// the pod-level fields of the generated pod spec
			NodeSelector:                  podSpec.NodeSelector,
			Tolerations:                   podSpec.Tolerations,
			Affinity:                      podSpec.Affinity,
			Volumes:                       podSpec.Volumes,
			ServiceAccount:                podSpec.ServiceAccountName,
			TerminationGracePeriodSeconds: podSpec.TerminationGracePeriodSeconds,
			PriorityClassName:             podSpec.PriorityClassName,
			// mirror the vector collector's pod context: the node log
			// directories (e.g. /var/log/pods) are root-owned and mode 0750,
			// so the collector runs as root and the otel operator's default
			// non-root pod context must be overridden for the runAsUser to
			// be admitted
			PodSecurityContext: &corev1.PodSecurityContext{
				RunAsNonRoot: utils.GetPtr(false),
			},
		},
	}

	if len(podSpec.Containers) == 1 {
		// the collector container carries the container-level fields. The
		// image is deliberately never set: the OpenTelemetry operator deploys
		// the image it is configured with (its --collector-image flag), which
		// is the collector release the operator was tested against, keeping
		// the operand version owned by the operator rather than this operator
		collector := podSpec.Containers[0]
		fields := &spec.OpenTelemetryCommonFields
		fields.ImagePullPolicy = collector.ImagePullPolicy
		fields.Resources = collector.Resources
		fields.Env = collector.Env
		fields.VolumeMounts = collector.VolumeMounts
		fields.SecurityContext = collector.SecurityContext.DeepCopy()
		if fields.SecurityContext != nil && fields.SecurityContext.RunAsUser == nil {
			// the node log directories are root:root 0750: run as root like
			// the vector collector
			fields.SecurityContext.RunAsUser = utils.GetPtr[int64](0)
		}
	}
	return spec
}
