package support

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Config holds the benchmark settings read from BENCHMARK_* and related
// environment variables. Every field has a default so the suites run with no
// environment set beyond RUN_BENCHMARK_TESTS.
type Config struct {
	// RunBenchmark is true only when RUN_BENCHMARK_TESTS is exactly "true".
	RunBenchmark bool
	// Rates are the offered log rates (records/second) to sweep.
	Rates []int
	// RunDuration is how long each rate is driven.
	RunDuration time.Duration
	// SettleDuration is the pause after a run before results are sampled.
	SettleDuration time.Duration
	// SampleInterval is the metrics sampling period during a run.
	SampleInterval time.Duration
	// MaxLossRatio is the tolerated fraction of lost records per rate.
	MaxLossRatio float64
	// Loaders are the loader-replica counts to sweep.
	Loaders []int
	// Ceiling is an explicit rate ceiling; 0 means unset.
	Ceiling int
	// ArtifactDir is the absolute directory where results are written.
	ArtifactDir string
	// Seed seeds deterministic payload generation.
	Seed int64
	// CorpusSize is the number of payload lines in the generated corpus.
	CorpusSize int
}

// LoadConfig reads the benchmark configuration from the environment.
// Invalid values produce an error naming the offending variable. Values that
// would make a run vacuous are rejected too: non-positive rate or loader
// entries, durations/intervals under 1s, a negative loss ratio or ceiling.
func LoadConfig() (Config, error) {
	cfg := Config{
		RunBenchmark:   os.Getenv("RUN_BENCHMARK_TESTS") == "true",
		Rates:          []int{1000, 2000, 4000, 8000, 16000},
		RunDuration:    2 * time.Minute,
		SettleDuration: 15 * time.Second,
		SampleInterval: 5 * time.Second,
		MaxLossRatio:   0.01,
		Loaders:        []int{10, 20, 30, 40, 50, 60, 70, 80},
		Seed:           1,
		CorpusSize:     2000,
		ArtifactDir:    defaultArtifactDir(),
	}

	var err error
	if v, ok := os.LookupEnv("BENCHMARK_RATES"); ok {
		if cfg.Rates, err = parseInts("BENCHMARK_RATES", v); err != nil {
			return Config{}, err
		}
	}
	if v, ok := os.LookupEnv("BENCHMARK_LOADERS"); ok {
		if cfg.Loaders, err = parseInts("BENCHMARK_LOADERS", v); err != nil {
			return Config{}, err
		}
	}
	if v, ok := os.LookupEnv("BENCHMARK_RUN_DURATION"); ok {
		if cfg.RunDuration, err = parseDuration("BENCHMARK_RUN_DURATION", v); err != nil {
			return Config{}, err
		}
	}
	if v, ok := os.LookupEnv("BENCHMARK_SETTLE_DURATION"); ok {
		if cfg.SettleDuration, err = parseDuration("BENCHMARK_SETTLE_DURATION", v); err != nil {
			return Config{}, err
		}
	}
	if v, ok := os.LookupEnv("BENCHMARK_SAMPLE_INTERVAL"); ok {
		if cfg.SampleInterval, err = parseDuration("BENCHMARK_SAMPLE_INTERVAL", v); err != nil {
			return Config{}, err
		}
	}
	if v, ok := os.LookupEnv("BENCHMARK_MAX_LOSS_RATIO"); ok {
		if cfg.MaxLossRatio, err = strconv.ParseFloat(v, 64); err != nil {
			return Config{}, fmt.Errorf("BENCHMARK_MAX_LOSS_RATIO: invalid float %q: %w", v, err)
		}
		if cfg.MaxLossRatio < 0 {
			return Config{}, fmt.Errorf("BENCHMARK_MAX_LOSS_RATIO: must not be negative, got %q", v)
		}
	}
	if v, ok := os.LookupEnv("BENCHMARK_CEILING"); ok {
		if cfg.Ceiling, err = strconv.Atoi(v); err != nil {
			return Config{}, fmt.Errorf("BENCHMARK_CEILING: invalid integer %q: %w", v, err)
		}
		if cfg.Ceiling < 0 {
			return Config{}, fmt.Errorf("BENCHMARK_CEILING: must not be negative, got %q", v)
		}
	}
	if v, ok := os.LookupEnv("BENCHMARK_SEED"); ok {
		if cfg.Seed, err = strconv.ParseInt(v, 10, 64); err != nil {
			return Config{}, fmt.Errorf("BENCHMARK_SEED: invalid integer %q: %w", v, err)
		}
	}
	if v, ok := os.LookupEnv("ARTIFACT_DIR"); ok {
		cfg.ArtifactDir = v
	}

	return cfg, nil
}

// defaultArtifactDir anchors <repo-root>/test-output to this source file so the
// result is the same regardless of the working directory the suite runs from.
func defaultArtifactDir() string {
	_, file, _, _ := runtime.Caller(0)
	// file is <repo>/test/benchmark/support/config.go
	repoRoot := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(file))))
	return filepath.Join(repoRoot, "test-output")
}

// minDuration is the smallest accepted duration/interval setting.
const minDuration = time.Second

func parseDuration(name, value string) (time.Duration, error) {
	d, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("%s: invalid duration %q: %w", name, value, err)
	}
	if d < minDuration {
		return 0, fmt.Errorf("%s: must be at least %s, got %q", name, minDuration, value)
	}
	return d, nil
}

func parseInts(name, value string) ([]int, error) {
	parts := strings.Split(value, ",")
	ints := make([]int, 0, len(parts))
	for _, part := range parts {
		n, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil {
			return nil, fmt.Errorf("%s: invalid integer %q in list %q: %w", name, part, value, err)
		}
		if n <= 0 {
			return nil, fmt.Errorf("%s: entries must be positive, got %d in list %q", name, n, value)
		}
		ints = append(ints, n)
	}
	return ints, nil
}
