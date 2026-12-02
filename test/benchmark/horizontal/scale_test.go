package horizontal

import (
	"fmt"
	"path/filepath"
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

var _ = Describe("[benchmark] viaq v1 horizontal load scaling", Label("benchmark"), func() {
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

	It("divides the single-container ceiling across N loaders", func() {
		ceiling, err := support.ResolveCeiling(cfg.Ceiling,
			filepath.Join(cfg.ArtifactDir, "benchmark", "singlecontainer-results.json"))
		if err != nil {
			Fail(fmt.Sprintf("cannot resolve ceiling (run the singlecontainer suite or set BENCHMARK_CEILING): %v", err))
		}
		// Sweep below the measured ceiling (the highest lossless rate) by the
		// safety factor, leaving margin for a slower or busier node.
		sweep := support.SweepRate(ceiling, cfg.SweepSafety)
		fmt.Fprintf(GinkgoWriter, "ceiling %d lps; sweeping at %d lps (%.0f%% safety factor)\n", ceiling, sweep, cfg.SweepSafety*100)

		doc := support.NewPayloadConfigDoc(cfg.Seed).PaddedTo(cfg.MessageBytes)
		result := support.SuiteResult{
			Suite:          "horizontal",
			Timestamp:      time.Now(),
			Seed:           cfg.Seed,
			ClusterVersion: support.ClusterVersion(),
			Ceiling:        ceiling,
			SweepRate:      sweep,
			MessageBytes:   cfg.MessageBytes,
			SweepOrderSeed: cfg.OrderSeed,
		}

		nodes, err := support.ResolveNodes(cfg.Nodes)
		if err != nil {
			Fail(fmt.Sprintf("cannot choose nodes for the rungs: %v", err))
		}

		// Run every loader count, one rung per node at a time, persisting after
		// each, and record assertion failures instead of failing inline: one bad
		// N must neither discard the measured results nor skip the remaining
		// loader counts.
		var (
			mu       sync.Mutex
			failures []string
		)
		order := support.SweepOrder(cfg.Loaders, cfg.OrderSeed)
		fmt.Fprintf(GinkgoWriter, "sweep order %v (replay with BENCHMARK_ORDER_SEED=%d) on %d node(s): %v\n",
			order, cfg.OrderSeed, len(nodes), support.NodeNames(nodes))
		errs := support.RunOnNodes(nodes, len(order), func(i int, node support.Node) {
			n := order[i]
			fmt.Fprintf(GinkgoWriter, "%d loaders sharing %d lps on %s\n", n, sweep, node.Name)
			rung := runRung(n, sweep, cfg, doc, node)

			mu.Lock()
			defer mu.Unlock()
			fmt.Fprintln(GinkgoWriter, support.FormatRung(rung))
			result.Rungs = append(result.Rungs, rung)
			path, err := result.Write(cfg.ArtifactDir)
			Expect(err).ToNot(HaveOccurred())
			fmt.Fprintf(GinkgoWriter, "artifact: %s\n", path)

			if rung.LossRatio > cfg.MaxLossRatio {
				failures = append(failures, fmt.Sprintf("loss %.4f with %d loaders sharing %d lps exceeded the ceiling criterion %.4f",
					rung.LossRatio, n, sweep, cfg.MaxLossRatio))
			}
			if rung.Resources.Samples == 0 {
				failures = append(failures, fmt.Sprintf("no resource samples collected with %d loaders (source=%s); check metrics access",
					n, rung.Resources.Source))
			}
		})
		for _, err := range errs {
			failures = append(failures, err.Error())
		}

		// Retry CPU reads that failed during the run; the data is history.
		for _, err := range support.ResolveMissingCPU(result.Rungs, support.CPUResolveTimeout,
			func(namespace, pod string) support.CPUHistory {
				return support.PrometheusCPUHistory(namespace, pod, constants.CollectorName)
			}) {
			fmt.Fprintf(GinkgoWriter, "WARNING: %v; that rung is left out of the cpu curve\n", err)
		}
		if _, err := result.Write(cfg.ArtifactDir); err != nil {
			fmt.Fprintf(GinkgoWriter, "WARNING: rewriting results: %v\n", err)
		}

		fmt.Fprintf(GinkgoWriter, "%s\n", result.Summary())
		plotCurves(cfg.ArtifactDir, result.Rungs, cfg.RunDuration)
		Expect(failures).To(BeEmpty(), "horizontal rung failures:\n%s", strings.Join(failures, "\n"))
	})
})

// runRung deploys a fresh framework with n loaders that together emit total
// records per second, waits until collector metrics are available, releases
// the loaders (sampling resources over exactly the emission window), waits for
// the receiver to drain and tears down.
func runRung(n, total int, cfg support.Config, doc support.PayloadConfigDoc, node support.Node) support.RungResult {
	rates := support.DivideRate(total, n)
	specs := make([]support.LoaderSpec, n)
	for i := range specs {
		specs[i] = support.LoaderSpec{Name: fmt.Sprintf("loader-%d", i), RatePerSecond: rates[i], Duration: cfg.RunDuration}
	}
	fw, err := support.DeployBenchmarkFramework(cfg.LoadClientImage, doc, node, specs...)
	Expect(err).ToNot(HaveOccurred())
	defer fw.Cleanup()

	af := support.NewAutoFetcher(fw.Namespace, fw.Pod.Name, constants.CollectorName)
	Expect(support.WaitForMetrics(af.Fetch, metricsWaitTimeout)).To(Succeed(),
		"collector metrics never became available; loaders were not started")

	Expect(support.ReleaseLoaders(fw, specs...)).To(Succeed())
	released := time.Now()
	sampler := support.NewSampler(cfg.SampleInterval, af.Fetch).WithSource(af.Source)
	sampler.Start()

	// Emission window. The node's clock speed is sampled throughout, so CPU
	// can be compared across nodes running at different turbo frequencies.
	cpuMHz := support.SampleCPUMHz(support.CPUMHzReader(fw), cfg.RunDuration, support.CPUMHzSampleInterval)

	sent, anyEstimated := 0, false
	for _, spec := range specs {
		c, estimated, sentErr := support.SentCount(fw, spec)
		if sentErr != nil {
			fmt.Fprintf(GinkgoWriter, "WARNING: %s sent count unreadable (%v); using rate x duration = %d, which overstates sent: loss for this rung is likely overstated\n",
				spec.Name, sentErr, c)
		}
		sent += c
		anyEstimated = anyEstimated || estimated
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

	return support.RungResult{
		Loaders:       n,
		Rate:          total,
		Sent:          sent,
		SentEstimated: anyEstimated,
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
	}
}

// plotCurves fits each metric against loader count and writes the plots.
// Plotting is a reporting aid: problems are logged, never failed.
func plotCurves(artifactDir string, rungs []support.RungResult, runDuration time.Duration) {
	fits, fitErrs := support.FitCurves(rungs)
	for metric, err := range fitErrs {
		fmt.Fprintf(GinkgoWriter, "WARNING: no %s curve: %v\n", metric, err)
	}
	paths, plotErrs := support.PlotCurves(artifactDir, "horizontal", rungs, fits, nil, runDuration)
	for _, err := range plotErrs {
		fmt.Fprintf(GinkgoWriter, "WARNING: %v\n", err)
	}
	for _, p := range paths {
		fmt.Fprintf(GinkgoWriter, "plot: %s\n", p)
	}
}
