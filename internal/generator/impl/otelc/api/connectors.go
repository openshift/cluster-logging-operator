package api

import (
	"fmt"

	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/connectors"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/types"
	"gopkg.in/yaml.v3"
)

// Connectors is a set of connectors by their id.
// In OpenTelemetry Collector configuration, connector IDs follow the pattern "type" or "type/name"
// where the type determines the connector implementation.
type Connectors map[string]types.Connector

func (connectorMap *Connectors) Add(id string, connector types.Connector) {
	(*connectorMap)[id] = connector
}

func (connectorMap *Connectors) Merge(connectors Connectors) {
	for _, c := range connectors {
		(*connectorMap)[c.ID()] = c
	}
}

func (connectorMap *Connectors) UnmarshalYAML(value *yaml.Node) error {
	if *connectorMap == nil {
		*connectorMap = make(Connectors)
	}
	return unmarshalComponentMap(value, "connectors", decodeConnector, func(id string, connector types.Connector) {
		(*connectorMap)[id] = connector
	})
}

// decodeConnector decodes a YAML node into a specific connector type. The
// connector is constructed with its identity first, so the decoded
// connector's ID() and ConnectorType() stay valid and a Merge does not
// collapse it under an empty key
func decodeConnector(connectorType, connectorID string, node *yaml.Node) (types.Connector, error) {
	_, name := types.ParseComponentID(connectorID)
	switch types.ConnectorType(connectorType) {
	case types.ConnectorTypeRouting:
		c := connectors.NewRouting(name)
		if err := node.Decode(c); err != nil {
			return nil, fmt.Errorf("failed to unmarshal routing connector %s: %w", connectorID, err)
		}
		return c, nil
	default:
		return nil, fmt.Errorf("unknown connector type %s for connector %s", connectorType, connectorID)
	}
}
