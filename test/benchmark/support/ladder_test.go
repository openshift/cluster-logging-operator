package support

import (
	"image/png"
	"os"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("ladder report", func() {
	window := 2 * time.Minute
	rung := func(node string, rate, sent, received int, cpuSec, mhz float64) RungResult {
		return RungResult{
			Node: node, Loaders: 1, Rate: rate, Sent: sent, Received: received,
			Throughput:    float64(received) / window.Seconds(),
			LossRatio:     ComputeLossRatio(sent, received),
			CPUSeconds:    cpuSec,
			CPUMHz:        mhz,
			CPUGigacycles: Gigacycles(cpuSec, mhz),
			Resources:     ResourceStats{MeanBytes: 400 << 20},
		}
	}
	rungs := []RungResult{
		rung("ip-10-0-1-90.ec2.internal", 16000, 1920000, 1920000, 210, 3700),
		rung("ip-10-0-1-90.ec2.internal", 18000, 2160000, 2100000, 240, 3700),
		rung("ip-10-0-1-135.ec2.internal", 16000, 1920000, 1920000, 205, 3780),
		rung("ip-10-0-1-135.ec2.internal", 18000, 2000000, 2000000, CPUSecondsUnavailable, 3780), // loader under-delivered
	}
	ceilings := map[string]int{"ip-10-0-1-90.ec2.internal": 16000, "ip-10-0-1-135.ec2.internal": 18000}

	Describe("LadderTable", func() {
		table := LadderTable(rungs, ceilings, 0.01, window)

		It("has one row per rung, grouped by node and ordered by rate", func() {
			lines := strings.Split(strings.TrimSpace(table), "\n")
			Expect(lines).To(HaveLen(2 + len(rungs)))
			Expect(lines[2]).To(HavePrefix("| ip-10-0-1-135 | 16,000 |"))
			Expect(lines[3]).To(HavePrefix("| ip-10-0-1-135 | 18,000 |"))
			Expect(lines[4]).To(HavePrefix("| ip-10-0-1-90 | 16,000 |"))
			Expect(lines[5]).To(HavePrefix("| ip-10-0-1-90 | 18,000 |"))
		})

		It("shows delivered rate, loss, cores and memory", func() {
			Expect(table).To(ContainSubstring("| 17,500 |")) // 2,100,000 received / 120 s
			Expect(table).To(ContainSubstring("| 2.78% |"))  // 60,000 of 2,160,000 lost
			Expect(table).To(ContainSubstring("| 1.75 |"))   // 210 CPU-s / 120 s
			Expect(table).To(ContainSubstring("| 400 |"))    // MiB
		})

		It("marks each node's ceiling and first lossy rung", func() {
			Expect(table).To(MatchRegexp(`ip-10-0-1-90 \| 16,000 .*\| ceiling \|`))
			Expect(table).To(MatchRegexp(`ip-10-0-1-90 \| 18,000 .*\| loss over 1% \|`))
		})

		It("flags a loader that sent less than the offered rate, and missing cpu", func() {
			Expect(table).To(MatchRegexp(`ip-10-0-1-135 \| 18,000 \| 2,000,000 .*\| n/a \|.*loader sent 93% of offered`))
		})
	})

	Describe("PlotLadder", func() {
		It("writes the loss, throughput and cpu graphs", func() {
			dir := GinkgoT().TempDir()
			paths, errs := PlotLadder(dir, "singlecontainer", rungs, ceilings, 0.01, window)
			Expect(errs).To(BeEmpty())
			Expect(paths).To(ConsistOf(
				PlotPath(dir, "singlecontainer", "ladder-loss"),
				PlotPath(dir, "singlecontainer", "ladder-throughput"),
				PlotPath(dir, "singlecontainer", "ladder-cpu"),
			))
			for _, p := range paths {
				f, err := os.Open(p)
				Expect(err).ToNot(HaveOccurred())
				_, err = png.Decode(f)
				f.Close()
				Expect(err).ToNot(HaveOccurred(), p)
			}
		})

		It("reports when there is nothing to plot", func() {
			_, errs := PlotLadder(GinkgoT().TempDir(), "singlecontainer", nil, nil, 0.01, window)
			Expect(errs).ToNot(BeEmpty())
		})
	})
})
