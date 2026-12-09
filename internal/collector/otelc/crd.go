package otelc

import (
	"context"
	"errors"
	"fmt"

	otelv1beta1 "github.com/open-telemetry/opentelemetry-operator/apis/v1beta1"
	"k8s.io/apimachinery/pkg/api/meta"
	apiruntime "k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ErrCRDNotServed is returned by CRDAvailable when the
// OpenTelemetryCollector custom resource definition is not served by the
// cluster, which means the OpenTelemetry operator (a deployment-order
// prerequisite of the otelc collector implementation) is not installed.
// Request failures that are neither are returned unwrapped, for the caller
// to propagate without attributing them to a missing operator
var ErrCRDNotServed = errors.New("the opentelemetrycollectors.opentelemetry.io custom resource definition is not served")

// CRDAvailable returns ErrCRDNotServed when the OpenTelemetryCollector
// custom resource definition is not served by the cluster, and any other
// request failure as-is
func CRDAvailable(k8sClient client.Client) error {
	list := &otelv1beta1.OpenTelemetryCollectorList{}
	if err := k8sClient.List(context.Background(), list, client.Limit(1)); err != nil {
		if meta.IsNoMatchError(err) || apiruntime.IsNotRegisteredError(err) {
			return fmt.Errorf("%w: %w", ErrCRDNotServed, err)
		}
		return err
	}
	return nil
}
