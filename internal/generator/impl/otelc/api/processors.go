package api

import (
	"fmt"

	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/processors"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/types"
	"gopkg.in/yaml.v3"
)

// Processors is a set of processors by their id.
// In OpenTelemetry Collector configuration, processor IDs follow the pattern "type" or "type/name"
// where the type determines the processor implementation.
type Processors map[string]types.Processor

func (processorMap *Processors) Add(id string, processor types.Processor) {
	(*processorMap)[id] = processor
}

func (processorMap *Processors) Merge(processors Processors) {
	for _, p := range processors {
		(*processorMap)[p.ID()] = p
	}
}

func (processorMap *Processors) UnmarshalYAML(value *yaml.Node) error {
	if *processorMap == nil {
		*processorMap = make(Processors)
	}
	return unmarshalComponentMap(value, "processors", decodeProcessor, func(id string, processor types.Processor) {
		(*processorMap)[id] = processor
	})
}

// decodeProcessor decodes a YAML node into a specific processor type
// decodeProcessor decodes a YAML node into a specific processor type. The
// processor is constructed with its identity first, so the decoded
// processor's ID() and ProcessorType() stay valid and a Merge does not
// collapse it under an empty key
func decodeProcessor(processorType, processorID string, node *yaml.Node) (types.Processor, error) {
	_, name := types.ParseComponentID(processorID)
	switch types.ProcessorType(processorType) {
	case types.ProcessorTypeK8sAttributes:
		p := processors.NewK8sAttributes(name)
		if err := node.Decode(p); err != nil {
			return nil, fmt.Errorf("failed to unmarshal k8s_attributes processor %s: %w", processorID, err)
		}
		return p, nil
	case types.ProcessorTypeResource:
		p := processors.NewResource(name)
		if err := node.Decode(p); err != nil {
			return nil, fmt.Errorf("failed to unmarshal resource processor %s: %w", processorID, err)
		}
		return p, nil
	default:
		return nil, fmt.Errorf("unknown processor type %s for processor %s", processorType, processorID)
	}
}
