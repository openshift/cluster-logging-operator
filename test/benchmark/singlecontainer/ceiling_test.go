package singlecontainer

import (
	"fmt"
	"strings"
	"sync"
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
		if cfg.EnvFile != "" {
			fmt.Fprintf(GinkgoWriter, "settings file %s: %v\n", cfg.EnvFile, cfg.EnvFileSettings)
		}
	})

	It("measures cpu, memory and loss while stepping up single-loader load", func() {
		doc := support.NewPayloadConfigDoc(cfg.Seed).PaddedTo(cfg.MessageBytes)
		result := support.SuiteResult{
			Suite:          "singlecontainer",
			Timestamp:      time.Now(),
			Seed:           cfg.Seed,
			ClusterVersion: support.ClusterVersion(),
			MessageBytes:   cfg.MessageBytes,
		}

		nodes, err := support.ResolveNodes(cfg.Nodes)
		if err != nil {
			Fail(fmt.Sprintf("cannot choose nodes for the rungs: %v", err))
		}
		fmt.Fprintf(GinkgoWriter, "ladder %v, then +%d lps up to %d until loss, on each of: %v\n",
			cfg.Rates, cfg.RateStep, cfg.MaxRate, support.NodeNames(nodes))

		// Every node climbs its own full ladder, all nodes in parallel, and
		// stops at its first rung over the loss threshold. Past the configured
		// rates it keeps stepping up (BENCHMARK_RATE_STEP) until it sees that
		// loss or reaches BENCHMARK_MAX_RATE, so the ceiling is a measured
		// limit rather than the top of the list. Nodes of one
		// instance type can run at different clock speeds, so mixing nodes in
		// one ladder would partly measure node speed; per-node ladders give a
		// consistent ceiling per node, and the lowest is the suite's ceiling.
		var mu sync.Mutex
		record := func(out rungOutcome) string {
			mu.Lock()
			defer mu.Unlock()
			fmt.Fprintln(GinkgoWriter, support.FormatRung(out.rung))
			result.Rungs = append(result.Rungs, out.rung)
			result.NodeCeilings = support.ComputeNodeCeilings(result.Rungs, cfg.MaxLossRatio)
			result.NodeCeilingBounded = support.ComputeNodeCeilingBounded(result.Rungs, cfg.MaxLossRatio)
			result.Ceiling = support.LowestCeiling(result.NodeCeilings)
			path, err := result.Write(cfg.ArtifactDir)
			Expect(err).ToNot(HaveOccurred())
			return path
		}
		errs := support.ForEachNode(nodes, func(node support.Node) {
			for i := 0; ; i++ {
				rate, ok := support.LadderRate(i, cfg.Rates, cfg.RateStep, cfg.MaxRate)
				if !ok {
					fmt.Fprintf(GinkgoWriter, "WARNING: %s lost nothing up to %d lps; its ceiling is a lower bound (raise BENCHMARK_MAX_RATE)\n", node.Name, cfg.MaxRate)
					return
				}
				fmt.Fprintf(GinkgoWriter, "%d lps on %s\n", rate, node.Name)
				out := runRung(i, rate, cfg, doc, node)
				// Persist the rung before asserting on it, so a failing rung
				// never discards the results already measured.
				path := record(out)
				fmt.Fprintf(GinkgoWriter, "artifact: %s\n", path)

				rung := out.rung
				Expect(rung.Resources.Samples).To(BeNumerically(">", 0),
					"no resource samples collected at %d lps on %s (source=%s); check metrics access", rate, node.Name, rung.Resources.Source)
				if i == 0 {
					Expect(out.levelsErr).ToNot(HaveOccurred())
					Expect(len(out.levels)).To(BeNumerically(">=", 3), "expected at least 3 distinct levels on %s, got %v", node.Name, out.levels)
					Expect(rung.LossRatio).To(BeZero(), "the first (baseline) rung must be lossless on %s", node.Name)
				}
				if rung.LossRatio > cfg.MaxLossRatio {
					return
				}
			}
		})

		// Retry CPU reads that failed during the run; the data is history.
		for _, err := range support.ResolveMissingCPU(result.Rungs, support.CPUResolveTimeout,
			func(namespace, pod string) support.CPUHistory {
				return support.PrometheusCPUHistory(namespace, pod, constants.CollectorName)
			}) {
			fmt.Fprintf(GinkgoWriter, "WARNING: %v\n", err)
		}
		path, err := result.Write(cfg.ArtifactDir)
		Expect(err).ToNot(HaveOccurred())
		fmt.Fprintf(GinkgoWriter, "artifact: %s\nper-node ceilings: %v (loss observed: %v; suite ceiling %d)\n%s\n",
			path, result.NodeCeilings, result.NodeCeilingBounded, result.Ceiling, result.Summary())

		// The ladder table and graphs show why each node backs off where it
		// does: loss, delivered rate and CPU at every offered rate.
		if table, err := support.WriteLadderTable(cfg.ArtifactDir, "singlecontainer", result.Rungs, result.NodeCeilings, cfg.MaxLossRatio, cfg.RunDuration); err != nil {
			fmt.Fprintf(GinkgoWriter, "WARNING: writing ladder table: %v\n", err)
		} else {
			fmt.Fprintf(GinkgoWriter, "ladder table: %s\n", table)
		}
		plots, plotErrs := support.PlotLadder(cfg.ArtifactDir, "singlecontainer", result.Rungs, result.NodeCeilings, cfg.MaxLossRatio, cfg.RunDuration)
		for _, err := range plotErrs {
			fmt.Fprintf(GinkgoWriter, "WARNING: %v\n", err)
		}
		for _, p := range plots {
			fmt.Fprintf(GinkgoWriter, "plot: %s\n", p)
		}
		Expect(errs).To(BeEmpty(), "a node's ladder failed")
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

	Expect(support.ReleaseLoaders(fw, loader)).To(Succeed())
	released := time.Now()
	sampler := support.NewSampler(cfg.SampleInterval, af.Fetch).WithSource(af.Source)
	sampler.Start()

	// Emission window. The node's clock speed is sampled throughout, so CPU
	// can be compared across nodes running at different turbo frequencies.
	cpuMHz := support.SampleCPUMHz(support.CPUMHzReader(fw), cfg.RunDuration, support.CPUMHzSampleInterval)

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
	// Total collector CPU from loader release until the receiver had every
	// record (or, after loss, until it settled), read from Prometheus
	// history. A read that fails here is retried at the end of the suite.
	drained := time.Now()
	if timeToConsume >= 0 {
		drained = released.Add(time.Duration(timeToConsume) * time.Millisecond)
	}
	cpuSeconds, cpuErr := support.MeasureCPUSeconds(
		support.PrometheusCPUHistory(fw.Namespace, fw.Pod.Name, constants.CollectorName),
		released, drained, support.CPUResolveTimeout)
	if cpuErr != nil {
		fmt.Fprintf(GinkgoWriter, "WARNING: total collector cpu not resolved yet (%v); will retry at the end of the suite\n", cpuErr)
	}
	if cpuMHz < 0 {
		fmt.Fprintf(GinkgoWriter, "WARNING: node clock speed unreadable; cpuGigacycles recorded as n/a\n")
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
		CPUMHz:          cpuMHz,
		CPUGigacycles:   support.Gigacycles(cpuSeconds, cpuMHz),
		Namespace:       fw.Namespace,
		Pod:             fw.Pod.Name,
		ReleasedAt:      released,
		DrainedAt:       drained,
		Node:            fw.Pod.Spec.NodeName,
	}}
	if idx == 0 {
		levelsOut, err := fw.RunCommand(string(obs.OutputTypeHTTP), "bash", "-c",
			`grep -o '"level":"[a-z]*"' /tmp/app-logs | sort -u`)
		out.levels, out.levelsErr = strings.Fields(levelsOut), err
	}
	return out
}
