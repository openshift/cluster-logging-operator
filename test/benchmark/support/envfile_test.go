package support

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("ParseEnvFile", func() {
	It("reads KEY=VALUE settings, skipping comments and blank lines", func() {
		got, err := ParseEnvFile(`
# a comment
BENCHMARK_RATES=1000,2000
  export BENCHMARK_MESSAGE_BYTES = 256
BENCHMARK_NODES="ip-a, ip-b"
BENCHMARK_SEED='7'
`)
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(Equal(map[string]string{
			"BENCHMARK_RATES":         "1000,2000",
			"BENCHMARK_MESSAGE_BYTES": "256",
			"BENCHMARK_NODES":         "ip-a, ip-b",
			"BENCHMARK_SEED":          "7",
		}))
	})

	It("returns no settings for a file of comments only", func() {
		got, err := ParseEnvFile("# BENCHMARK_RATES=1000\n\n")
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(BeEmpty())
	})

	DescribeTable("rejects lines that are not benchmark tuning settings",
		func(content, want string) {
			_, err := ParseEnvFile(content)
			Expect(err).To(MatchError(ContainSubstring(want)))
		},
		Entry("no equals sign", "BENCHMARK_RATES\n", "line 1"),
		Entry("not a BENCHMARK_ setting", "ARTIFACT_DIR=/tmp\n", "only BENCHMARK_*"),
		Entry("lowercase key", "benchmark_rates=1\n", "only BENCHMARK_*"),
		Entry("the run gate", "RUN_BENCHMARK_TESTS=true\n", "only BENCHMARK_*"),
		Entry("regenerate mode", "BENCHMARK_REGENERATE_BASELINE=true\n", "set it in the environment"),
		Entry("the file pointer itself", "BENCHMARK_ENV_FILE=/tmp/x\n", "set it in the environment"),
		Entry("a duplicate", "BENCHMARK_SEED=1\nBENCHMARK_SEED=2\n", "line 2: BENCHMARK_SEED set twice"),
	)
})

var _ = Describe("LoadConfig with a settings file", func() {
	write := func(content string) string {
		p := filepath.Join(GinkgoT().TempDir(), "benchmark.env")
		Expect(os.WriteFile(p, []byte(content), 0o644)).To(Succeed())
		return p
	}

	BeforeEach(func() {
		clearBenchmarkEnv()
	})

	It("applies settings from the file named by BENCHMARK_ENV_FILE", func() {
		p := write("BENCHMARK_RATES=500,750\nBENCHMARK_MESSAGE_BYTES=256\n")
		setEnv("BENCHMARK_ENV_FILE", p)
		cfg, err := LoadConfig()
		Expect(err).ToNot(HaveOccurred())
		Expect(cfg.Rates).To(Equal([]int{500, 750}))
		Expect(cfg.MessageBytes).To(Equal(256))
		Expect(cfg.EnvFile).To(Equal(p))
		Expect(cfg.EnvFileSettings).To(Equal([]string{"BENCHMARK_MESSAGE_BYTES=256", "BENCHMARK_RATES=500,750"}))
	})

	It("lets the environment override the file", func() {
		setEnv("BENCHMARK_ENV_FILE", write("BENCHMARK_RATES=500,750\n"))
		setEnv("BENCHMARK_RATES", "9000")
		cfg, err := LoadConfig()
		Expect(err).ToNot(HaveOccurred())
		Expect(cfg.Rates).To(Equal([]int{9000}))
		Expect(cfg.EnvFileSettings).To(BeEmpty(), "an overridden file setting was not applied")
	})

	It("validates file values like environment values, naming the file", func() {
		p := write("BENCHMARK_MESSAGE_BYTES=-1\n")
		setEnv("BENCHMARK_ENV_FILE", p)
		_, err := LoadConfig()
		Expect(err).To(MatchError(ContainSubstring("BENCHMARK_MESSAGE_BYTES")))
	})

	It("rejects a misspelled or unsupported setting", func() {
		setEnv("BENCHMARK_ENV_FILE", write("BENCHMARK_RATE=1000\n"))
		_, err := LoadConfig()
		Expect(err).To(MatchError(And(ContainSubstring("unknown settings"), ContainSubstring("BENCHMARK_RATE"))))
	})

	It("reports a syntax error with the file name", func() {
		p := write("RUN_BENCHMARK_TESTS=true\n")
		setEnv("BENCHMARK_ENV_FILE", p)
		_, err := LoadConfig()
		Expect(err).To(MatchError(ContainSubstring(p)))
	})

	It("fails when an explicitly named file does not exist", func() {
		setEnv("BENCHMARK_ENV_FILE", filepath.Join(GinkgoT().TempDir(), "absent.env"))
		_, err := LoadConfig()
		Expect(err).To(MatchError(ContainSubstring("BENCHMARK_ENV_FILE")))
	})

	It("ignores a missing default file", func() {
		saved := defaultEnvFilePath
		defaultEnvFilePath = func() string { return filepath.Join(GinkgoT().TempDir(), "absent.env") }
		DeferCleanup(func() { defaultEnvFilePath = saved })
		Expect(os.Unsetenv("BENCHMARK_ENV_FILE")).To(Succeed())
		cfg, err := LoadConfig()
		Expect(err).ToNot(HaveOccurred())
		Expect(cfg.EnvFile).To(BeEmpty())
	})

	It("parses the committed settings file", func() {
		data, err := os.ReadFile(DefaultEnvFilePath())
		Expect(err).ToNot(HaveOccurred(), "test/benchmark/benchmark.env must exist")
		_, err = ParseEnvFile(string(data))
		Expect(err).ToNot(HaveOccurred())
	})
})
