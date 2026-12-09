package container

import (
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	collectorcommon "github.com/openshift/cluster-logging-operator/internal/collector/common"
	"github.com/openshift/cluster-logging-operator/internal/constants"
	"github.com/openshift/cluster-logging-operator/internal/generator/forwarder/input/container"
	"github.com/openshift/cluster-logging-operator/internal/generator/helpers"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/receivers"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/receivers/operators"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// AllContainerLogsGlobs match every CRI-O container log file including
// rolled-over rotations:
// /var/log/pods/<namespace>_<pod>_<uid>/<container>/<restart>.log
// /var/log/pods/<namespace>_<pod>_<uid>/<container>/<restart>.log.1, .2, ...
var AllContainerLogsGlobs = []string{
	"/var/log/pods/*/*/*.log",
	"/var/log/pods/*/*/*.log.*",
}

// New generates a FileLog receiver for Kubernetes container logs based on an
// InputSpec, and the processors the container input requires: the
// k8sattributes processor enriching the container records with the pod
// labels from the Kubernetes API.
//
// The function handles:
// - Building include/exclude path globs based on the InputSpec
// - Configuring CRI-O log parsing operators
// - Setting max message size limits
//
// The application label selector is not applied: all container logs of the
// included namespaces are collected. This is a documented gap of the otelc
// implementation; see the application label selectors row of the feature's
// support matrix
func New(spec obs.InputSpec) (receiver *receivers.FileLog, inputProcessors api.Processors) {
	var includes, excludes []string
	var selector *metav1.LabelSelector
	var maxMsgSize int64

	// Build include/exclude paths based on input type
	switch spec.Type {
	case obs.InputTypeApplication:
		ib := helpers.NewContainerPathGlobBuilder()
		eb := helpers.NewContainerPathGlobBuilder()
		appIncludes := []string{}

		if spec.Application != nil {
			// Process includes
			if len(spec.Application.Includes) > 0 {
				for _, in := range spec.Application.Includes {
					ncs := helpers.NamespaceContainer{
						Namespace: in.Namespace,
						Container: in.Container,
					}
					ib.AddCombined(ncs)
					appIncludes = append(appIncludes, ncs.Namespace)
				}
			} else {
				ib.AddContainers("*")
			}

			// Remove default excluded infra namespaces if they are part of the includes
			excludesList := container.PruneInfraNS(appIncludes)
			for _, ns := range excludesList {
				ncs := helpers.NamespaceContainer{
					Namespace: ns,
				}
				eb.AddCombined(ncs)
			}

			// Process excludes
			if len(spec.Application.Excludes) > 0 {
				for _, ex := range spec.Application.Excludes {
					ncs := helpers.NamespaceContainer{
						Namespace: ex.Namespace,
						Container: ex.Container,
					}
					eb.AddCombined(ncs)
				}
			}

			selector = spec.Application.Selector

			// Get max message size. Value() keeps fractional quantities
			// like 1.5Ki usable: AsInt64 would decline the conversion and
			// silently fall to the default
			if spec.Application.Tuning != nil && spec.Application.Tuning.MaxMessageSize != nil {
				maxMsgSize = spec.Application.Tuning.MaxMessageSize.Value()
			}
		} else {
			// Default excludes for infra namespaces
			excludesList := container.PruneInfraNS(appIncludes)
			for _, ns := range excludesList {
				ncs := helpers.NamespaceContainer{
					Namespace: ns,
				}
				eb.AddCombined(ncs)
			}
		}

		eb.AddExtensions(container.ExcludeExtensions...)
		includes = ib.Build()
		excludes = eb.Build(container.InfraNamespaces...)
		// An empty include list means every container log: the vector
		// kubernetes_logs source treats empty includes as match-all, but the
		// filelog receiver matches nothing, so default the glob explicitly
		if len(includes) == 0 {
			includes = AllContainerLogsGlobs
		}

	case obs.InputTypeInfrastructure:
		// Infrastructure logs - include infra namespaces
		includes = helpers.NewContainerPathGlobBuilder().AddNamespaces(container.InfraNamespaces...).Build()
		excludes = container.LoggingExcludes

		// Get max message size if configured, fractional quantities
		// included
		if spec.Infrastructure != nil && spec.Infrastructure.Tuning != nil &&
			spec.Infrastructure.Tuning.Container != nil &&
			spec.Infrastructure.Tuning.Container.MaxMessageSize != nil {
			maxMsgSize = spec.Infrastructure.Tuning.Container.MaxMessageSize.Value()
		}
	}

	// Default max message size when not set: vector's max_merged_line_bytes
	// default (256Ki). Vector's MaxReadBytes is its line read budget, a
	// different constant with no otelc counterpart. Note the receiver's
	// max_log_size applies per line, before the container parser recombines
	// partial fragments: a merged event can exceed the cap, a documented
	// gap (vector's max_merged_line_bytes caps the merged entry)
	if maxMsgSize == 0 {
		maxMsgSize = constants.DefaultMaxMessageSize
	}

	// Create base receiver ID (format: input_<name>_container)
	base := helpers.MakeInputID(spec.Name, obs.InfrastructureSourceContainer.String())

	// Create FileLog receiver
	receiver = receivers.NewFileLog(base, includes...)
	receiver.Exclude = excludes
	receiver.StartAt = "end"
	receiver.IncludeFilePath = true
	// the include globs match CRI-O's rotated files: plain *.log.<n>
	// rotations and gzip-compressed *.log.<n>.gz archives. Auto-detect the
	// compression per file (gzip, by its RFC 1952 header) so the archives
	// are decompressed while plain files are read unchanged; the in-progress
	// *.tmp rotation files remain excluded
	receiver.Compression = "auto"

	// Set max log size (converted from bytes)
	maxLogSizeQuantity := resource.NewQuantity(maxMsgSize, resource.BinarySI)
	receiver.MaxLogSize, _ = maxLogSizeQuantity.AsInt64()

	// Add CRI-O parsing operators. The cluster UID and node name are resolved
	// by the collector at runtime from its environment, using the env var
	// names shared with the OpenTelemetryCollector CR creation
	receiver.Operators = NewOperators(
		operators.EnvRef(collectorcommon.OtelcEnvVarClusterUID),
		operators.EnvRef(collectorcommon.OtelcEnvVarNodeName),
		obs.InfrastructureSourceContainer.String(),
	)

	// TODO: Apply label selector filtering if needed
	// Note: OpenTelemetry Collector doesn't have built-in label selector support like vector
	// This would need to be handled at a higher level (e.g., via processor or different approach)
	_ = selector

	// enrich the container records with the pod labels from the Kubernetes
	// API; the CRI-O input operators above already set the association
	// attributes from the log file path
	k8sattrs := NewK8sAttributesProcessor()
	inputProcessors = api.Processors{}
	inputProcessors.Add(k8sattrs.ID(), k8sattrs)

	return receiver, inputProcessors
}
