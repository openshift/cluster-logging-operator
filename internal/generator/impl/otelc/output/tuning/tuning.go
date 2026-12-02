// Package tuning maps the ClusterLogForwarder output tuning options onto the
// otelc exporter configuration. It lives below impl/otelc/output because the
// tuning spec is a ClusterLogForwarder concept, not part of the raw
// OpenTelemetry Collector API the api/ packages model.
package tuning

import (
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/exporters"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/types"
)

// Apply maps the shared output tuning options to the exporter's
// retry configuration: minRetryDuration becomes the initial retry backoff
// interval and maxRetryDuration the maximum interval.
//
// The remaining tuning options have no otelc equivalent yet and are gaps:
// durable delivery (AtLeastOnce) requires the file_storage extension to back
// the sending queue, and the exporter has no byte-level payload limit to map
// maxWrite to.
func Apply(e *exporters.OtlpHttp, tuning *obs.BaseOutputTuningSpec) {
	if tuning == nil {
		return
	}
	if tuning.MinRetryDuration == nil && tuning.MaxRetryDuration == nil {
		return
	}
	retry := e.RetryOnFailure
	if retry == nil {
		retry = &types.RetrySettings{Enabled: true}
	}
	if tuning.MinRetryDuration != nil {
		retry.InitialInterval = tuning.MinRetryDuration.String()
	}
	if tuning.MaxRetryDuration != nil {
		retry.MaxInterval = tuning.MaxRetryDuration.String()
	}
	e.RetryOnFailure = retry
}
