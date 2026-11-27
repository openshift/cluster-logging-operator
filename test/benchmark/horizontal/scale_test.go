package horizontal

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	"github.com/openshift/cluster-logging-operator/internal/constants"
	"github.com/openshift/cluster-logging-operator/test/benchmark/support"
)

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
	})

	It("divides the single-container ceiling across N loaders", func() {
		ceiling, err := support.ResolveCeiling(cfg.Ceiling,
			filepath.Join(cfg.ArtifactDir, "benchmark", "singlecontainer-results.json"))
		if err != nil {
			Fail(fmt.Sprintf("cannot resolve ceiling (run the singlecontainer suite or set BENCHMARK_CEILING): %v", err))
		}

		corpus := support.GenerateCorpus(cfg.Seed, cfg.CorpusSize)
		result := support.SuiteResult{
			Suite:          "horizontal",
			Timestamp:      time.Now(),
			Seed:           cfg.Seed,
			ClusterVersion: support.ClusterVersion(),
			Ceiling:        ceiling,
		}

		for _, n := range cfg.Loaders {
			rung := runRung(n, ceiling, cfg, corpus)
			result.Rungs = append(result.Rungs, rung)
			fmt.Fprintf(GinkgoWriter, "rung loaders=%d rate=%d sent=%d received=%d loss=%.4f cpu(mean)=%.3f mem(mean MiB)=%.1f source=%s\n",
				rung.Loaders, rung.Rate, rung.Sent, rung.Received, rung.LossRatio,
				rung.Resources.MeanCores, rung.Resources.MeanBytes/(1<<20), rung.Resources.Source)
			Expect(rung.LossRatio).To(BeNumerically("<=", cfg.MaxLossRatio),
				"loss with %d loaders sharing %d lps exceeded the ceiling criterion", n, ceiling)
			Expect(rung.Resources.Samples).To(BeNumerically(">", 0),
				"no resource samples collected (source=%s); increase BENCHMARK_RUN_DURATION or check metrics access", rung.Resources.Source)
		}

		path, err := result.Write(cfg.ArtifactDir)
		Expect(err).ToNot(HaveOccurred())
		fmt.Fprintf(GinkgoWriter, "artifact: %s\n%s\n", path, result.Summary())
	})
})

// runRung deploys a fresh framework with n loaders that together emit total
// records per second, waits for the receiver to drain and tears down.
func runRung(n, total int, cfg support.Config, corpus []string) support.RungResult {
	rates := support.DivideRate(total, n)
	specs := make([]support.LoaderSpec, n)
	for i := range specs {
		specs[i] = support.LoaderSpec{Name: fmt.Sprintf("loader-%d", i), RatePerSecond: rates[i], Duration: cfg.RunDuration}
	}
	fw, err := support.DeployBenchmarkFramework(corpus, specs...)
	Expect(err).ToNot(HaveOccurred())
	defer fw.Cleanup()

	af := support.NewAutoFetcher(fw.Namespace, fw.Pod.Name, constants.CollectorName)
	sampler := support.NewSampler(cfg.SampleInterval, af.Fetch).WithSource(af.Source)
	sampler.Start()

	time.Sleep(cfg.RunDuration) // emission window

	sent := 0
	for i := 0; i < n; i++ {
		out, err := fw.RunCommand(fmt.Sprintf("loader-%d", i), "cat", fmt.Sprintf("/tmp/sent-%d", i))
		c, perr := strconv.Atoi(strings.TrimSpace(out))
		if err != nil || perr != nil {
			c = rates[i] * int(cfg.RunDuration.Seconds())
		}
		sent += c
	}

	countFn := func() (int, error) {
		out, err := fw.RunCommand(string(obs.OutputTypeHTTP), "bash", "-c", support.CountCommand("/tmp/app-logs"))
		if err != nil {
			return 0, err
		}
		return support.ParseCount(out)
	}
	received, err := support.WaitForDrain(countFn, cfg.SettleDuration, fw.GetMaxReadDuration())
	stats := sampler.Stop()
	Expect(err).ToNot(HaveOccurred())

	return support.RungResult{
		Loaders:    n,
		Rate:       total,
		Sent:       sent,
		Received:   received,
		Throughput: float64(received) / cfg.RunDuration.Seconds(),
		LossRatio:  support.ComputeLossRatio(sent, received),
		Resources:  stats,
	}
}
