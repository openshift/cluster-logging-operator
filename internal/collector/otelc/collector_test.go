package otelc_test

import (
	"os"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	otelv1beta1 "github.com/open-telemetry/opentelemetry-operator/apis/v1beta1"
	configv1 "github.com/openshift/api/config/v1"
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	"github.com/openshift/cluster-logging-operator/internal/collector"
	"github.com/openshift/cluster-logging-operator/internal/collector/common"
	"github.com/openshift/cluster-logging-operator/internal/collector/otelc"
	"github.com/openshift/cluster-logging-operator/internal/constants"
	"github.com/openshift/cluster-logging-operator/internal/factory"
	"github.com/openshift/cluster-logging-operator/internal/utils"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	. "github.com/openshift/cluster-logging-operator/test/matchers"
)

func TestSuite(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Otelc Collector Suite")
}

const (
	testNamespace = "test-ns"

	// the image is mocked for the factory's own daemonset path; the custom
	// resource must not carry it even when the factory resolved one,
	// deferring to the image the OpenTelemetry operator is configured with
	testOtelcImage = "quay.io/test/otelcol:test"
)

const testConfig = `
receivers:
  filelog:
    include:
      - /var/log/pods/*/*/*.log
exporters:
  debug: {}
service:
  pipelines:
    logs:
      receivers: [filelog]
      exporters: [debug]
`

func newTestForwarder() obs.ClusterLogForwarder {
	return obs.ClusterLogForwarder{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: testNamespace,
			Name:      "test",
		},
		Spec: obs.ClusterLogForwarderSpec{
			Inputs: []obs.InputSpec{
				{Name: "app-input", Type: obs.InputTypeApplication},
			},
		},
	}
}

func newTestFactory(collectorType obs.CollectorType, isDaemonset bool, forwarder obs.ClusterLogForwarder) *collector.Factory {
	resNames := &factory.ForwarderResourceNames{
		CommonName:     "collector-test",
		ConfigMap:      "collector-test",
		ServiceAccount: "logcollector",
		ForwarderName:  forwarder.Name,
		SecretMetrics:  "collector-metrics",
	}
	return collector.New(
		"testhash",
		"test-cluster-id",
		&obs.CollectorSpec{Type: collectorType},
		nil,
		nil,
		forwarder.Spec,
		resNames,
		isDaemonset,
		nil,
	)
}

func newOpenTelemetryCollector(f *collector.Factory, forwarder obs.ClusterLogForwarder) (*otelv1beta1.OpenTelemetryCollector, error) {
	return otelc.NewOpenTelemetryCollector(f, forwarder, "collector-test", testConfig, "test-cluster-id", nil, configv1.TLSProfileSpec{}, utils.AsOwner(&forwarder))
}

var _ = BeforeSuite(func() {
	Expect(os.Setenv(constants.OtelcImageEnvVar, testOtelcImage)).To(BeNil())
})

var _ = AfterSuite(func() {
	Expect(os.Unsetenv(constants.OtelcImageEnvVar)).To(BeNil())
})

var _ = Describe("NewOpenTelemetryCollector", func() {

	It("maps the generated pod spec onto the custom resource", func() {
		forwarder := newTestForwarder()
		f := newTestFactory(obs.CollectorTypeOtel, true, forwarder)

		otelcol, err := newOpenTelemetryCollector(f, forwarder)
		Expect(err).ToNot(HaveOccurred())

		Expect(otelcol.Namespace).To(Equal(testNamespace))
		Expect(otelcol.Name).To(Equal("collector-test"))
		Expect(otelcol.Spec.Mode).To(Equal(otelv1beta1.ModeDaemonSet))

		// the content hash of the mounted output configmaps rides in the pod
		// template annotations, rolling the workload on content change
		Expect(otelcol.Spec.PodAnnotations).To(HaveKeyWithValue(constants.AnnotationConfigMapHash, Not(BeEmpty())))

		// the resolved maxUnavailable rollout setting (the default here)
		// carries into the otel operator's daemonset update strategy
		Expect(otelcol.Spec.DaemonSetUpdateStrategy.RollingUpdate).ToNot(BeNil())
		Expect(otelcol.Spec.DaemonSetUpdateStrategy.RollingUpdate.MaxUnavailable).ToNot(BeNil())
		Expect(otelcol.Spec.DaemonSetUpdateStrategy.RollingUpdate.MaxUnavailable.String()).To(Equal("100%"))

		fields := otelcol.Spec.OpenTelemetryCommonFields
		Expect(fields.ServiceAccount).To(Equal("logcollector"))
		Expect(fields.PriorityClassName).To(Equal("system-node-critical"))
		Expect(fields.TerminationGracePeriodSeconds).ToNot(BeNil())
		Expect(*fields.TerminationGracePeriodSeconds).To(Equal(int64(10)))

		// the daemonset collector reads the node log directories: it must run
		// as root with the spc_t type, overriding the otel operator's
		// non-root default
		Expect(fields.SecurityContext).ToNot(BeNil())
		Expect(fields.SecurityContext.RunAsUser).ToNot(BeNil())
		Expect(*fields.SecurityContext.RunAsUser).To(Equal(int64(0)))
		Expect(fields.SecurityContext.SELinuxOptions).ToNot(BeNil())
		Expect(fields.SecurityContext.SELinuxOptions.Type).To(Equal("spc_t"))
		Expect(fields.PodSecurityContext).ToNot(BeNil())
		Expect(fields.PodSecurityContext.RunAsNonRoot).ToNot(BeNil())
		Expect(*fields.PodSecurityContext.RunAsNonRoot).To(BeFalse())

		// the node log source volumes of the generated pod spec carry over
		// to the custom resource
		Expect(fields.Volumes).To(IncludeVolume(corev1.Volume{
			Name:         common.SourcePodsName,
			VolumeSource: corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: common.SourcePodsPath}},
		}))

		Expect(fields.VolumeMounts).To(IncludeVolumeMount(corev1.VolumeMount{
			Name:      common.SourcePodsName,
			ReadOnly:  true,
			MountPath: common.SourcePodsPath,
		}))

		// the collector configuration is carried by the custom resource
		// itself: no config map volume or mount, and the metrics volume of
		// the CLO metrics stack is vector specific, added by the vector
		// visitors only
		volumeNames := []string{}
		for _, volume := range fields.Volumes {
			volumeNames = append(volumeNames, volume.Name)
		}
		Expect(volumeNames).ToNot(ContainElement(common.ConfigVolumeName))
		Expect(volumeNames).ToNot(ContainElement("metrics"))
		mountNames := []string{}
		for _, mount := range fields.VolumeMounts {
			mountNames = append(mountNames, mount.Name)
		}
		Expect(mountNames).ToNot(ContainElement(common.ConfigVolumeName))
		Expect(mountNames).ToNot(ContainElement("metrics"))
		envNames := []string{}
		for _, env := range fields.Env {
			envNames = append(envNames, env.Name)
		}
		Expect(envNames).ToNot(ContainElement("VECTOR_RAISE_FD_LIMIT"))

		// the visitor's node name env var carries over
		Expect(fields.Env).To(IncludeEnvVar(corev1.EnvVar{
			Name: common.OtelcEnvVarNodeName,
			ValueFrom: &corev1.EnvVarSource{
				FieldRef: &corev1.ObjectFieldSelector{APIVersion: "v1", FieldPath: "spec.nodeName"},
			},
		}))
	})

	It("carries the generated config as the structured collector configuration", func() {
		forwarder := newTestForwarder()
		f := newTestFactory(obs.CollectorTypeOtel, true, forwarder)

		otelcol, err := newOpenTelemetryCollector(f, forwarder)
		Expect(err).ToNot(HaveOccurred())
		Expect(otelcol.Spec.Config.Receivers.Object).To(HaveKey("filelog"))
	})

	It("does not set the image, deferring to the OpenTelemetry operator", func() {
		forwarder := newTestForwarder()
		f := newTestFactory(obs.CollectorTypeOtel, true, forwarder)

		otelcol, err := newOpenTelemetryCollector(f, forwarder)
		Expect(err).ToNot(HaveOccurred())
		// the factory resolved an image (the env var is set), yet the custom
		// resource must leave the image unset so the OpenTelemetry operator
		// deploys the image it is configured with
		Expect(otelcol.Spec.OpenTelemetryCommonFields.Image).To(BeEmpty())
	})

	It("deploys as a deployment when the forwarder spec requires it", func() {
		forwarder := newTestForwarder()
		forwarder.Annotations = map[string]string{
			constants.AnnotationEnableCollectorAsDeployment: "true",
		}
		forwarder.Spec.Inputs = []obs.InputSpec{
			{Name: "http-receiver", Type: obs.InputTypeReceiver},
		}
		f := newTestFactory(obs.CollectorTypeOtel, false, forwarder)

		otelcol, err := newOpenTelemetryCollector(f, forwarder)
		Expect(err).ToNot(HaveOccurred())
		Expect(otelcol.Spec.Mode).To(Equal(otelv1beta1.ModeDeployment))
		// the daemonset update strategy does not apply to a deployment
		Expect(otelcol.Spec.DaemonSetUpdateStrategy.RollingUpdate).To(BeNil())
	})
})

var _ = Describe("collector.New with the otel collector type", func() {

	It("produces an otel deployment", func() {
		forwarder := newTestForwarder()
		f := newTestFactory(obs.CollectorTypeOtel, true, forwarder)

		ds := f.NewDaemonSet(testNamespace, "collector-test", nil, configv1.TLSProfileSpec{})
		Expect(ds.Spec.Template.Spec.Containers).To(HaveLen(1))

		container := ds.Spec.Template.Spec.Containers[0]
		Expect(container.Image).To(Equal(testOtelcImage))

		// the otelc collector serves its own telemetry, not the vector
		// metrics port
		Expect(container.Ports).To(Equal([]corev1.ContainerPort{
			{
				Name:          constants.MetricsPortName,
				ContainerPort: otelc.TelemetryPort,
				Protocol:      corev1.ProtocolTCP,
			},
		}))

		Expect(container.Env).To(IncludeEnvVar(corev1.EnvVar{
			Name: common.OtelcEnvVarNodeName,
			ValueFrom: &corev1.EnvVarSource{
				FieldRef: &corev1.ObjectFieldSelector{APIVersion: "v1", FieldPath: "spec.nodeName"},
			},
		}))
	})
})
