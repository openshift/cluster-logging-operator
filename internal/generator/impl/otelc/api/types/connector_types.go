package types

type ConnectorType string

const (
	ConnectorTypeRouting ConnectorType = "routing"
)

// Connector is an OpenTelemetry Collector connector: it sits between two
// pipelines, acting as the exporter of one and the receiver of the other
type Connector interface {
	ID() string
	ConnectorType() ConnectorType
}
