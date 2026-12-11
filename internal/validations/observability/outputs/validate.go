package outputs

import (
	"fmt"
	"strings"

	"sort"

	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	internalcontext "github.com/openshift/cluster-logging-operator/internal/api/context"
	internalobs "github.com/openshift/cluster-logging-operator/internal/api/observability"
	collectorcommon "github.com/openshift/cluster-logging-operator/internal/collector/common"
	otelcoutput "github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/output"
	"github.com/openshift/cluster-logging-operator/internal/validations/observability/common"
)

func Validate(context internalcontext.ForwarderContext) {
	pipelines := internalobs.Pipelines(context.Forwarder.Spec.Pipelines)
	// configmap mount directory collisions of the otel collector, across
	// all outputs: attached to each implicated output's condition
	collisions := otelcConfigMapMountCollisions(context)

	for _, out := range context.Forwarder.Spec.Outputs {
		messages := []string{}
		messages = append(messages, collisions[out.Name]...)
		configs := internalobs.SecretReferencesAsValueReferences(out)
		if out.TLS != nil {
			messages = append(messages, validateURLAccordingToTLS(out)...)
			configs = append(configs, internalobs.ValueReferences(out.TLS.TLSSpec)...)
		}
		messages = append(messages, common.ValidateValueReference(configs, context.Secrets, context.ConfigMaps)...)
		messages = append(messages, validateOutputIsReferencedByPipelines(out, pipelines)...)
		messages = append(messages, validateOutputTemplates(out)...)
		messages = append(messages, validateOtelcSupportedOutputType(*context.Forwarder, out)...)
		// Validate by output type
		switch out.Type {
		case obs.OutputTypeCloudwatch, obs.OutputTypeS3:
			messages = append(messages, ValidateAwsAuth(out, context)...)
			if out.Type == obs.OutputTypeCloudwatch {
				messages = append(messages, validateCloudwatchMaxWrite(out)...)
			}
		case obs.OutputTypeGoogleCloudLogging:
			messages = append(messages, ValidateGCLAuth(out, context)...)
		case obs.OutputTypeHTTP:
			messages = append(messages, validateHttpContentTypeHeaders(out)...)
		case obs.OutputTypeElasticsearch:
			messages = append(messages, validateElasticsearchHeaders(out)...)
		case obs.OutputTypeAzureLogsIngestion:
			messages = append(messages, validateAzureLogsIngestionMaxWrite(out)...)
		}
		// Set condition
		if len(messages) > 0 {
			internalobs.SetCondition(&context.Forwarder.Status.OutputConditions,
				internalobs.NewConditionFromPrefix(obs.ConditionTypeValidOutputPrefix, out.Name, false, obs.ReasonValidationFailure, strings.Join(messages, ",")))
		} else {
			internalobs.SetCondition(&context.Forwarder.Status.OutputConditions,
				internalobs.NewConditionFromPrefix(obs.ConditionTypeValidOutputPrefix, out.Name, true, obs.ReasonValidationSuccess, fmt.Sprintf("output %q is valid", out.Name)))
		}
	}
}

// validateOutputTemplates rejects user-supplied template fields that would allow TOML literal
// multiline injection. These fields are rendered into a VRL remap whose source is serialized as
// a single literal multiline TOML string, so an embedded terminator would break out and inject
// arbitrary TOML into the collector configuration. This is the admission-time counterpart to the
// structural guard in internal/utils/toml. See LOG-9752.
func validateOutputTemplates(output obs.OutputSpec) (results []string) {
	add := func(fieldName, value string) {
		if msg := common.ValidateTOMLLiteralSafe(fieldName, value); msg != "" {
			results = append(results, msg)
		}
	}
	if output.Cloudwatch != nil {
		add("cloudwatch.groupName", output.Cloudwatch.GroupName)
	}
	if output.Elasticsearch != nil {
		add("elasticsearch.index", output.Elasticsearch.Index)
	}
	if output.GoogleCloudLogging != nil {
		add("googleCloudLogging.logId", output.GoogleCloudLogging.LogId)
	}
	if output.Kafka != nil {
		add("kafka.topic", output.Kafka.Topic)
	}
	if output.Loki != nil {
		add("loki.tenantKey", output.Loki.TenantKey)
	}
	if output.S3 != nil {
		add("s3.keyPrefix", output.S3.KeyPrefix)
	}
	if output.Splunk != nil {
		add("splunk.index", output.Splunk.Index)
		add("splunk.source", output.Splunk.Source)
		add("splunk.sourceType", output.Splunk.SourceType)
		add("splunk.payloadKey", string(output.Splunk.PayloadKey))
		for i, f := range output.Splunk.IndexedFields {
			add(fmt.Sprintf("splunk.indexedFields[%d]", i), string(f))
		}
	}
	if output.Syslog != nil {
		add("syslog.facility", output.Syslog.Facility)
		add("syslog.severity", output.Syslog.Severity)
		add("syslog.appName", output.Syslog.AppName)
		add("syslog.procId", output.Syslog.ProcId)
		add("syslog.msgId", output.Syslog.MsgId)
		add("syslog.payloadKey", output.Syslog.PayloadKey)
	}
	return results
}

// validateOtelcSupportedOutputType rejects the output types the otelc
// collector implementation cannot map to a collector exporter: the
// generator would silently omit the destination from the generated
// configuration, so the forwarder fails validation instead
func validateOtelcSupportedOutputType(forwarder obs.ClusterLogForwarder, output obs.OutputSpec) (results []string) {
	if !internalobs.IsOtelc(forwarder) {
		return results
	}
	if !otelcoutput.IsSupportedType(output.Type) {
		return append(results, fmt.Sprintf("output %q of type %q is not supported by the otel collector implementation: supported output types are %s and %s",
			output.Name, output.Type, obs.OutputTypeLokiStack, obs.OutputTypeOTLP))
	}
	return results
}

// otelcConfigMapMountCollisions returns, per output name, the messages for
// configmap references whose sanitized mount directories collide. The otelc
// collector mounts each output configmap at the OpenTelemetry operator's
// convention (see collectorcommon.OtelConfigMapVolumeName), where distinct configmap
// names can fold to the same directory: punctuation becomes dashes and
// names truncate at 63 characters. The naming convention cannot guarantee
// distinct directories, so colliding references are rejected here instead
func otelcConfigMapMountCollisions(context internalcontext.ForwarderContext) map[string][]string {
	results := map[string][]string{}
	if !internalobs.IsOtelc(*context.Forwarder) {
		return results
	}
	// every reference to a mount directory is retained rather than
	// overwritten, so a directory contested by three or more configmaps
	// reports all of them, not only the most recently seen ones
	type reference struct {
		output    string
		configMap string
	}
	directories := map[string][]reference{}
	for _, out := range context.Forwarder.Spec.Outputs {
		for _, ref := range configMapReferences(out) {
			directory := collectorcommon.OtelConfigMapVolumeName(ref.ConfigMapName)
			directories[directory] = append(directories[directory], reference{output: out.Name, configMap: ref.ConfigMapName})
		}
	}

	// the message accounting for every conflicting reference is attached to
	// every output mounting the contested directory. The directories are
	// processed in sorted order, so an output colliding in several
	// directories carries its messages in a stable order across reconciles
	// and its status condition does not flap on map iteration randomness
	contested := make([]string, 0, len(directories))
	for directory, references := range directories {
		distinctConfigMaps := map[string]bool{}
		for _, ref := range references {
			distinctConfigMaps[ref.configMap] = true
		}
		if len(distinctConfigMaps) > 1 {
			contested = append(contested, directory)
		}
	}
	sort.Strings(contested)
	for _, directory := range contested {
		references := directories[directory]
		conflicting := make([]string, 0, len(references))
		for _, ref := range references {
			conflicting = append(conflicting, fmt.Sprintf("%q (output %q)", ref.configMap, ref.output))
		}
		message := fmt.Sprintf("the configmaps %s all mount to the directory %q of the otel collector, which derives its name from the configmap name it sanitizes: these distinct names fold to the same directory, and the collector cannot mount them all at",
			strings.Join(conflicting, ", "), directory)
		reportedOutputs := map[string]bool{}
		for _, ref := range references {
			if reportedOutputs[ref.output] {
				continue
			}
			reportedOutputs[ref.output] = true
			results[ref.output] = append(results[ref.output], message)
		}
	}
	return results
}

// configMapReferences returns the configmap value references an output
// carries, e.g. its TLS trust stores
func configMapReferences(out obs.OutputSpec) (results []*obs.ValueReference) {
	if out.TLS == nil {
		return results
	}
	for _, ref := range internalobs.ValueReferences(out.TLS.TLSSpec) {
		if ref != nil && ref.ConfigMapName != "" {
			results = append(results, ref)
		}
	}
	return results
}

func validateOutputIsReferencedByPipelines(output obs.OutputSpec, pipelines internalobs.Pipelines) (results []string) {
	if !pipelines.ReferenceOutput(output) {
		return append(results, "not referenced by any pipeline")
	}
	return results
}
