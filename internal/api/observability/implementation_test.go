package observability

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func forwarderWithCollectorType(t obs.CollectorType) obs.ClusterLogForwarder {
	forwarder := obs.ClusterLogForwarder{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "instance",
			Namespace: "test",
		},
	}
	if t != "" {
		forwarder.Spec.Collector = &obs.CollectorSpec{Type: t}
	}
	return forwarder
}

var _ = Describe("CollectorImplementation", func() {
	DescribeTable("reads the collector implementation from spec.collector.type",
		func(collectorType obs.CollectorType, expected obs.CollectorType) {
			Expect(CollectorImplementation(forwarderWithCollectorType(collectorType))).To(Equal(expected))
		},
		Entry("no collector spec defaults to vector", obs.CollectorType(""), obs.CollectorTypeVector),
		Entry("empty type defaults to vector", obs.CollectorType(""), obs.CollectorTypeVector),
		Entry("vector is explicit", obs.CollectorTypeVector, obs.CollectorTypeVector),
		Entry("otel selects otelc", obs.CollectorTypeOtel, obs.CollectorTypeOtel),
	)
})

var _ = Describe("IsOtelc", func() {
	DescribeTable("is true only for the otelc implementation",
		func(collectorType obs.CollectorType, expected bool) {
			Expect(IsOtelc(forwarderWithCollectorType(collectorType))).To(Equal(expected))
		},
		Entry("no collector spec", obs.CollectorType(""), false),
		Entry("otel type", obs.CollectorTypeOtel, true),
		Entry("vector type", obs.CollectorTypeVector, false),
	)
})
