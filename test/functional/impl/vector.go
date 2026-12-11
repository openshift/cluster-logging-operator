//go:build !otel

package impl

import (
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
)

const LogCollectionType = obs.CollectorTypeVector
