package support

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// fakeClock advances by step on every read, so polling loops can be tested
// deterministically without real sleeps dominating.
type fakeClock struct {
	mu   sync.Mutex
	now  time.Time
	step time.Duration
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := c.now
	c.now = c.now.Add(c.step)
	return t
}

var _ = Describe("WaitForConsumed", func() {
	var clock *fakeClock

	BeforeEach(func() {
		oldInterval, oldNow := consumePollInterval, consumeNow
		clock = &fakeClock{now: time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC), step: time.Second}
		consumePollInterval = time.Millisecond
		consumeNow = clock.Now
		DeferCleanup(func() { consumePollInterval, consumeNow = oldInterval, oldNow })
	})

	It("returns the elapsed time since release once the count reaches expected", func() {
		released := clock.now.Add(-2 * time.Minute)
		counts := []int{10, 50, 99, 100}
		i := 0
		fn := func() (int, error) {
			c := counts[min(i, len(counts)-1)]
			i++
			return c, nil
		}
		ms, err := WaitForConsumed(fn, 100, released, time.Hour)
		Expect(err).ToNot(HaveOccurred())
		Expect(i).To(Equal(4), "should stop polling at the first count >= expected")
		// Each clock read advances 1s: the deadline read is t0, the three
		// missed polls' deadline checks read t0+1..t0+3, and the success read
		// is t0+4s; release was t0-2m.
		Expect(ms).To(BeEquivalentTo((2*time.Minute + 4*time.Second).Milliseconds()))
	})

	It("accepts a count above expected", func() {
		ms, err := WaitForConsumed(func() (int, error) { return 120, nil }, 100, clock.now, time.Hour)
		Expect(err).ToNot(HaveOccurred())
		Expect(ms).To(BeNumerically(">=", 0))
	})

	It("tolerates transient count errors", func() {
		calls := 0
		fn := func() (int, error) {
			calls++
			if calls < 3 {
				return 0, errors.New("exec failed")
			}
			return 5, nil
		}
		_, err := WaitForConsumed(fn, 5, clock.now, time.Hour)
		Expect(err).ToNot(HaveOccurred())
		Expect(calls).To(Equal(3))
	})

	It("returns unreached and the last count on timeout", func() {
		ms, err := WaitForConsumed(func() (int, error) { return 42, nil }, 100, clock.now, 5*time.Second)
		Expect(err).To(HaveOccurred())
		Expect(ms).To(Equal(TimeToConsumeUnreached))
		Expect(err.Error()).To(ContainSubstring("last=42"))
	})

	It("includes the last count error on timeout", func() {
		_, err := WaitForConsumed(func() (int, error) { return 0, errors.New("receiver exec failed") }, 1, clock.now, 3*time.Second)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("receiver exec failed"))
	})

	It("works with the real clock and a short interval", func() {
		consumeNow = time.Now
		released := time.Now()
		n := 0
		ms, err := WaitForConsumed(func() (int, error) { n++; return n, nil }, 5, released, 5*time.Second)
		Expect(err).ToNot(HaveOccurred())
		Expect(ms).To(BeNumerically(">=", 0))
		Expect(ms).To(BeNumerically("<", 5000))
	})
})

var _ = Describe("CurrentCommit", func() {
	var outputs map[string]string
	var fail map[string]bool

	BeforeEach(func() {
		old := gitRun
		DeferCleanup(func() { gitRun = old })
		outputs, fail = map[string]string{}, map[string]bool{}
		gitRun = func(args ...string) (string, error) {
			if fail[args[0]] {
				return "", errors.New("git unavailable")
			}
			return outputs[args[0]], nil
		}
	})

	It("returns HEAD for a clean tree", func() {
		outputs["rev-parse"] = "abc123\n"
		Expect(CurrentCommit()).To(Equal("abc123"))
	})

	It("marks a dirty tree", func() {
		outputs["rev-parse"] = "abc123\n"
		outputs["status"] = " M Makefile\n"
		Expect(CurrentCommit()).To(Equal("abc123-dirty"))
	})

	It("is empty when git fails", func() {
		fail["rev-parse"] = true
		Expect(CurrentCommit()).To(BeEmpty())
	})
})

var _ = Describe("paths", func() {
	It("anchors the baseline at test/benchmark/baseline/viaq-v1.json", func() {
		p := BaselinePath()
		Expect(filepath.IsAbs(p)).To(BeTrue())
		Expect(p).To(HaveSuffix(filepath.Join("test", "benchmark", "baseline", "viaq-v1.json")))
		// The repo root holds go.mod.
		root := strings.TrimSuffix(p, filepath.Join("test", "benchmark", "baseline", "viaq-v1.json"))
		_, err := os.Stat(filepath.Join(root, "go.mod"))
		Expect(err).ToNot(HaveOccurred())
	})

	It("names plots <dir>/benchmark/<suite>-<metric>.png", func() {
		Expect(PlotPath("/a", "regression", CurveCPUGigacycles)).To(Equal("/a/benchmark/regression-cpuGigacycles.png"))
	})
})
