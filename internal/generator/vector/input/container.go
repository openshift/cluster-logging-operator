package input

import (
	"fmt"

	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	internalobs "github.com/openshift/cluster-logging-operator/internal/api/observability"
	"github.com/openshift/cluster-logging-operator/internal/constants"
	helpers2 "github.com/openshift/cluster-logging-operator/internal/generator/helpers"
	"github.com/openshift/cluster-logging-operator/internal/generator/vector/adapters"
	"github.com/openshift/cluster-logging-operator/internal/generator/vector/api"
	"github.com/openshift/cluster-logging-operator/internal/generator/vector/api/sources"
	"github.com/openshift/cluster-logging-operator/internal/generator/vector/api/types"
	"github.com/openshift/cluster-logging-operator/internal/generator/vector/helpers"
	"github.com/openshift/cluster-logging-operator/internal/utils/sets"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/set"
)

const (
	nsPodPathFmt       = "%s_%s-*/*/*"
	nsContainerPathFmt = "%s_*/%s/*"
)

var (
	//// TODO: Remove ES/Kibana from excludes
	loggingExcludes = helpers2.NewContainerPathGlobBuilder().
			AddOther(
			fmt.Sprintf(nsPodPathFmt, constants.OpenshiftNS, constants.LogfilesmetricexporterName),
			fmt.Sprintf(nsPodPathFmt, constants.OpenshiftNS, constants.ElasticsearchName),
			fmt.Sprintf(nsPodPathFmt, constants.OpenshiftNS, constants.KibanaName),
		).AddOther(
		fmt.Sprintf(nsContainerPathFmt, constants.OpenshiftNS, "loki*"),
		fmt.Sprintf(nsContainerPathFmt, constants.OpenshiftNS, "gateway"),
		fmt.Sprintf(nsContainerPathFmt, constants.OpenshiftNS, "opa"),
	).AddExtensions(excludeExtensions...).
		Build()
	// Rotated CRI-O files (*.gz, *.log.<timestamp>) must remain visible to the
	// source so the unread tail of a rotated file is not silently lost; only
	// kubelet's in-progress *.tmp rotation files are excluded.
	excludeExtensions = []string{"tmp"}
	infraNamespaces   = []string{"default", "openshift*", "kube*"}
)

// NewContainerSource generates the source and transforms to support this input and
// returns an identifier id, source, transforms, and sets the list of ids to use for downstream components.
func NewContainerSource(spec *adapters.Input, includes, excludes []string, logType obs.InputType, logSource interface{}) (id string, source types.Source, tfs api.Transforms) {
	tfs = api.Transforms{}
	base := helpers.MakeInputID(spec.Name, "container")
	var selector *metav1.LabelSelector
	maxMsgSize := int64(0)
	if spec.Application != nil {
		selector = spec.Application.Selector
		if spec.Application.Tuning != nil && spec.Application.Tuning.MaxMessageSize != nil {
			if size, ok := spec.Application.Tuning.MaxMessageSize.AsInt64(); ok {
				maxMsgSize = size
			}
		}
	}
	if spec.Infrastructure != nil {
		if (len(spec.Infrastructure.Sources) == 0 || set.New(spec.Infrastructure.Sources...).Has(obs.InfrastructureSourceContainer)) &&
			spec.Infrastructure.Tuning != nil && spec.Infrastructure.Tuning.Container != nil && spec.Infrastructure.Tuning.Container.MaxMessageSize != nil {
			if size, ok := spec.Infrastructure.Tuning.Container.MaxMessageSize.AsInt64(); ok {
				maxMsgSize = size
			}
		}
	}

	metaID := helpers.MakeID(base, "meta")
	source = sources.NewKubernetesLogs(func(kl *sources.KubernetesLogs) {
		kl.MaxReadBytes = 3145728
		kl.GlobMinimumCooldownMillis = 1000
		kl.AutoPartialMerge = true
		// Apply 126MB default if maxMessageSize not specified
		if maxMsgSize == 0 {
			maxMsgSize = 132120576 // 126MB
		}
		kl.MaxMergedLineBytes = uint64(maxMsgSize)
		// Always truncate oversized messages (never drop)
		kl.MaxMergedLineAction = "truncate"
		kl.IncludePathsGlobPatterns = includes
		kl.ExcludePathsGlobPatterns = excludes
		kl.ExtraLabelSelector = helpers2.LabelSelectorFrom(selector)
		kl.PodAnnotationFields = &sources.PodAnnotationFields{
			PodLabels:      "kubernetes.labels",
			PodNamespace:   "kubernetes.namespace_name",
			PodAnnotations: "kubernetes.annotations",
			PodUid:         "kubernetes.pod_id",
			PodNodeName:    "hostname",
		}
		kl.NamespaceAnnotationFields = &sources.NamespaceAnnotationFields{
			NamespaceUid: "kubernetes.namespace_id",
		}
		// Node labels are not part of the output data model (the VIAQ normalize
		// filter deletes them), so suppress capturing them at the source.
		// Capturing them only inflates memory usage proportional to the number
		// of labels on the node and can OOMKill the collector (LOG-10533).
		kl.NodeAnnotationFields = &sources.NodeAnnotationFields{
			NodeLabels: "",
		}
		kl.RotateWaitSecs = 5
		kl.UseApiServerCache = true
	})
	tfs.Add(metaID, NewInternalNormalization(logSource, logType, base))
	id = metaID

	//TODO: DETERMINE IF key field is correct and actually works
	if threshold, hasPolicy := internalobs.MaxRecordsPerSecond(spec.InputSpec); hasPolicy {
		throttleID := helpers.MakeID(base, "throttle")
		id = throttleID
		tfs.Add(throttleID, AddThrottleToInput(metaID, threshold))
	}
	spec.Ids = append(spec.Ids, id)
	return base, source, tfs
}

// pruneInfraNS returns a pruned infra namespace list depending on which infra namespaces were included
// since the exclusion list includes all infra namespaces by default
// Example:
// Include: ["openshift-logging"]
// Default Exclude: ["default", "openshift*", "kube*"]
// Final infra namespaces in Exclude: ["default", "kube*"]
func pruneInfraNS(includes []string) []string {
	foundInfraNamespaces := make(map[string]string)
	for _, ns := range includes {
		matches := internalobs.InfraNSRegex.FindStringSubmatch(ns)
		if matches != nil {
			for i, name := range internalobs.InfraNSRegex.SubexpNames() {
				if i != 0 && matches[i] != "" {
					foundInfraNamespaces[name] = matches[i]
				}
			}
		}
	}

	infraNSSet := sets.NewString(infraNamespaces...)
	// Remove infra namespace depending on the named capture group
	for k := range foundInfraNamespaces {
		switch k {
		case "default":
			infraNSSet.Remove("default")
		case "openshift":
			infraNSSet.Remove("openshift*")
		case "kube":
			infraNSSet.Remove("kube*")
		}
	}
	return infraNSSet.List()
}
