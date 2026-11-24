package container

import (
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
	idAddLogType              = helpers.MakeID("add", "log", "type")
	idAddLogTypeCompat        = helpers.MakeID("add", "log", "type", "compat")
	idAddLogSourceCompat      = helpers.MakeID("add", "log", "source", "compat")
	idAddClusterIDCompat      = helpers.MakeID("add", "cluster", "id", "compat")
)

// NewOperators creates the operator pipeline for parsing CRI-O container logs
// and mapping them to the attributes defined in:
// https://github.com/rhobs/observability-data-model/blob/main/cluster-logging.md
//
// The container parser does the heavy lifting: it parses the CRI-O line format
// (timestamp, stream, logtag, body), recombines partial (P/F tag) lines, sets
// log.iostream, and derives the k8s.* resource attributes from the log file
// path. The remaining operators add the node and cluster identity, the
// log source and type, and the deprecated ViaQ compatibility attributes.
func NewOperators(clusterUID, nodeName, logSource, logType string) []operators.Operator {
	return []operators.Operator{
		// Parse the CRI-O line format and derive the k8s.* resource
		// attributes (namespace, pod name and uid, container name and
		// restart count) from the log file path. Requires the receiver's
		// include_file_path to be set
		{
			Type:   operators.OperatorTypeContainer,
			ID:     idParseContainer,
			Output: idRemoveLogtag,
			Config: map[string]interface{}{
				operators.ConfigKeyFormat:              "crio",
				operators.ConfigKeyAddMetadataFromPath: true,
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
			Output: idAddLogType,
			Config: map[string]interface{}{
				operators.ConfigKeyField: operators.ResourceAttribute(operators.AttrOpenshiftLogSource),
				operators.ConfigKeyValue: logSource,
			},
		},
		{
			Type:   operators.OperatorTypeAdd,
			ID:     idAddLogType,
			Output: idAddLogTypeCompat,
			Config: map[string]interface{}{
				operators.ConfigKeyField: operators.ResourceAttribute(operators.AttrOpenshiftLogType),
				operators.ConfigKeyValue: logType,
			},
		},
		// Deprecated ViaQ compatibility attributes, mirroring their
		// non-deprecated data model counterparts. Consumers (including the
		// lokistack queries) still rely on these names; emit them until they
		// are deliberately dropped
		{
			Type:   operators.OperatorTypeAdd,
			ID:     idAddLogTypeCompat,
			Output: idAddLogSourceCompat,
			Config: map[string]interface{}{
				operators.ConfigKeyField: operators.ResourceAttribute(operators.AttrLogType),
				operators.ConfigKeyValue: logType,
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
