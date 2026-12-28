package otlp

import (
	"strings"

	"github.com/openshift/cluster-logging-operator/internal/generator/vector/api/transforms"
	"github.com/openshift/cluster-logging-operator/internal/generator/vector/api/types"
	otlpv1 "github.com/openshift/cluster-logging-operator/internal/generator/vector/filter/openshift/otlp/v1"
	"github.com/openshift/cluster-logging-operator/internal/generator/vector/helpers"
)

// VRL for OTLP transforms by route
const (
	BaseResourceAttributes = `
# Create base resource attributes
resource.attributes = []
resource.attributes = append(resource.attributes,
  [
    {"key": "openshift.cluster.uid", "value": {"stringValue": .openshift.cluster_id}},
    {"key": "openshift.log.source", "value": {"stringValue": .log_source}},
    {"key": "openshift.log.type", "value": {"stringValue": .log_type}},
    {"key": "k8s.node.name", "value": {"stringValue": .hostname}}
  ]
)
if exists(.openshift.labels) {for_each(object!(.openshift.labels)) -> |key,value| {
    resource.attributes = append(resource.attributes,
        [{"key": "openshift.label." + key, "value": {"stringValue": value}}]
    )
}}
`
	ContainerResourceAttributes = `
resource.attributes = append( resource.attributes,
  [
    {"key": "k8s.pod.name", "value": {"stringValue": .kubernetes.pod_name}},
	{"key": "k8s.pod.uid", "value": {"stringValue": .kubernetes.pod_id}},
    {"key": "k8s.container.name", "value": {"stringValue": .kubernetes.container_name}},
    {"key": "k8s.namespace.name", "value": {"stringValue": .kubernetes.namespace_name}}
  ]
)
# Use original (non-dedotted) labels to preserve keys containing dots and slashes
if exists(._internal.kubernetes.labels) {for_each(object!(._internal.kubernetes.labels)) -> |key,value| {
    resource.attributes = append(resource.attributes,
        [{"key": "k8s.pod.label." + key, "value": {"stringValue": value}}]
    )
}}
`
	LogRecord = `
# Create logRecord object
r = {"attributes": []}
r.timeUnixNano = to_string(to_unix_timestamp(parse_timestamp!(.@timestamp, format:"%+"), unit:"nanoseconds"))
r.observedTimeUnixNano = to_string(to_unix_timestamp(now(), unit:"nanoseconds"))
`
	LogRecordSeverity = `
r.severityText = .level
`
	BodyFromMessage = `
# Create body from original message or structured
value = .message
if (value == null) { value = encode_json(.structured) }
r.body = {"stringValue": string!(value)}
`
	BodyFromInternal = `
# Create body from internal message
r.body = {"stringValue": to_string!(get!(.,["_internal","message"]))}
`

	LogRecordTraceContext = `
	
# Set trace context fields if any
if exists(._internal.trace_id) {
  r.traceId = ._internal.trace_id
}
if exists(._internal.span_id) {
  r.spanId = ._internal.span_id
}
if exists(._internal.trace_flags) {
  r.flags = ._internal.trace_flags
}

`

	OVNLogAttributes = `
# Fill up OVN logRecord object
if exists(.level) { r.severityText = .level } 
ovnTokens = split(to_string!(get!(.,["_internal","message"])),"|")
if 0 < length(ovnTokens) { r.attributes = push(r.attributes, {"key": "log.sequence", "value": {"stringValue": ovnTokens[1] }})}
if 1 < length(ovnTokens) { r.attributes = push(r.attributes, {"key": "k8s.ovn.component", "value": {"stringValue": ovnTokens[2] }})}
`
	HostLogAttributes = `
# Fill up auditd logRecord object
if exists(.level) { r.severityText = .level } 
kv = parse_key_value!(to_string!(get!(.,["_internal","message"])))
if exists(kv.type) {
  r.attributes = push(r.attributes, {"key": "auditd.type", "value": {"stringValue": kv.type }})
}
if exists(kv.msg) {
  msg_str = ""
  if is_array(kv.msg) {
    msg_str = kv.msg[0] 
  } else {
    msg_str = kv.msg 
  }
  trimmed = slice!(msg_str, find!(msg_str, "(") + 1, -2)
  parts = split!(trimmed, ":")
  r.attributes = push(r.attributes, {"key": "log.sequence", "value": {"stringValue": parts[1] }})
}
`

	AuditAPILogAttributes = `
# Keep the audited object's namespace on each record, not on the API server resource.
audit_event, audit_event_err = parse_json(r.body.stringValue)
if audit_event_err != null {
  log("Omitting audit namespace metadata: audit body is not valid JSON", level: "warn", rate_limit_secs: 60)
} else if exists(audit_event.objectRef.namespace) {
  audit_namespace, audit_namespace_err = string(audit_event.objectRef.namespace)
  if audit_namespace_err == null && match(audit_namespace, r'^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$') {
    r.attributes = push(r.attributes, {"key": "objectRef.namespace", "value": {"stringValue": audit_namespace}})
  } else {
    log("Omitting invalid audit objectRef.namespace metadata", level: "warn", rate_limit_secs: 60)
  }
}
`

	LogAttributes          = ``
	ContainerLogAttributes = `
r.attributes = append(r.attributes,
  [
	{"key": "log.iostream", "value": {"stringValue": .kubernetes.container_iostream}},
	{"key": "level", "value": {"stringValue": .level}}
  ]
)
`
	NodeResourceAttributes = `
resource.attributes = append(resource.attributes,
  [
	{"key": "process.command_line", "value": {"stringValue": .systemd.t.CMDLINE}},
	{"key": "process.executable.name", "value": {"stringValue": .systemd.t.COMM}},
	{"key": "process.executable.path", "value": {"stringValue": .systemd.t.EXE}},
	{"key": "process.pid", "value": {"stringValue": .systemd.t.PID}},
	{"key": "service.name", "value": {"stringValue": .systemd.t.SYSTEMD_UNIT}}
  ]
)
`
	NodeLogAttributes = `
r.attributes = append(r.attributes, [{"key": "level", "value": {"stringValue": .level}}])
`
	FinalGrouping = `
# Openshift object for grouping (dropped before sending)
o = {
    "log_type": .log_type,
    "log_source": .log_source,
    "hostname": .hostname,
    "cluster_id": .openshift.cluster_id
}
. = {
  "openshift": o,
  "resource": resource,
  "logRecords": r
}
`
	FinalGroupingContainers = `
# Openshift and kubernetes objects for grouping containers (dropped before sending)
o = {
    "log_type": .log_type,
    "log_source": .log_source,
    "cluster_id": .openshift.cluster_id
}
.kubernetes = {
    "namespace_name": .kubernetes.namespace_name,
    "pod_name": .kubernetes.pod_name,
    "container_name": .kubernetes.container_name
}
. = {
  "openshift": o,
  "kubernetes": .kubernetes,
  "resource": resource,
  "logRecords": r
}
`
	// The Minimum Viable Product (MVP) labels
	BackwardCompatBaseResourceAttributes = `
# Append backward compatibility attributes
resource.attributes = append( resource.attributes,
	[
      {"key": "log_type", "value": {"stringValue": .log_type}},
      {"key": "log_source", "value": {"stringValue": .log_source}},
      {"key": "openshift.cluster_id", "value": {"stringValue": .openshift.cluster_id}},
      {"key": "kubernetes.host", "value": {"stringValue": .hostname}}
    ]
)
`
	BackwardCompatContainerResourceAttributes = `
# Append backward compatibility attributes for container logs
resource.attributes = append( resource.attributes,
	[{"key": "kubernetes.pod_name", "value": {"stringValue": .kubernetes.pod_name}},
	{"key": "kubernetes.container_name", "value": {"stringValue": .kubernetes.container_name}},
	{"key": "kubernetes.namespace_name", "value": {"stringValue": .kubernetes.namespace_name}}]
)
`
)

func containerLogsVRL() string {
	return strings.Join(helpers.TrimSpaces([]string{
		BaseResourceAttributes,
		ContainerResourceAttributes,
		BackwardCompatBaseResourceAttributes,
		BackwardCompatContainerResourceAttributes,
		LogRecord,
		LogRecordSeverity,
		BodyFromMessage,
		LogRecordTraceContext,
		LogAttributes,
		ContainerLogAttributes,
		FinalGroupingContainers,
	}), "\n")
}

func nodeLogsVRL() string {
	return strings.Join(helpers.TrimSpaces([]string{
		BaseResourceAttributes,
		BackwardCompatBaseResourceAttributes,
		NodeResourceAttributes,
		LogRecord,
		LogRecordSeverity,
		BodyFromMessage,
		LogRecordTraceContext,
		LogAttributes,
		NodeLogAttributes,
		FinalGrouping,
	}), "\n")
}

func auditHostLogsVRL() string {
	return strings.Join(helpers.TrimSpaces([]string{
		BaseResourceAttributes,
		BackwardCompatBaseResourceAttributes,
		LogRecord,
		BodyFromInternal,
		LogRecordTraceContext,
		LogAttributes,
		HostLogAttributes,
		FinalGrouping,
	}), "\n")
}

func auditAPILogsVRL() string {
	return strings.Join(helpers.TrimSpaces([]string{
		BaseResourceAttributes,
		BackwardCompatBaseResourceAttributes,
		LogRecord,
		BodyFromInternal,
		LogRecordTraceContext,
		LogAttributes,
		AuditAPILogAttributes,
		FinalGrouping,
	}), "\n")
}

func auditOVNLogsVRL() string {
	return strings.Join(helpers.TrimSpaces([]string{
		BaseResourceAttributes,
		BackwardCompatBaseResourceAttributes,
		LogRecord,
		BodyFromInternal,
		LogRecordTraceContext,
		LogAttributes,
		OVNLogAttributes,
		FinalGrouping,
	}), "\n")
}

func TransformContainer(inputs []string) types.Transform {
	return transforms.NewRemap(containerLogsVRL(), inputs...)
}

func TransformJournal(inputs []string) types.Transform {
	return transforms.NewRemap(nodeLogsVRL(), inputs...)
}

func TransformAuditHost(inputs []string) types.Transform {
	return transforms.NewRemap(auditHostLogsVRL(), inputs...)
}

func TransformAuditKube(inputs []string) types.Transform {
	return transforms.NewRemap(auditAPILogsVRL(), inputs...)
}

func TransformAuditOpenshift(inputs []string) types.Transform {
	return transforms.NewRemap(auditAPILogsVRL(), inputs...)
}

func TransformAuditOvn(inputs []string) types.Transform {
	return transforms.NewRemap(auditOVNLogsVRL(), inputs...)
}

// FormatResourceLog Drops everything except resource.attributes and scopeLogs.logRecords
func FormatResourceLog(inputs []string) types.Transform {
	return transforms.NewRemap(`
. = {
      "resource": {
         "attributes": .resource.attributes,
      },
      "scopeLogs": [
        {"logRecords": .logRecords}
      ]
    }
`, inputs...)
}

// TransformTraceContext extracts trace context from log messages
func TransformTraceContext(inputs []string) types.Transform {
	return transforms.NewRemap(strings.TrimSpace(otlpv1.AddLogRecordTraceContexts), inputs...)
}
