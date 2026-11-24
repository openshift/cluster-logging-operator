// Package adapters is a compatibility alias for
// internal/generator/forwarder/adapters, where these types moved when the
// otelc generator began sharing them. The vector packages keep importing
// this path to minimize their churn; new code should import the forwarder
// package directly.
package adapters

import (
	"github.com/openshift/cluster-logging-operator/internal/generator/forwarder/adapters"
)

type (
	Input              = adapters.Input
	Output             = adapters.Output
	Pipeline           = adapters.Pipeline
	InternalFilterSpec = adapters.InternalFilterSpec
	PipelineFilter     = adapters.PipelineFilter
)

var (
	NewInput          = adapters.NewInput
	NewOutput         = adapters.NewOutput
	NewPipeline       = adapters.NewPipeline
	NewPipelineFilter = adapters.NewPipelineFilter
	AddSystemFilters  = adapters.AddSystemFilters
)
