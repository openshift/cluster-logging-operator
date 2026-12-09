package otelc_test

import (
	"context"
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	otelv1beta1 "github.com/open-telemetry/opentelemetry-operator/apis/v1beta1"
	"github.com/openshift/cluster-logging-operator/internal/collector/otelc"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

var _ = Describe("CRDAvailable", func() {

	It("returns the not-served error when the custom resource definition is absent", func() {
		// a cluster without the CRD served answers the list with a no-match
		// error
		noMatch := &meta.NoKindMatchError{GroupKind: schema.GroupKind{
			Group: "opentelemetry.io",
			Kind:  "OpenTelemetryCollectorList",
		}}
		k8sClient := clientfake.NewClientBuilder().
			WithScheme(func() *runtime.Scheme {
				scheme := runtime.NewScheme()
				Expect(otelv1beta1.AddToScheme(scheme)).To(BeNil())
				return scheme
			}()).
			WithInterceptorFuncs(interceptor.Funcs{
				List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
					return noMatch
				},
			}).
			Build()

		err := otelc.CRDAvailable(k8sClient)
		Expect(err).To(HaveOccurred())
		Expect(errors.Is(err, otelc.ErrCRDNotServed)).To(BeTrue(),
			"an absent API must be distinguishable from other failures")
	})

	It("returns nil when the custom resource definition is served", func() {
		k8sClient := clientfake.NewClientBuilder().
			WithScheme(func() *runtime.Scheme {
				scheme := runtime.NewScheme()
				Expect(otelv1beta1.AddToScheme(scheme)).To(BeNil())
				return scheme
			}()).
			Build()

		Expect(otelc.CRDAvailable(k8sClient)).To(BeNil())
	})

	It("returns other request failures without the not-served error", func() {
		requestFailure := errors.New("throttled")
		k8sClient := clientfake.NewClientBuilder().
			WithScheme(func() *runtime.Scheme {
				scheme := runtime.NewScheme()
				Expect(otelv1beta1.AddToScheme(scheme)).To(BeNil())
				return scheme
			}()).
			WithInterceptorFuncs(interceptor.Funcs{
				List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
					return requestFailure
				},
			}).
			Build()

		err := otelc.CRDAvailable(k8sClient)
		Expect(err).To(MatchError(requestFailure))
		Expect(errors.Is(err, otelc.ErrCRDNotServed)).To(BeFalse(),
			"a request failure must not be attributed to a missing operator")
	})
})
