//go:build otel

package otel

import (
	"fmt"
	"time"

	"golang.org/x/exp/maps"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	"github.com/openshift/cluster-logging-operator/internal/runtime"
	"github.com/openshift/cluster-logging-operator/internal/utils"
	"github.com/openshift/cluster-logging-operator/test/framework/functional"
	testfw "github.com/openshift/cluster-logging-operator/test/functional/impl"
	"github.com/openshift/cluster-logging-operator/test/helpers/types/otlp"
	obstestruntime "github.com/openshift/cluster-logging-operator/test/runtime/observability"
)

// Data model conformance for container logs written to an OTLP endpoint:
// https://github.com/rhobs/observability-data-model/blob/main/cluster-logging.md
//
// The table covers the container log sources of both input types: application
// and infrastructure container logs. The test asserts every attribute the
// data model (and the deprecated ViaQ compatibility set) requires is
// populated with the correct value — including the attributes the otelc
// pipeline does not support yet, which fail the test by design until
// implemented: severity evaluation (severityText, severityNumber and the
// level mirror) and the kubernetes.host compatibility attribute.
var _ = Describe("[Functional][Normalization][OTLP] container logs conform to the Red Hat observability data model", func() {

	const (
		timestamp     = "2023-08-28T12:59:28.573159188+00:00"
		timestampNano = "1693227568573159188"
	)

	var (
		framework *functional.CollectorFunctionalFramework
		// the message carries a level=warn token the pipeline is expected to
		// evaluate into the record's severity
		message = "level=warn normalize me to the observability data model"
	)

	var (
		openShiftLabels = map[string]string{"foo": "bar"}
	)

	AfterEach(func() {
		framework.Cleanup()
	})

	// containerLogSource describes one table entry: the input type carrying
	// the container log source, how to write a fake container log of that
	// source, how to read the forwarded records, and the log type and
	// namespace the data model expects on them
	type containerLogSource struct {
		inputType     obs.InputType
		writeLine     func(line string) error
		readRaw       func() ([]string, error)
		logType       string
		namespaceFunc func() string
	}

	DescribeTable("should populate the data model resource and log record attributes",
		func(source containerLogSource) {
			// the collector under test is selected by the build tag
			// (-tags vector or -tags otel); the receiver side is the otel
			// collector deployed by AddOTELCollector. Requires
			// RELATED_IMAGE_OTEL_COLLECTOR under the otel tag.
			framework = functional.NewCollectorFunctionalFrameworkUsingCollector(testfw.LogCollectionType)
			framework.MaxReadDuration = utils.GetPtr(time.Second * 45)

			obstestruntime.NewClusterLogForwarderBuilder(framework.Forwarder).
				FromInput(source.inputType).
				WithLabelsFilter(openShiftLabels).
				ToOtlpOutput()

			Expect(framework.DeployWithVisitor(func(b *runtime.PodBuilder) error {
				return framework.AddOTELCollector(b, string(obs.OutputTypeOTLP))
			})).To(BeNil())

			crioLine := functional.NewCRIOLogMessage(timestamp, message, false)
			Expect(source.writeLine(crioLine)).To(Succeed())

			raw, err := source.readRaw()
			Expect(err).To(BeNil(), "Expected no errors reading the logs")
			Expect(raw).ToNot(BeEmpty())

			logs, err := otlp.ParseLogs(raw[0])
			Expect(err).To(BeNil(), "Expected no errors parsing the logs")

			resourceLogs := logs.ResourceLogs
			Expect(resourceLogs).To(HaveLen(1), "Expected a single ResourceLog")
			resource := resourceLogs[0].Resource

			By("asserting the required container resource attributes of the data model")
			expResourceAttributes := map[string]string{
				// openshift.* common attributes
				otlp.OpenshiftClusterUID: "", // any non-empty value
				otlp.OpenshiftLogSource:  string(obs.InfrastructureSourceContainer),
				otlp.OpenshiftLogType:    source.logType,
				otlp.K8sNodeName:         "", // any non-empty value
				otlp.K8sNamespaceName:    source.namespaceFunc(),
				otlp.K8sContainerName:    "", // any non-empty value
				otlp.K8sPodName:          framework.Pod.Name,
				otlp.K8sPodID:            string(framework.Pod.UID),
			}
			attributeNames := otlp.CollectNames(resource.Attributes)
			for name := range expResourceAttributes {
				Expect(attributeNames).To(ContainElement(name), "Expected resource to carry the data model attribute %s", name)
			}
			for name, expected := range expResourceAttributes {
				value := resource.Attribute(name).String()
				Expect(value).ToNot(BeEmpty(), "Expected data model attribute %s to have a value", name)
				if expected != "" {
					Expect(value).To(BeEquivalentTo(expected), "Expected data model attribute %s to match", name)
				}
			}

			By("asserting kubernetes and openshift labels are forwarded as resource attributes")
			for key, value := range framework.Pod.Labels {
				Expect(resource.Attribute(fmt.Sprintf("k8s.pod.label.%s", key)).String()).To(BeEquivalentTo(value),
					"Expected the kubernetes pod label %s to be forwarded", key)
			}
			for key, value := range openShiftLabels {
				Expect(resource.Attribute(otlp.OpenshiftLabelPrefix+key).String()).To(BeEquivalentTo(value),
					"Expected the openshift label %s to be forwarded", key)
			}

			By("asserting the deprecated compatibility attributes are emitted")
			// these are expected by consumers (including the lokistack queries)
			// and the otelc pipeline emits them; their absence is a regression
			for _, name := range []string{
				otlp.LogSource,
				otlp.LogType,
				otlp.OpenshiftClusterID,
				otlp.KubernetesNamespaceName,
				otlp.KubernetesPodName,
				otlp.KubernetesContainerName,
			} {
				Expect(resource.Attribute(name).String()).ToNot(BeEmpty(),
					"Expected the deprecated compatibility attribute %s to be emitted", name)
			}

			By("asserting the currently unsupported expected attributes (fail until implemented)")
			// kubernetes.host is an expected deprecated compatibility attribute
			// the otelc pipeline does not emit yet: this assertion fails until
			// the pipeline sets it (mirroring k8s.node.name)
			Expect(resource.Attribute(otlp.KubernetesHost).String()).ToNot(BeEmpty(),
				"Expected the deprecated kubernetes.host attribute to mirror k8s.node.name (currently unsupported)")

			By("asserting the resource carries no attributes outside the data model and its compatibility set")
			// The allowed set is the data model attributes, the forwarded pod and
			// openshift labels, and the deprecated ViaQ attributes. The otelc
			// collector must continue to emit the deprecated attributes for
			// compatibility until they are deliberately dropped; when that happens,
			// remove them from this allowlist so their reappearance fails the test.
			// Anything else appearing is a normalization bug.
			allowed := maps.Keys(expResourceAttributes)
			for key := range framework.Pod.Labels {
				allowed = append(allowed, fmt.Sprintf("k8s.pod.label.%s", key))
			}
			for key := range openShiftLabels {
				allowed = append(allowed, otlp.OpenshiftLabelPrefix+key)
			}
			allowed = append(allowed,
				// derived from the log file path by the container parser
				otlp.K8sContainerRestartCount,
				// deprecated compatibility attributes
				otlp.LogSource,
				otlp.LogType,
				otlp.KubernetesContainerName,
				otlp.KubernetesHost,
				otlp.KubernetesPodName,
				otlp.KubernetesNamespaceName,
				otlp.OpenshiftClusterID,
			)
			Expect(attributeNames).To(ConsistOf(allowed),
				"Expected the resource attributes to be exactly the data model, label, and compatibility attributes")

			By("asserting the log record fields of the data model")
			scopeLogs := resourceLogs[0].ScopeLogs
			Expect(scopeLogs).To(HaveLen(1), "Expected a single scopeLog")
			logRecords := scopeLogs[0].LogRecords
			Expect(logRecords).To(HaveLen(1), "Expected a single log record")
			logRecord := logRecords[0]

			Expect(logRecord.Body.StringValue).To(Equal(message), "Expect the log body to carry the message")
			Expect(logRecord.TimeUnixNano).To(Equal(timestampNano), "Expect the timestamp to be converted into unix nano")
			Expect(logRecord.ObservedTimeUnixNano).To(MatchRegexp("[0-9]+"),
				"Expect the observed timestamp to be a unix nano value")

			By("asserting severity evaluation")
			// the pipeline extracts the logfmt-style level token from the
			// message and parses it into the record's severity (LOG-10762);
			// the vector detection attempts beyond the logfmt tokens (klog
			// headers, grok-style templates, structured patterns,
			// first-keyword matching) remain documented gaps
			Expect(logRecord.SeverityText).To(Equal("warn"),
				"Expected the severity text to carry the level parsed from the message")
			// SeverityNumber is the OTel severity enum: the WARN band is 13-16
			Expect(logRecord.SeverityNumber).To(BeNumerically(">=", 13),
				"Expected the severity number to be in the WARN band")
			Expect(logRecord.SeverityNumber).To(BeNumerically("<=", 16),
				"Expected the severity number to be in the WARN band")

			// the deprecated level attribute mirrors SeverityText
			Expect(logRecord.Attribute(otlp.Level).String()).To(Equal("warn"),
				"Expected the deprecated level attribute to mirror the severity text")
			Expect(logRecord.Attribute(otlp.LogIOStream).String()).To(Equal("stdout"),
				"Expect the log record to carry the data model log.iostream attribute")

			By("asserting the log record carries no attributes outside the data model and its compatibility set")
			Expect(otlp.CollectNames(logRecord.Attributes)).To(ConsistOf(
				otlp.LogIOStream,
				otlp.Level, // deprecated compatibility attribute
			), "Expected the log record attributes to be exactly the data model and compatibility attributes")
		},

		Entry("application container logs", containerLogSource{
			inputType: obs.InputTypeApplication,
			writeLine: func(line string) error {
				return framework.WriteMessagesToNamespace(line, framework.Pod.Namespace, 1)
			},
			readRaw: func() ([]string, error) {
				return framework.ReadRawApplicationLogsFrom(string(obs.OutputTypeOTLP))
			},
			logType:       string(obs.InputTypeApplication),
			namespaceFunc: func() string { return framework.Pod.Namespace },
		}),

		Entry("infrastructure container logs", containerLogSource{
			inputType: obs.InputTypeInfrastructure,
			writeLine: func(line string) error {
				return framework.WriteMessagesToInfraContainerLog(line, 1)
			},
			readRaw: func() ([]string, error) {
				return framework.ReadInfrastructureLogsFrom(string(obs.OutputTypeOTLP))
			},
			logType: string(obs.InputTypeInfrastructure),
			// the fake infrastructure container log is written under the
			// openshift-fake-infra namespace path, which the infrastructure
			// receiver's include globs match
			namespaceFunc: func() string { return "openshift-fake-infra" },
		}),
	)
})
