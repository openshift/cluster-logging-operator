package support

import (
	"errors"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("WaitForDrain", func() {
	BeforeEach(func() {
		old := drainPollInterval
		drainPollInterval = 5 * time.Millisecond
		DeferCleanup(func() { drainPollInterval = old })
	})

	It("returns the stable count", func() {
		counts := []int{1, 5, 9, 10}
		i := 0
		fn := func() (int, error) {
			c := counts[min(i, len(counts)-1)]
			i++
			return c, nil
		}
		got, err := WaitForDrain(fn, 30*time.Millisecond, 2*time.Second)
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(Equal(10))
	})

	It("times out when the count is always changing", func() {
		n := 0
		fn := func() (int, error) { n++; return n, nil }
		got, err := WaitForDrain(fn, 50*time.Millisecond, 100*time.Millisecond)
		Expect(err).To(HaveOccurred(), "expected timeout error, got count %d", got)
		Expect(got).ToNot(BeZero(), "expected last observed count")
	})

	It("tolerates transient errors", func() {
		calls := 0
		fn := func() (int, error) {
			calls++
			if calls == 2 {
				return 0, errors.New("exec failed")
			}
			return 7, nil
		}
		got, err := WaitForDrain(fn, 30*time.Millisecond, 2*time.Second)
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(Equal(7))
	})

	It("includes the last error in the timeout error", func() {
		fn := func() (int, error) { return 0, errors.New("receiver exec failed") }
		_, err := WaitForDrain(fn, 50*time.Millisecond, 30*time.Millisecond)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("receiver exec failed"))
	})
})

var _ = Describe("ClusterVersion", func() {
	It("is empty on error and trimmed on success", func() {
		old := clusterVersionRun
		DeferCleanup(func() { clusterVersionRun = old })

		clusterVersionRun = func() (string, error) { return "", errors.New("no cluster") }
		Expect(ClusterVersion()).To(BeEmpty())

		clusterVersionRun = func() (string, error) { return " 4.22.22\n", nil }
		Expect(ClusterVersion()).To(Equal("4.22.22"))
	})
})
