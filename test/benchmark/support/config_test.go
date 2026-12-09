package support

import (
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var benchmarkEnvVars = []string{
	"RUN_BENCHMARK_TESTS",
	"BENCHMARK_RATES",
	"BENCHMARK_RUN_DURATION",
	"BENCHMARK_SETTLE_DURATION",
	"BENCHMARK_SAMPLE_INTERVAL",
	"BENCHMARK_MAX_LOSS_RATIO",
	"BENCHMARK_LOADERS",
	"BENCHMARK_CEILING",
	"BENCHMARK_ORDER_SEED",
	"BENCHMARK_NODES",
	"BENCHMARK_RATE_STEP",
	"BENCHMARK_MAX_RATE",
	"BENCHMARK_SWEEP_SAFETY",
	"BENCHMARK_MESSAGE_BYTES",
	"BENCHMARK_SEED",
	"BENCHMARK_LOAD_CLIENT_IMAGE",
	"ARTIFACT_DIR",
}

// setEnv sets an env var and restores its original state when the spec ends.
func setEnv(name, value string) {
	orig, had := os.LookupEnv(name)
	Expect(os.Setenv(name, value)).To(Succeed())
	DeferCleanup(func() {
		if had {
			_ = os.Setenv(name, orig)
		} else {
			_ = os.Unsetenv(name)
		}
	})
}

// clearBenchmarkEnv unsets every benchmark env var for the duration of the spec.
func clearBenchmarkEnv() {
	for _, name := range benchmarkEnvVars {
		setEnv(name, "")
		Expect(os.Unsetenv(name)).To(Succeed(), "unsetting %s", name)
	}
	// Point at an empty settings file so the committed
	// test/benchmark/benchmark.env cannot change the defaults under test.
	empty := filepath.Join(GinkgoT().TempDir(), "empty.env")
	Expect(os.WriteFile(empty, nil, 0o644)).To(Succeed())
	setEnv("BENCHMARK_ENV_FILE", empty)
}

var _ = Describe("LoadConfig", func() {
	BeforeEach(func() {
		clearBenchmarkEnv()
	})

	It("returns defaults when nothing is set", func() {
		cfg, err := LoadConfig()
		Expect(err).ToNot(HaveOccurred())

		Expect(cfg.RunBenchmark).To(BeFalse(), "RunBenchmark: want false when RUN_BENCHMARK_TESTS is unset")
		Expect(cfg.Rates).To(Equal([]int{1000, 2000, 3000, 4000, 5000, 6000, 7000, 8000, 10000, 12000, 14000, 16000}))
		Expect(cfg.RunDuration).To(Equal(2 * time.Minute))
		Expect(cfg.SettleDuration).To(Equal(15 * time.Second))
		Expect(cfg.SampleInterval).To(Equal(5 * time.Second))
		Expect(cfg.MaxLossRatio).To(Equal(0.01))
		Expect(cfg.Loaders).To(Equal([]int{10, 20, 30, 40, 50, 60, 70, 80}))
		Expect(cfg.Ceiling).To(BeZero(), "Ceiling: want 0 (unset)")
		Expect(cfg.Seed).To(BeEquivalentTo(1))
		Expect(cfg.LoadClientImage).To(Equal("quay.io/openshift-logging/cluster-logging-load-client:latest"))
		Expect(filepath.IsAbs(cfg.ArtifactDir)).To(BeTrue(), "ArtifactDir: want absolute path, got %q", cfg.ArtifactDir)
		Expect(cfg.ArtifactDir).To(HaveSuffix(string(filepath.Separator) + "test-output"))
		Expect(cfg.OrderSeed).ToNot(BeZero(), "OrderSeed: want a fresh non-zero seed when unset")
		Expect(cfg.Nodes).To(BeEmpty(), "Nodes: want empty (discover workers) when unset")
		Expect(cfg.RateStep).To(Equal(2000))
		Expect(cfg.MaxRate).To(Equal(40000))
		Expect(cfg.SweepSafety).To(Equal(0.2))
		Expect(cfg.MessageBytes).To(Equal(512))
	})

	It("reads the message size, where 0 means unpadded", func() {
		setEnv("BENCHMARK_MESSAGE_BYTES", "0")
		cfg, err := LoadConfig()
		Expect(err).ToNot(HaveOccurred())
		Expect(cfg.MessageBytes).To(BeZero())
	})

	It("rejects a negative message size", func() {
		setEnv("BENCHMARK_MESSAGE_BYTES", "-1")
		_, err := LoadConfig()
		Expect(err).To(MatchError(ContainSubstring("BENCHMARK_MESSAGE_BYTES")))
	})

	It("reads the sweep safety factor", func() {
		setEnv("BENCHMARK_SWEEP_SAFETY", "0.3")
		cfg, err := LoadConfig()
		Expect(err).ToNot(HaveOccurred())
		Expect(cfg.SweepSafety).To(Equal(0.3))
	})

	DescribeTable("rejects a sweep safety factor outside [0, 1)",
		func(value string) {
			setEnv("BENCHMARK_SWEEP_SAFETY", value)
			_, err := LoadConfig()
			Expect(err).To(MatchError(ContainSubstring("BENCHMARK_SWEEP_SAFETY")))
		},
		Entry("negative", "-0.1"),
		Entry("one", "1"),
		Entry("not a number", "lots"),
	)

	It("reads the ladder step and cap", func() {
		setEnv("BENCHMARK_RATE_STEP", "4000")
		setEnv("BENCHMARK_MAX_RATE", "60000")
		cfg, err := LoadConfig()
		Expect(err).ToNot(HaveOccurred())
		Expect(cfg.RateStep).To(Equal(4000))
		Expect(cfg.MaxRate).To(Equal(60000))
	})

	It("accepts a zero step, which stops the ladder at the end of BENCHMARK_RATES", func() {
		setEnv("BENCHMARK_RATE_STEP", "0")
		cfg, err := LoadConfig()
		Expect(err).ToNot(HaveOccurred())
		Expect(cfg.RateStep).To(BeZero())
	})

	DescribeTable("rejects an invalid ladder step or cap",
		func(name, value string) {
			setEnv(name, value)
			_, err := LoadConfig()
			Expect(err).To(MatchError(ContainSubstring(name)))
		},
		Entry("negative step", "BENCHMARK_RATE_STEP", "-1"),
		Entry("non-numeric step", "BENCHMARK_RATE_STEP", "fast"),
		Entry("zero cap", "BENCHMARK_MAX_RATE", "0"),
	)

	It("reads the node list from BENCHMARK_NODES", func() {
		setEnv("BENCHMARK_NODES", "ip-10-0-1-52.ec2.internal, ip-10-0-1-159.ec2.internal")
		cfg, err := LoadConfig()
		Expect(err).ToNot(HaveOccurred())
		Expect(cfg.Nodes).To(Equal([]string{"ip-10-0-1-52.ec2.internal", "ip-10-0-1-159.ec2.internal"}))
	})

	It("rejects an empty entry in BENCHMARK_NODES", func() {
		setEnv("BENCHMARK_NODES", "a,,b")
		_, err := LoadConfig()
		Expect(err).To(MatchError(ContainSubstring("BENCHMARK_NODES")))
	})

	It("replays a sweep order from BENCHMARK_ORDER_SEED", func() {
		setEnv("BENCHMARK_ORDER_SEED", "1764531600123456789")
		cfg, err := LoadConfig()
		Expect(err).ToNot(HaveOccurred())
		Expect(cfg.OrderSeed).To(BeEquivalentTo(1764531600123456789))
	})

	It("rejects an invalid BENCHMARK_ORDER_SEED", func() {
		setEnv("BENCHMARK_ORDER_SEED", "soon")
		_, err := LoadConfig()
		Expect(err).To(MatchError(ContainSubstring("BENCHMARK_ORDER_SEED")))
	})

	It("honors overrides from the environment", func() {
		setEnv("RUN_BENCHMARK_TESTS", "true")
		setEnv("BENCHMARK_RATES", "500,750")
		setEnv("BENCHMARK_RUN_DURATION", "30s")
		setEnv("BENCHMARK_SETTLE_DURATION", "3s")
		setEnv("BENCHMARK_SAMPLE_INTERVAL", "1s")
		setEnv("BENCHMARK_MAX_LOSS_RATIO", "0.05")
		setEnv("BENCHMARK_LOADERS", "3,5")
		setEnv("BENCHMARK_CEILING", "6000")
		setEnv("BENCHMARK_SEED", "42")
		setEnv("BENCHMARK_LOAD_CLIENT_IMAGE", "image-registry.openshift-image-registry.svc:5000/openshift/cluster-logging-load-client:0.3")
		setEnv("ARTIFACT_DIR", "/tmp/bench-artifacts")

		cfg, err := LoadConfig()
		Expect(err).ToNot(HaveOccurred())

		Expect(cfg.RunBenchmark).To(BeTrue())
		Expect(cfg.Rates).To(Equal([]int{500, 750}))
		Expect(cfg.RunDuration).To(Equal(30 * time.Second))
		Expect(cfg.SettleDuration).To(Equal(3 * time.Second))
		Expect(cfg.SampleInterval).To(Equal(time.Second))
		Expect(cfg.MaxLossRatio).To(Equal(0.05))
		Expect(cfg.Loaders).To(Equal([]int{3, 5}))
		Expect(cfg.Ceiling).To(Equal(6000))
		Expect(cfg.Seed).To(BeEquivalentTo(42))
		Expect(cfg.LoadClientImage).To(Equal("image-registry.openshift-image-registry.svc:5000/openshift/cluster-logging-load-client:0.3"))
		Expect(cfg.ArtifactDir).To(Equal("/tmp/bench-artifacts"))
	})

	DescribeTable("RUN_BENCHMARK_TESTS is only true for the literal \"true\"",
		func(value string) {
			setEnv("RUN_BENCHMARK_TESTS", value)

			cfg, err := LoadConfig()
			Expect(err).ToNot(HaveOccurred())
			Expect(cfg.RunBenchmark).To(BeFalse(), "RunBenchmark: want false for %q", value)
		},
		Entry("1", "1"),
		Entry("TRUE", "TRUE"),
		Entry("yes", "yes"),
		Entry("false", "false"),
		Entry("empty", ""),
	)

	It("accepts boundary values", func() {
		setEnv("BENCHMARK_RUN_DURATION", "1s")
		setEnv("BENCHMARK_SETTLE_DURATION", "1s")
		setEnv("BENCHMARK_SAMPLE_INTERVAL", "1s")
		setEnv("BENCHMARK_MAX_LOSS_RATIO", "0")
		setEnv("BENCHMARK_CEILING", "0")
		setEnv("BENCHMARK_RATES", "1")
		setEnv("BENCHMARK_LOADERS", "1")
		_, err := LoadConfig()
		Expect(err).ToNot(HaveOccurred(), "LoadConfig() rejected boundary values")
	})

	DescribeTable("rejects invalid values and names the offending variable",
		func(envVar, value string) {
			setEnv(envVar, value)

			_, err := LoadConfig()
			Expect(err).To(HaveOccurred(), "LoadConfig() with %s=%q: want error", envVar, value)
			Expect(err.Error()).To(ContainSubstring(envVar))
		},
		Entry("duration", "BENCHMARK_RUN_DURATION", "abc"),
		Entry("rates", "BENCHMARK_RATES", "foo,x"),
		Entry("loaders", "BENCHMARK_LOADERS", "2,bar"),
		Entry("loss ratio", "BENCHMARK_MAX_LOSS_RATIO", "lots"),
		Entry("seed", "BENCHMARK_SEED", "one"),
		Entry("empty load client image", "BENCHMARK_LOAD_CLIENT_IMAGE", "  "),
		Entry("ceiling", "BENCHMARK_CEILING", "high"),
		Entry("settle duration", "BENCHMARK_SETTLE_DURATION", "soon"),
		Entry("sample interval", "BENCHMARK_SAMPLE_INTERVAL", "often"),
		// semantically invalid: would make a run vacuous or panic
		Entry("zero rate", "BENCHMARK_RATES", "1000,0"),
		Entry("negative rate", "BENCHMARK_RATES", "-5"),
		Entry("zero loaders", "BENCHMARK_LOADERS", "0"),
		Entry("negative loaders", "BENCHMARK_LOADERS", "2,-1"),
		Entry("zero run duration", "BENCHMARK_RUN_DURATION", "0s"),
		Entry("sub-second duration", "BENCHMARK_RUN_DURATION", "500ms"),
		Entry("negative settle", "BENCHMARK_SETTLE_DURATION", "-1s"),
		Entry("zero sample interval", "BENCHMARK_SAMPLE_INTERVAL", "0"),
		Entry("negative loss ratio", "BENCHMARK_MAX_LOSS_RATIO", "-0.1"),
		Entry("negative ceiling", "BENCHMARK_CEILING", "-100"),
	)
})

var regressionEnvVars = []string{
	"BENCHMARK_REGRESSION_RATE",
	"BENCHMARK_REGRESSION_REPS",
	"BENCHMARK_REGRESSION_TOLERANCE",
	"BENCHMARK_REGRESSION_SLOPE_TOLERANCE",
	"BENCHMARK_REGRESSION_VAR_TOLERANCE",
	"BENCHMARK_REGENERATE_BASELINE",
}

var _ = Describe("LoadConfig regression settings", func() {
	BeforeEach(func() {
		clearBenchmarkEnv()
		for _, name := range regressionEnvVars {
			setEnv(name, "")
			Expect(os.Unsetenv(name)).To(Succeed(), "unsetting %s", name)
		}
	})

	It("returns defaults when nothing is set", func() {
		cfg, err := LoadConfig()
		Expect(err).ToNot(HaveOccurred())
		Expect(cfg.RegressionRate).To(Equal(1000))
		Expect(cfg.RegressionReps).To(Equal(3))
		Expect(cfg.RegressionTolerance).To(Equal(0.15))
		Expect(cfg.RegressionSlopeTolerance).To(Equal(0.25))
		Expect(cfg.RegressionVarTolerance).To(Equal(3.0))
		Expect(cfg.RegenerateBaseline).To(BeFalse())
		Expect(cfg.Loaders).To(Equal(DefaultLoaders))
	})

	It("does not alias DefaultLoaders", func() {
		cfg, err := LoadConfig()
		Expect(err).ToNot(HaveOccurred())
		cfg.Loaders[0] = 999
		Expect(DefaultLoaders[0]).To(Equal(10))
	})

	It("honors overrides from the environment", func() {
		setEnv("BENCHMARK_REGRESSION_RATE", "2000")
		setEnv("BENCHMARK_REGRESSION_REPS", "5")
		setEnv("BENCHMARK_REGRESSION_TOLERANCE", "0.1")
		setEnv("BENCHMARK_REGRESSION_SLOPE_TOLERANCE", "0.5")
		setEnv("BENCHMARK_REGRESSION_VAR_TOLERANCE", "4")
		setEnv("BENCHMARK_REGENERATE_BASELINE", "true")
		cfg, err := LoadConfig()
		Expect(err).ToNot(HaveOccurred())
		Expect(cfg.RegressionRate).To(Equal(2000))
		Expect(cfg.RegressionReps).To(Equal(5))
		Expect(cfg.RegressionTolerance).To(Equal(0.1))
		Expect(cfg.RegressionSlopeTolerance).To(Equal(0.5))
		Expect(cfg.RegressionVarTolerance).To(Equal(4.0))
		Expect(cfg.RegenerateBaseline).To(BeTrue())
	})

	DescribeTable("BENCHMARK_REGENERATE_BASELINE is only true for the literal \"true\"",
		func(value string) {
			setEnv("BENCHMARK_REGENERATE_BASELINE", value)
			cfg, err := LoadConfig()
			Expect(err).ToNot(HaveOccurred())
			Expect(cfg.RegenerateBaseline).To(BeFalse())
		},
		Entry("1", "1"),
		Entry("TRUE", "TRUE"),
		Entry("empty", ""),
	)

	It("accepts boundary values", func() {
		setEnv("BENCHMARK_REGRESSION_RATE", "1")
		setEnv("BENCHMARK_REGRESSION_REPS", "1")
		setEnv("BENCHMARK_REGRESSION_TOLERANCE", "0")
		setEnv("BENCHMARK_REGRESSION_SLOPE_TOLERANCE", "0")
		setEnv("BENCHMARK_REGRESSION_VAR_TOLERANCE", "1")
		_, err := LoadConfig()
		Expect(err).ToNot(HaveOccurred())
	})

	DescribeTable("rejects invalid values and names the offending variable",
		func(envVar, value string) {
			setEnv(envVar, value)
			_, err := LoadConfig()
			Expect(err).To(HaveOccurred(), "LoadConfig() with %s=%q: want error", envVar, value)
			Expect(err.Error()).To(ContainSubstring(envVar))
		},
		Entry("rate not a number", "BENCHMARK_REGRESSION_RATE", "fast"),
		Entry("zero rate", "BENCHMARK_REGRESSION_RATE", "0"),
		Entry("negative rate", "BENCHMARK_REGRESSION_RATE", "-1"),
		Entry("reps not a number", "BENCHMARK_REGRESSION_REPS", "few"),
		Entry("zero reps", "BENCHMARK_REGRESSION_REPS", "0"),
		Entry("negative reps", "BENCHMARK_REGRESSION_REPS", "-3"),
		Entry("tolerance not a number", "BENCHMARK_REGRESSION_TOLERANCE", "tight"),
		Entry("negative tolerance", "BENCHMARK_REGRESSION_TOLERANCE", "-0.1"),
		Entry("NaN tolerance", "BENCHMARK_REGRESSION_TOLERANCE", "NaN"),
		Entry("negative slope tolerance", "BENCHMARK_REGRESSION_SLOPE_TOLERANCE", "-0.25"),
		Entry("infinite slope tolerance", "BENCHMARK_REGRESSION_SLOPE_TOLERANCE", "+Inf"),
		Entry("var tolerance not a number", "BENCHMARK_REGRESSION_VAR_TOLERANCE", "x"),
		Entry("zero var tolerance", "BENCHMARK_REGRESSION_VAR_TOLERANCE", "0"),
		Entry("var tolerance under 1", "BENCHMARK_REGRESSION_VAR_TOLERANCE", "0.5"),
	)
})
