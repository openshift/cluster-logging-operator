// Package filter generates the processors carrying the forwarder's filters
package filter

import (
	"fmt"

	log "github.com/ViaQ/logerr/v2/log/static"
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/types"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/filter/openshift/labels"
	"github.com/openshift/cluster-logging-operator/internal/utils/sets"
)

// Filters are the processors of the forwarder's declared filters, keyed by
// the filter name; a processor is applied only by the pipelines referencing
// the filter through their filterRefs
type Filters map[string]types.Processor

// New creates the processors of the declared filters that are referenced by
// at least one pipeline; each filter type contributes its processor, e.g.
// the openshift labels filter's resource processor. Filters no pipeline
// references contribute nothing: the collector instantiates a component
// only when a pipeline references it
func New(filterSpecs []obs.FilterSpec, pipelines []obs.PipelineSpec) Filters {
	referenced := sets.NewString()
	for _, p := range pipelines {
		referenced.Insert(p.FilterRefs...)
	}

	filters := Filters{}
	for _, f := range filterSpecs {
		if !referenced.Has(f.Name) {
			continue
		}
		switch f.Type {
		case obs.FilterTypeOpenshiftLabels:
			if resource := labels.New(f.Name, f.OpenshiftLabels); resource != nil {
				filters[f.Name] = resource
			}
		default:
			log.V(0).Error(fmt.Errorf("unknown filter type: %v", f.Type), "This should have been caught by declarative API validation")
		}
	}
	return filters
}
