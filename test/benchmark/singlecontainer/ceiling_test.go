package singlecontainer

import (
	"fmt"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	"github.com/openshift/cluster-logging-operator/internal/constants"
	"github.com/openshift/cluster-logging-operator/test/benchmark/support"
)

// metricsWaitTimeout bounds the wait for the first collector metrics sample
// after deploy; fresh pods typically need 30-60s.
const metricsWaitTimeout = 3 * time.Minute

var _ = Describe("[benchmark] viaq v1 single-container throughput ceiling", Label("benchmark"), func() {
	var cfg support.Config

	BeforeEach(func() {
		var err error
		cfg, err = support.LoadConfig()
		if err != nil {
			Fail(fmt.Sprintf("invalid benchmark configuration: %v", err))
		}
		if !cfg.RunBenchmark {
			Skip("set RUN_BENCHMARK_TESTS=true")
		}
	})

	It("measures cpu, memory and loss while stepping up single-loader load", func() {
		doc := support.NewPayloadConfigDoc(cfg.Seed)
		result := support.SuiteResult{
			Suite:          "singlecontainer",
			Timestamp:      time.Now(),
			Seed:           cfg.Seed,
			ClusterVersion: support.ClusterVersion(),
		}

		nodes, err := support.ResolveNodes(cfg.Nodes)
		if err != nil {
			Fail(fmt.Sprintf("cannot choose nodes for the rungs: %v", err))
		}
		fmt.Fprintf(GinkgoWriter, "ladder %v in waves of %d on: %v\n", cfg.Rates, len(nodes), support.NodeNames(nodes))

		// The ladder runs in waves of one rate per node and stops after the
		// first wave with a rung over the loss threshold. A wave can measure
		// a rate past the stop point; ComputeCeiling ignores rungs above the
		// first failure, so that cannot lift the ceiling.
		for start := 0; start < len(cfg.Rates); start += len(nodes) {
			wave := cfg.Rates[start:min(start+len(nodes), len(cfg.Rates))]
			outs := make([]*rungOutcome, len(wave))
			errs := support.RunOnNodes(nodes, len(wave), func(j int, node support.Node) {
				fmt.Fprintf(GinkgoWriter, "%d lps on %s\n", wave[j], node.Name)
				out := runRung(start+j, wave[j], cfg, doc, node)
				outs[j] = &out
			})

			// Persist every completed rung before asserting on any, so a failing
			// rung never discards the results already measured.
			for _, out := range outs {
				if out == nil {
					continue
				}
				fmt.Fprintln(GinkgoWriter, support.FormatRung(out.rung))
				result.Rungs = append(result.Rungs, out.rung)
			}
			result.Ceiling = support.ComputeCeiling(result.Rungs, cfg.MaxLossRatio)
			path, err := result.Write(cfg.ArtifactDir)
			Expect(err).ToNot(HaveOccurred())
			fmt.Fprintf(GinkgoWriter, "artifact: %s\n%s\n", path, result.Summary())
			Expect(errs).To(BeEmpty(), "rungs failed in the wave starting at %d lps", wave[0])

			stop := false
			for j, out := range outs {
				rung := out.rung
				Expect(rung.Resources.Samples).To(BeNumerically(">", 0),
					"no resource samples collected at %d lps (source=%s); check metrics access", rung.Rate, rung.Resources.Source)
				if start+j == 0 {
					Expect(out.levelsErr).ToNot(HaveOccurred())
					Expect(len(out.levels)).To(BeNumerically(">=", 3), "expected at least 3 distinct levels, got %v", out.levels)
					Expect(rung.LossRatio).To(BeZero(), "the first (baseline) rung must be lossless")
				}
				stop = stop || rung.LossRatio > cfg.MaxLossRatio
			}
			if stop {
				break
			}
		}
	})
})

// rungOutcome carries a rung's result plus the baseline level-detection
// evidence, which the caller asserts only after the artifact is written.
type rungOutcome struct {
	rung      support.RungResult
	levels    []string
	levelsErr error
}

// runRung deploys a fresh framework, waits until collector metrics are
// available, releases one loader for the emission window (sampling resources
// over exactly that window), waits for the receiver to drain and tears
// everything down.
func runRung(idx, rate int, cfg support.Config, doc support.PayloadConfigDoc, node support.Node) rungOutcome {
	loader := support.LoaderSpec{Name: "loader-0", RatePerSecond: rate, Duration: cfg.RunDuration}
	fw, err := support.DeployBenchmarkFramework(cfg.LoadClientImage, doc, node, loader)
	Expect(err).ToNot(HaveOccurred())
	defer fw.Cleanup()

	af := support.NewAutoFetcher(fw.Namespace, fw.Pod.Name, constants.CollectorName)
	Expect(support.WaitForMetrics(af.Fetch, metricsWaitTimeout)).To(Succeed(),
		"collector metrics never became available; the loader was not started")

	// Total collector CPU is the counter delta from here (collector idle,
	// loaders gated) until the receiver has drained, so work the collector
	// does after the emission window is counted.
	cpu := support.StartCPUCounter(fw.Namespace, fw.Pod.Name, constants.CollectorName)
	Expect(support.ReleaseLoaders(fw, loader)).To(Succeed())
	released := time.Now()
	sampler := support.NewSampler(cfg.SampleInterval, af.Fetch).WithSource(af.Source)
	sampler.Start()

	time.Sleep(cfg.RunDuration) // emission window

	sent, estimated, sentErr := support.SentCount(fw, loader)
	if sentErr != nil {
		fmt.Fprintf(GinkgoWriter, "WARNING: %s sent count unreadable (%v); using rate x duration = %d, which overstates sent: loss for this rung is likely overstated\n",
			loader.Name, sentErr, sent)
	}
	stats := sampler.Stop() // end of emission: sampling window == load window

	countFn := func() (int, error) {
		out, err := fw.RunCommand(string(obs.OutputTypeHTTP), "bash", "-c", support.CountCommand("/tmp/app-logs"))
		if err != nil {
			return 0, err
		}
		return support.ParseCount(out)
	}
	timeToConsume, consumeErr := support.WaitForConsumed(countFn, sent, released, fw.GetMaxReadDuration())
	if consumeErr != nil {
		fmt.Fprintf(GinkgoWriter, "WARNING: receiver never reached the sent count (%v); timeToConsumeMs recorded as unreached\n", consumeErr)
	}
	received, err := support.WaitForDrain(countFn, cfg.SettleDuration, fw.GetMaxReadDuration())
	Expect(err).ToNot(HaveOccurred())
	cpuSeconds, cpuErr := cpu.SecondsUntil(time.Now(), support.CPUCounterTimeout)
	if cpuErr != nil {
		fmt.Fprintf(GinkgoWriter, "WARNING: total collector cpu unavailable (%v); cpuSeconds recorded as n/a\n", cpuErr)
	}

	out := rungOutcome{rung: support.RungResult{
		Loaders:       1,
		Rate:          rate,
		Sent:          sent,
		SentEstimated: estimated,
		Received:      received,
		Throughput:    float64(received) / cfg.RunDuration.Seconds(),
		LossRatio:     support.ComputeLossRatio(sent, received),
		Resources:     stats,

		TimeToConsumeMs: timeToConsume,
		CPUSeconds:      cpuSeconds,
		Node:            fw.Pod.Spec.NodeName,
	}}
	if idx == 0 {
		levelsOut, err := fw.RunCommand(string(obs.OutputTypeHTTP), "bash", "-c",
			`grep -o '"level":"[a-z]*"' /tmp/app-logs | sort -u`)
		out.levels, out.levelsErr = strings.Fields(levelsOut), err
	}
	return out
}
