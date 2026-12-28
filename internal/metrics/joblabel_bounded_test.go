package metrics

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/openshift/cluster-logging-operator/internal/constants"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var _ = Describe("Job label bounding", func() {

	nameOf := func(n int) string {
		return strings.Repeat("a", n)
	}

	It("keeps generated jobLabel keys and values within 63 characters for every name length", func() {
		for _, n := range []int{1, 44, 45, 46, 54, 62, 63} {
			name := nameOf(n)
			labels := ServiceJobLabels(name)
			Expect(labels).To(HaveLen(3))
			for k, v := range labels {
				Expect(len(k)).To(BeNumerically("<=", k8sLabelMaxLen), "key length for name length %d", n)
				Expect(len(v)).To(BeNumerically("<=", k8sLabelMaxLen), "value length for name length %d", n)
			}
		}
	})

	It("keeps the three collection profiles pairwise distinct for every name length", func() {
		for _, n := range []int{1, 44, 45, 46, 54, 62, 63} {
			name := nameOf(n)
			fullKey := jobLabelKey(name)
			minimalKey := jobLabelKey("minimal-" + name)
			telemetryKey := jobLabelKey("telemetry-" + name)

			Expect(fullKey).NotTo(Equal(minimalKey))
			Expect(fullKey).NotTo(Equal(telemetryKey))
			Expect(minimalKey).NotTo(Equal(telemetryKey))

			labels := ServiceJobLabels(name)
			Expect(labels[fullKey]).NotTo(Equal(labels[minimalKey]))
			Expect(labels[fullKey]).NotTo(Equal(labels[telemetryKey]))
			Expect(labels[minimalKey]).NotTo(Equal(labels[telemetryKey]))
		}
	})

	It("emits a Service label key that matches the ServiceMonitor JobLabel for every name length", func() {
		for _, n := range []int{1, 44, 45, 46, 54, 62, 63} {
			name := nameOf(n)
			sm := newServiceMonitor(
				constants.OpenshiftNS,
				name,
				name,
				metav1.OwnerReference{},
				map[string]string{},
				"metrics",
				nil,
				constants.MetricsCollectionProfileFull,
			)
			Expect(ServiceJobLabels(name)).To(HaveKey(sm.Spec.JobLabel))
		}
	})

	It("leaves short names (and their labels) untouched", func() {
		name := nameOf(44)
		labels := ServiceJobLabels(name)
		Expect(labels[jobLabelKey(name)]).To(Equal(name))
		Expect(labels[jobLabelKey("minimal-"+name)]).To(Equal("minimal-" + name))
		Expect(labels[jobLabelKey("telemetry-"+name)]).To(Equal("telemetry-" + name))
	})

	It("bounds long names with a deterministic hash suffix so distinct names never collapse", func() {
		other := strings.Repeat("b", 63)
		name := strings.Repeat("a", 63)
		Expect(ServiceJobLabels(name)).NotTo(Equal(ServiceJobLabels(other)))
		// Same name always produces the same labels.
		Expect(ServiceJobLabels(name)).To(Equal(ServiceJobLabels(name)))
	})
})
