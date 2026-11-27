package singlecontainer

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	"github.com/openshift/cluster-logging-operator/internal/constants"
	"github.com/openshift/cluster-logging-operator/test/benchmark/support"
)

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
		corpus := support.GenerateCorpus(cfg.Seed, cfg.CorpusSize)
		result := support.SuiteResult{
			Suite:          "singlecontainer",
			Timestamp:      time.Now(),
			Seed:           cfg.Seed,
			ClusterVersion: support.ClusterVersion(),
		}

		for i, rate := range cfg.Rates {
			rung := runRung(i, rate, cfg, corpus)
			result.Rungs = append(result.Rungs, rung)
			fmt.Fprintf(GinkgoWriter, "rung rate=%d sent=%d received=%d loss=%.4f cpu(mean)=%.3f mem(mean MiB)=%.1f source=%s\n",
				rung.Rate, rung.Sent, rung.Received, rung.LossRatio,
				rung.Resources.MeanCores, rung.Resources.MeanBytes/(1<<20), rung.Resources.Source)
			Expect(rung.Resources.Samples).To(BeNumerically(">", 0),
				"no resource samples collected (source=%s); increase BENCHMARK_RUN_DURATION or check metrics access", rung.Resources.Source)
			if i == 0 {
				Expect(rung.LossRatio).To(BeZero(), "the first (baseline) rung must be lossless")
			}
			if rung.LossRatio > cfg.MaxLossRatio {
				break
			}
		}

		result.Ceiling = support.ComputeCeiling(result.Rungs, cfg.MaxLossRatio)
		path, err := result.Write(cfg.ArtifactDir)
		Expect(err).ToNot(HaveOccurred())
		fmt.Fprintf(GinkgoWriter, "artifact: %s\n%s\n", path, result.Summary())
	})
})

// runRung deploys a fresh framework, drives one loader at rate for the
// emission window, waits for the receiver to drain and tears everything down.
func runRung(idx, rate int, cfg support.Config, corpus []string) support.RungResult {
	fw, err := support.DeployBenchmarkFramework(corpus,
		support.LoaderSpec{Name: "loader-0", RatePerSecond: rate, Duration: cfg.RunDuration})
	Expect(err).ToNot(HaveOccurred())
	defer fw.Cleanup()

	af := support.NewAutoFetcher(fw.Namespace, fw.Pod.Name, constants.CollectorName)
	sampler := support.NewSampler(cfg.SampleInterval, af.Fetch).WithSource(af.Source)
	sampler.Start()

	time.Sleep(cfg.RunDuration) // emission window

	sent := rate * int(cfg.RunDuration.Seconds())
	if out, err := fw.RunCommand("loader-0", "cat", "/tmp/sent-0"); err == nil {
		if n, perr := strconv.Atoi(strings.TrimSpace(out)); perr == nil {
			sent = n
		}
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

	if idx == 0 {
		out, err := fw.RunCommand(string(obs.OutputTypeHTTP), "bash", "-c",
			`grep -o '"level":"[a-z]*"' /tmp/app-logs | sort -u`)
		Expect(err).ToNot(HaveOccurred())
		levels := strings.Fields(out)
		Expect(len(levels)).To(BeNumerically(">=", 3), "expected at least 3 distinct levels, got %v", levels)
	}

	return support.RungResult{
		Loaders:    1,
		Rate:       rate,
		Sent:       sent,
		Received:   received,
		Throughput: float64(received) / cfg.RunDuration.Seconds(),
		LossRatio:  support.ComputeLossRatio(sent, received),
		Resources:  stats,
	}
}
