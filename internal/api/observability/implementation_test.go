package observability

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	"github.com/openshift/cluster-logging-operator/internal/constants"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var _ = Describe("CollectorImplementation", func() {
	DescribeTable("reads the collector implementation from the forwarder annotation",
		func(annotations map[string]string, expected string) {
			forwarder := obs.ClusterLogForwarder{
				ObjectMeta: metav1.ObjectMeta{
					Name:        "instance",
					Namespace:   "test",
					Annotations: annotations,
				},
			}
			Expect(CollectorImplementation(forwarder)).To(Equal(expected))
		},
		Entry("no annotations defaults to vector", nil, constants.VectorName),
		Entry("empty annotations default to vector", map[string]string{}, constants.VectorName),
		Entry("unrelated annotations default to vector",
			map[string]string{"observability.openshift.io/log-level": "debug"}, constants.VectorName),
		Entry("the otelcol annotation selects otelc",
			map[string]string{constants.AnnotationCollectorImplementation: constants.ComponentNameOtelc},
			constants.ComponentNameOtelc),
		Entry("an unrecognized implementation value defaults to vector",
			map[string]string{constants.AnnotationCollectorImplementation: "fluentd"}, constants.VectorName),
		Entry("the vector annotation is explicit",
			map[string]string{constants.AnnotationCollectorImplementation: constants.VectorName},
			constants.VectorName),
	)
})

var _ = Describe("IsOtelc", func() {
	DescribeTable("is true only for the otelc implementation",
		func(annotations map[string]string, expected bool) {
			forwarder := obs.ClusterLogForwarder{
				ObjectMeta: metav1.ObjectMeta{
					Name:        "instance",
					Namespace:   "test",
					Annotations: annotations,
				},
			}
			Expect(IsOtelc(forwarder)).To(Equal(expected))
		},
		Entry("no annotations", nil, false),
		Entry("otelcol annotation", map[string]string{constants.AnnotationCollectorImplementation: constants.ComponentNameOtelc}, true),
		Entry("vector annotation", map[string]string{constants.AnnotationCollectorImplementation: constants.VectorName}, false),
		Entry("unrecognized value", map[string]string{constants.AnnotationCollectorImplementation: "fluentd"}, false),
	)
})
