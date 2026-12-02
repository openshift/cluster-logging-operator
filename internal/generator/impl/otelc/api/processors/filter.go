package processors

import (
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/types"
)

// FilterProcessor is the filter processor. It drops the log records matching its
// OTTL conditions; records not matching any condition pass through
// unchanged. It is used to split a stream by log type: each per-tenant
// pipeline drops the records of the other log types.
// See: https://github.com/open-telemetry/opentelemetry-collector-contrib/tree/main/processor/filterprocessor
type FilterProcessor struct {
	// id is the processor identifier in the format "type" or "type/name"
	// It is not serialized to YAML
	id string

	// ErrorMode determines how the processor reacts to errors evaluating the
	// conditions
	ErrorMode types.ErrorMode `yaml:"error_mode,omitempty"`

	// LogConditions are the OTTL condition groups applied to log records
	LogConditions []Condition `yaml:"log_conditions"`
}

// Condition is a group of OTTL conditions evaluated in the given context
type Condition struct {
	// Context is the OTTL context the conditions are parsed in
	Context types.OttlContext `yaml:"context"`

	// Conditions are OTTL boolean expressions; a record matching any of
	// them is dropped
	Conditions []string `yaml:"conditions"`
}

// NewFilter creates a new filter processor with the given name
func NewFilter(name string) *FilterProcessor {
	return &FilterProcessor{
		id: types.MakeComponentID(string(types.ProcessorTypeFilter), name),
	}
}

// ID returns the processor identifier in the format "type" or "type/name"
func (p *FilterProcessor) ID() string {
	return p.id
}

// ProcessorType extracts the processor type from the ID
func (p *FilterProcessor) ProcessorType() types.ProcessorType {
	componentType, _ := types.ParseComponentID(p.id)
	return types.ProcessorType(componentType)
}
