package container

import (
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/processors"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/receivers/operators"
)

// NewK8sAttributesProcessor creates the k8sattributes processor that enriches
// container records with pod labels as k8s.pod.label.<key> resource
// attributes. Records are associated to their pod via the resource attributes
// the CRI-O input operators extract from the log file path.
func NewK8sAttributesProcessor() *processors.K8sAttributes {
	k8sattrs := processors.NewK8sAttributes("")
	k8sattrs.Extract = &processors.ExtractConfig{
		// the metadata names are also the pod association sources: the
		// processor only associates through names it extracts
		Metadata: []string{
			operators.AttrK8sNamespaceName,
			operators.AttrK8sPodName,
			operators.AttrK8sPodUID,
		},
		Labels: []processors.FieldExtract{
			{
				// every pod label, named after the data model:
				// k8s.pod.label.<label key>. The tag name is a regex back
				// reference expanded by the processor at runtime; the dollar
				// sign is doubled because the collector's config loader
				// otherwise treats $... as an environment variable reference
				TagName:  operators.AttrK8sPodLabelFmt + "$$1",
				KeyRegex: "(.*)",
				From:     operators.MetadataFromPod,
			},
		},
	}
	k8sattrs.PodAssociation = []processors.Association{
		{
			Sources: []processors.AssociationSource{{From: processors.AssociationFromResourceAttribute, Name: operators.AttrK8sPodUID}},
		},
		{
			Sources: []processors.AssociationSource{
				{From: processors.AssociationFromResourceAttribute, Name: operators.AttrK8sPodName},
				{From: processors.AssociationFromResourceAttribute, Name: operators.AttrK8sNamespaceName},
			},
		},
	}
	return k8sattrs
}
