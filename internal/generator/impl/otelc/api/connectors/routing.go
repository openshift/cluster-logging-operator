package connectors

import (
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/types"
)

// Routing is the routing connector. It routes the records of the pipeline
// exporting to it to the pipelines listed in its routing table: a record is
// sent to every table entry whose condition matches it. Records matching no
// entry are routed to the default pipelines, or dropped when there are none.
// See: https://github.com/open-telemetry/opentelemetry-collector-contrib/tree/main/connector/routingconnector
type Routing struct {
	// id is the connector identifier in the format "type" or "type/name"
	// It is not serialized to YAML
	id string

	// ErrorMode determines how the connector reacts to errors evaluating the
	// conditions
	ErrorMode types.ErrorMode `yaml:"error_mode,omitempty"`

	// DefaultPipelines are the pipelines records matching no routing table
	// entry are routed to; records are dropped when it is empty
	DefaultPipelines []string `yaml:"default_pipelines,omitempty"`

	// Table is the routing table
	Table []RoutingTableItem `yaml:"table"`
}

// RoutingTableItem is one route of the routing table
type RoutingTableItem struct {
	// Context is the OTTL context the condition is parsed in
	Context types.OttlContext `yaml:"context,omitempty"`

	// Condition is the OTTL boolean expression selecting the records of the
	// route; mutually exclusive with Statement
	Condition string `yaml:"condition,omitempty"`

	// Statement is an OTTL statement making the routing decision; mutually
	// exclusive with Condition
	Statement string `yaml:"statement,omitempty"`

	// Pipelines are the IDs of the pipelines the matching records are
	// routed to
	Pipelines []string `yaml:"pipelines"`
}

// NewRouting creates a new routing connector with the given name
func NewRouting(name string) *Routing {
	return &Routing{
		id: types.MakeComponentID(string(types.ConnectorTypeRouting), name),
	}
}

// ID returns the connector identifier in the format "type" or "type/name"
func (c *Routing) ID() string {
	return c.id
}

// ConnectorType extracts the connector type from the ID
func (c *Routing) ConnectorType() types.ConnectorType {
	componentType, _ := types.ParseComponentID(c.id)
	return types.ConnectorType(componentType)
}
