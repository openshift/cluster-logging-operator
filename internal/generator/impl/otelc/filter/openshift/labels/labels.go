// Package labels generates the processor carrying the static openshift
// labels of the forwarder's openshift labels filter, the counterpart of the
// vector implementation's labels remap transform
package labels

import (
	"sort"

	"github.com/openshift/cluster-logging-operator/internal/generator/helpers"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/processors"
)

// New creates the resource processor carrying the labels as
// openshift.label.<key> resource attributes, named after the filter so
// distinct filters of the same type produce distinct processors, or nil when
// the filter declares no labels
func New(filterName string, labels map[string]string) *processors.Resource {
	if len(labels) == 0 {
		return nil
	}

	resource := processors.NewResource(helpers.MakeID(filterName))
	keys := make([]string, 0, len(labels))
	for key := range labels {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		resource.SetAttribute("openshift.label."+key, labels[key])
	}
	return resource
}
