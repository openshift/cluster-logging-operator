package container

import (
	"fmt"

	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	"github.com/openshift/cluster-logging-operator/internal/generator/helpers"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/receivers/operators"
)

// Operator IDs for the container pipeline, composed with the shared ID
// utility. The operators chain through these IDs, so they are declared once
// here to keep the ID and Output references in sync
var (
	idParseContainer          = helpers.MakeID("parse", "container")
	idRemoveLogtag            = helpers.MakeID("remove", "logtag")
	idCopyNamespaceCompat     = helpers.MakeID("copy", "namespace", "compat")
	idCopyPodNameCompat       = helpers.MakeID("copy", "pod", "name", "compat")
	idCopyContainerNameCompat = helpers.MakeID("copy", "container", "name", "compat")
	idAddNodeName             = helpers.MakeID("add", "node", "name")
	idAddClusterUID           = helpers.MakeID("add", "cluster", "uid")
	idAddLogSource            = helpers.MakeID("add", "log", "source")
	idAddLogTypeInfra         = helpers.MakeID("add", "log", "type", "infra")
	idAddLogTypeApp           = helpers.MakeID("add", "log", "type", "app")
	idCopyLogTypeCompat       = helpers.MakeID("copy", "log", "type", "compat")
	idAddLogSourceCompat      = helpers.MakeID("add", "log", "source", "compat")
	idAddClusterIDCompat      = helpers.MakeID("add", "cluster", "id", "compat")
	idExtractLevelQuoted      = helpers.MakeID("extract", "level", "quoted")
	idExtractLevelUnquoted    = helpers.MakeID("extract", "level", "unquoted")
	idDefaultLevel            = helpers.MakeID("default", "level")
	idParseSeverity           = helpers.MakeID("parse", "severity")
)

// The level token extraction mirrors vector's first level-detection attempt
// (logfmt-style level=, severity=, lvl= tokens) over vector's severity
// vocabulary. The quoted and unquoted variants are separate operators
// because stanza's RE2 regexes cannot backreference the opening quote to
// require the closing one, and the unquoted form needs a word boundary so
// prefixes like "debugger" are declined
const (
	levelTokenQuoted   = `(?i)\b(?:level|severity|lvl)="(?P<level>emerg(?:ency)?|alert|crit(?:ical)?|err(?:or)?|fatal|severe|warn(?:ing)?|notice|info(?:rmational)?|debug|trace)"`
	levelTokenUnquoted = `(?i)\b(?:level|severity|lvl)=(?P<level>emerg(?:ency)?|alert|crit(?:ical)?|err(?:or)?|fatal|severe|warn(?:ing)?|notice|info(?:rmational)?|debug|trace)\b`
)

// infraNamespaceExpr matches the infrastructure namespaces of the
// receivers' include contract (container.InfraNamespaces: default,
// openshift*, kube*), from which every container record's log type is
// derived like the vector implementation derives it from the namespace. A
// namespace beginning with openshift or kube is infrastructure with or
// without a hyphenated suffix: this matches the collection globs, unlike
// vector's runtime VRL which requires the hyphenated form and would label
// such records application while its own infrastructure input still
// collects them. The expression uses expr's hasPrefix builtin and plain
// equality: the stanza expression environment provides no regex function
// (expr-lang has none, and the stanza port registers none), so a match()
// call errors at runtime, the operator is skipped, and the application
// fallback would wrongly tag infrastructure records
const infraNamespaceExpr = `hasPrefix(resource["k8s.namespace.name"], "openshift") || hasPrefix(resource["k8s.namespace.name"], "kube") || resource["k8s.namespace.name"] == "default"`

// NewOperators creates the operator pipeline for parsing CRI-O container logs
// and mapping them to the attributes defined in:
// https://github.com/rhobs/observability-data-model/blob/main/cluster-logging.md
//
// The container parser does the heavy lifting: it parses the CRI-O line format
// (timestamp, stream, logtag, body), recombines partial (P/F tag) lines, sets
// log.iostream, and derives the k8s.* resource attributes from the log file
// path. The remaining operators add the node and cluster identity, the log
// source, the namespace-derived log type, and the deprecated ViaQ
// compatibility attributes.
func NewOperators(clusterUID, nodeName, logSource string) []operators.Operator {
	return []operators.Operator{
		// Parse the CRI-O line format and derive the k8s.* resource
		// attributes (namespace, pod name and uid, container name and
		// restart count) from the log file path. Requires the receiver's
		// include_file_path to be set
		{
			Type:   operators.OperatorTypeContainer,
			ID:     idParseContainer,
			Output: idExtractLevelQuoted,
			Config: map[string]interface{}{
				operators.ConfigKeyFormat:              "crio",
				operators.ConfigKeyAddMetadataFromPath: true,
			},
		},

		// Severity evaluation: extract the level token from the body, then
		// parse it into the record's severity. The extracted field doubles
		// as the deprecated ViaQ level attribute
		{
			Type:   operators.OperatorTypeRegexParser,
			ID:     idExtractLevelQuoted,
			Output: idExtractLevelUnquoted,
			Config: map[string]interface{}{
				operators.ConfigKeyParseFrom: "body",
				operators.ConfigKeyRegex:     levelTokenQuoted,
				// unmatched messages are the common case: continue quietly
				operators.ConfigKeyOnError: "send_quiet",
			},
		},
		{
			Type:   operators.OperatorTypeRegexParser,
			ID:     idExtractLevelUnquoted,
			Output: idDefaultLevel,
			Config: map[string]interface{}{
				operators.ConfigKeyParseFrom: "body",
				operators.ConfigKeyRegex:     levelTokenUnquoted,
				// only try the unquoted form when the quoted one declined
				operators.ConfigKeyIf:      "attributes.level == nil",
				operators.ConfigKeyOnError: "send_quiet",
			},
		},
		{
			Type:   operators.OperatorTypeAdd,
			ID:     idDefaultLevel,
			Output: idParseSeverity,
			Config: map[string]interface{}{
				operators.ConfigKeyField: "attributes.level",
				operators.ConfigKeyValue: "default",
				operators.ConfigKeyIf:    "attributes.level == nil",
			},
		},
		{
			Type:   operators.OperatorTypeSeverityParser,
			ID:     idParseSeverity,
			Output: idRemoveLogtag,
			Config: map[string]interface{}{
				operators.ConfigKeyParseFrom: "attributes.level",
				// keep the field as the deprecated level attribute
				operators.ConfigKeyDropField: false,
				// severityText keeps the original token; severityNumber maps
				// to the OTel band. Vector's vocabulary beyond the default
				// preset (emerg/emergency, alert, crit/critical, severe,
				// notice, informational) maps into the nearest OTel band
				operators.ConfigKeyMapping: map[string]interface{}{
					"fatal": []interface{}{"emerg", "emergency", "alert"},
					"error": []interface{}{"crit", "critical", "severe"},
					"info":  []interface{}{"notice", "informational"},
				},
			},
		},

		// The logtag is a CRI-O transport detail, not part of the data model
		{
			Type:   operators.OperatorTypeRemove,
			ID:     idRemoveLogtag,
			Output: idCopyNamespaceCompat,
			Config: map[string]interface{}{
				operators.ConfigKeyField: "attributes.logtag",
			},
		},

		// Copy the per-record kubernetes identity to its deprecated ViaQ
		// name for consumer compatibility, mirroring the k8s.* attributes
		{
			Type:   operators.OperatorTypeCopy,
			ID:     idCopyNamespaceCompat,
			Output: idCopyPodNameCompat,
			Config: map[string]interface{}{
				operators.ConfigKeyFrom: operators.ResourceAttribute(operators.AttrK8sNamespaceName),
				operators.ConfigKeyTo:   operators.ResourceAttribute(operators.AttrKubernetesNamespace),
			},
		},
		{
			Type:   operators.OperatorTypeCopy,
			ID:     idCopyPodNameCompat,
			Output: idCopyContainerNameCompat,
			Config: map[string]interface{}{
				operators.ConfigKeyFrom: operators.ResourceAttribute(operators.AttrK8sPodName),
				operators.ConfigKeyTo:   operators.ResourceAttribute(operators.AttrKubernetesPodName),
			},
		},
		{
			Type:   operators.OperatorTypeCopy,
			ID:     idCopyContainerNameCompat,
			Output: idAddNodeName,
			Config: map[string]interface{}{
				operators.ConfigKeyFrom: operators.ResourceAttribute(operators.AttrK8sContainerName),
				operators.ConfigKeyTo:   operators.ResourceAttribute(operators.AttrKubernetesContainer),
			},
		},

		{
			Type: operators.OperatorTypeAdd,
			ID:   idAddNodeName,
			Config: map[string]interface{}{
				operators.ConfigKeyField: operators.ResourceAttribute(operators.AttrK8sNodeName),
				operators.ConfigKeyValue: nodeName,
			},
		},
		{
			Type:   operators.OperatorTypeAdd,
			ID:     idAddClusterUID,
			Output: idAddLogSource,
			Config: map[string]interface{}{
				operators.ConfigKeyField: operators.ResourceAttribute(operators.AttrOpenshiftClusterUID),
				operators.ConfigKeyValue: clusterUID,
			},
		},
		{
			Type:   operators.OperatorTypeAdd,
			ID:     idAddLogSource,
			Output: idAddLogTypeInfra,
			Config: map[string]interface{}{
				operators.ConfigKeyField: operators.ResourceAttribute(operators.AttrOpenshiftLogSource),
				operators.ConfigKeyValue: logSource,
			},
		},
		// The log type is derived from each record's namespace, like the
		// vector implementation: an infrastructure namespace labels the
		// record infrastructure, an ordinary namespace application,
		// regardless of the input that collected it. The routing connector
		// uses the derived type to send the record to its tenant
		{
			Type:   operators.OperatorTypeAdd,
			ID:     idAddLogTypeInfra,
			Output: idAddLogTypeApp,
			Config: map[string]interface{}{
				operators.ConfigKeyField: operators.ResourceAttribute(operators.AttrOpenshiftLogType),
				operators.ConfigKeyValue: string(obs.InputTypeInfrastructure),
				operators.ConfigKeyIf:    infraNamespaceExpr,
			},
		},
		{
			Type:   operators.OperatorTypeAdd,
			ID:     idAddLogTypeApp,
			Output: idCopyLogTypeCompat,
			Config: map[string]interface{}{
				operators.ConfigKeyField: operators.ResourceAttribute(operators.AttrOpenshiftLogType),
				operators.ConfigKeyValue: string(obs.InputTypeApplication),
				// only when the infrastructure branch above declined
				operators.ConfigKeyIf: fmt.Sprintf(`%s == nil`, operators.ResourceAttribute(operators.AttrOpenshiftLogType)),
			},
		},
		// Deprecated ViaQ compatibility attributes, mirroring their
		// non-deprecated data model counterparts. Consumers (including the
		// lokistack queries) still rely on these names; emit them until they
		// are deliberately dropped
		{
			Type:   operators.OperatorTypeCopy,
			ID:     idCopyLogTypeCompat,
			Output: idAddLogSourceCompat,
			Config: map[string]interface{}{
				operators.ConfigKeyFrom: operators.ResourceAttribute(operators.AttrOpenshiftLogType),
				operators.ConfigKeyTo:   operators.ResourceAttribute(operators.AttrLogType),
			},
		},
		{
			Type:   operators.OperatorTypeAdd,
			ID:     idAddLogSourceCompat,
			Output: idAddClusterIDCompat,
			Config: map[string]interface{}{
				operators.ConfigKeyField: operators.ResourceAttribute(operators.AttrLogSource),
				operators.ConfigKeyValue: logSource,
			},
		},
		{
			Type: operators.OperatorTypeAdd,
			ID:   idAddClusterIDCompat,
			Config: map[string]interface{}{
				operators.ConfigKeyField: operators.ResourceAttribute(operators.AttrOpenshiftClusterID),
				operators.ConfigKeyValue: clusterUID,
			},
		},
	}
}
