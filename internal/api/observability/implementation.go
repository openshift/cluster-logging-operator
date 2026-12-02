package observability

import (
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
)

// CollectorImplementation returns the collector implementation the forwarder
// requests via spec.collector.type, defaulting to vector
func CollectorImplementation(forwarder obs.ClusterLogForwarder) obs.CollectorType {
	if forwarder.Spec.Collector != nil && forwarder.Spec.Collector.Type == obs.CollectorTypeOtel {
		return obs.CollectorTypeOtel
	}
	return obs.CollectorTypeVector
}

// IsOtelc returns true when the forwarder deploys the OpenTelemetry Collector
func IsOtelc(forwarder obs.ClusterLogForwarder) bool {
	return CollectorImplementation(forwarder) == obs.CollectorTypeOtel
}
