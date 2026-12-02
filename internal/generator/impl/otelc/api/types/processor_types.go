package types

type ProcessorType string

const (
	ProcessorTypeFilter        ProcessorType = "filter"
	ProcessorTypeK8sAttributes ProcessorType = "k8s_attributes"
	ProcessorTypeResource      ProcessorType = "resource"
)

// Processor is an OpenTelemetry Collector processor for operating on signals
// inside the collector
type Processor interface {
	ID() string
	ProcessorType() ProcessorType
}
