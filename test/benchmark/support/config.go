package support

import (
	"fmt"
	"math"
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
	// RateStep and MaxRate extend the single-container ladder past Rates:
	// a node still lossless at the last rate keeps stepping up by RateStep
	// until it loses records or would exceed MaxRate
	// (BENCHMARK_RATE_STEP, BENCHMARK_MAX_RATE). A zero step stops at the
	// end of Rates.
	RateStep int
	MaxRate  int
	// SweepSafety is the fraction the horizontal and regression sweeps back
	// off from the measured ceiling (BENCHMARK_SWEEP_SAFETY, in [0, 1));
	// 0.2 sweeps at 80% of it.
	SweepSafety float64
	// MessageBytes pads the payload templates so each rendered log line is
	// about this many bytes (BENCHMARK_MESSAGE_BYTES); 0 leaves them unpadded
	// (about 108 bytes on average).
	MessageBytes int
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
	// OrderSeed seeds the shuffled loader-count order of horizontal sweeps
	// (BENCHMARK_ORDER_SEED). When unset a fresh seed is drawn per run; the
	// suites log and record it so a run can be replayed.
	OrderSeed int64
	// Nodes are the node names rungs run on, one rung per node at a time
	// (BENCHMARK_NODES). Empty means every ready, schedulable worker.
	Nodes []string
	// LoadClientImage is the cluster-logging-load-client image run by the
	// loader containers (BENCHMARK_LOAD_CLIENT_IMAGE).
	LoadClientImage string

	// RegressionRate is the fixed-load rung rate (lps) of the regression suite.
	RegressionRate int
	// RegressionReps is how many times the fixed rung is repeated; the median
	// is taken.
	RegressionReps int
	// RegressionTolerance is the fixed-rung cpu/mem tolerance (fraction).
	RegressionTolerance float64
	// RegressionSlopeTolerance is the curve slope tolerance (fraction).
	RegressionSlopeTolerance float64
	// RegressionVarTolerance is the residual-variance ratio limit (>= 1).
	RegressionVarTolerance float64
	// RegenerateBaseline is true only when BENCHMARK_REGENERATE_BASELINE is
	// exactly "true": the regression suite rewrites the baseline artifact
	// instead of gating against it.
	RegenerateBaseline bool

	// EnvFile is the settings file that was read ("" when none), and
	// EnvFileSettings the KEY=VALUE settings from it that took effect (the
	// environment overrides the file).
	EnvFile         string
	EnvFileSettings []string
}

// DefaultLoadClientImage is the loader image. It must be built from a
// cluster-logging-load-client that includes both the config payload feature
// (PR #47) and the --web-listen-address flag: pod containers share one
// network namespace, so the loaders disable the client's metrics listener.
// :latest tracks those once merged; pin a release tag when one is cut.
const DefaultLoadClientImage = "quay.io/openshift-logging/cluster-logging-load-client:latest"

// DefaultLoaders are the default horizontal loader counts; the regression
// baseline is always generated at these counts.
var DefaultLoaders = []int{10, 20, 30, 40, 50, 60, 70, 80}

// LoadConfig reads the benchmark configuration from the environment.
// Invalid values produce an error naming the offending variable. Values that
// would make a run vacuous are rejected too: non-positive rate or loader
// entries, durations/intervals under 1s, a negative loss ratio or ceiling.
func LoadConfig() (Config, error) {
	fileSettings, envFile, err := loadEnvFile()
	if err != nil {
		return Config{}, err
	}
	lookup, used, unknown := settingsLookup(fileSettings)

	cfg := Config{
		RunBenchmark:    os.Getenv("RUN_BENCHMARK_TESTS") == "true",
		Rates:           []int{1000, 2000, 3000, 4000, 5000, 6000, 7000, 8000, 10000, 12000, 14000, 16000},
		RateStep:        2000,
		MaxRate:         40000,
		SweepSafety:     0.2,
		MessageBytes:    512,
		RunDuration:     2 * time.Minute,
		SettleDuration:  15 * time.Second,
		SampleInterval:  5 * time.Second,
		MaxLossRatio:    0.01,
		Loaders:         append([]int(nil), DefaultLoaders...),
		Seed:            1,
		OrderSeed:       NewOrderSeed(),
		LoadClientImage: DefaultLoadClientImage,
		ArtifactDir:     defaultArtifactDir(),

		RegressionRate:           1000,
		RegressionReps:           3,
		RegressionTolerance:      0.15,
		RegressionSlopeTolerance: 0.25,
		RegressionVarTolerance:   3,
		RegenerateBaseline:       os.Getenv("BENCHMARK_REGENERATE_BASELINE") == "true",
	}

	if v, ok := lookup("BENCHMARK_RATES"); ok {
		if cfg.Rates, err = parseInts("BENCHMARK_RATES", v); err != nil {
			return Config{}, err
		}
	}
	if v, ok := lookup("BENCHMARK_RATE_STEP"); ok {
		if cfg.RateStep, err = strconv.Atoi(strings.TrimSpace(v)); err != nil {
			return Config{}, fmt.Errorf("BENCHMARK_RATE_STEP: invalid integer %q: %w", v, err)
		}
		if cfg.RateStep < 0 {
			return Config{}, fmt.Errorf("BENCHMARK_RATE_STEP: must not be negative, got %q", v)
		}
	}
	if v, ok := lookup("BENCHMARK_MAX_RATE"); ok {
		if cfg.MaxRate, err = parsePositiveInt("BENCHMARK_MAX_RATE", v); err != nil {
			return Config{}, err
		}
	}
	if v, ok := lookup("BENCHMARK_SWEEP_SAFETY"); ok {
		if cfg.SweepSafety, err = parseFloatAtLeast("BENCHMARK_SWEEP_SAFETY", v, 0); err != nil {
			return Config{}, err
		}
		if cfg.SweepSafety >= 1 {
			return Config{}, fmt.Errorf("BENCHMARK_SWEEP_SAFETY: must be below 1, got %q", v)
		}
	}
	if v, ok := lookup("BENCHMARK_MESSAGE_BYTES"); ok {
		if cfg.MessageBytes, err = strconv.Atoi(strings.TrimSpace(v)); err != nil {
			return Config{}, fmt.Errorf("BENCHMARK_MESSAGE_BYTES: invalid integer %q: %w", v, err)
		}
		if cfg.MessageBytes < 0 {
			return Config{}, fmt.Errorf("BENCHMARK_MESSAGE_BYTES: must not be negative, got %q", v)
		}
	}
	if v, ok := lookup("BENCHMARK_LOADERS"); ok {
		if cfg.Loaders, err = parseInts("BENCHMARK_LOADERS", v); err != nil {
			return Config{}, err
		}
	}
	if v, ok := lookup("BENCHMARK_RUN_DURATION"); ok {
		if cfg.RunDuration, err = parseDuration("BENCHMARK_RUN_DURATION", v); err != nil {
			return Config{}, err
		}
	}
	if v, ok := lookup("BENCHMARK_SETTLE_DURATION"); ok {
		if cfg.SettleDuration, err = parseDuration("BENCHMARK_SETTLE_DURATION", v); err != nil {
			return Config{}, err
		}
	}
	if v, ok := lookup("BENCHMARK_SAMPLE_INTERVAL"); ok {
		if cfg.SampleInterval, err = parseDuration("BENCHMARK_SAMPLE_INTERVAL", v); err != nil {
			return Config{}, err
		}
	}
	if v, ok := lookup("BENCHMARK_MAX_LOSS_RATIO"); ok {
		if cfg.MaxLossRatio, err = strconv.ParseFloat(v, 64); err != nil {
			return Config{}, fmt.Errorf("BENCHMARK_MAX_LOSS_RATIO: invalid float %q: %w", v, err)
		}
		if cfg.MaxLossRatio < 0 {
			return Config{}, fmt.Errorf("BENCHMARK_MAX_LOSS_RATIO: must not be negative, got %q", v)
		}
	}
	if v, ok := lookup("BENCHMARK_CEILING"); ok {
		if cfg.Ceiling, err = strconv.Atoi(v); err != nil {
			return Config{}, fmt.Errorf("BENCHMARK_CEILING: invalid integer %q: %w", v, err)
		}
		if cfg.Ceiling < 0 {
			return Config{}, fmt.Errorf("BENCHMARK_CEILING: must not be negative, got %q", v)
		}
	}
	if v, ok := lookup("BENCHMARK_SEED"); ok {
		if cfg.Seed, err = strconv.ParseInt(v, 10, 64); err != nil {
			return Config{}, fmt.Errorf("BENCHMARK_SEED: invalid integer %q: %w", v, err)
		}
	}
	if v, ok := lookup("BENCHMARK_ORDER_SEED"); ok {
		if cfg.OrderSeed, err = strconv.ParseInt(strings.TrimSpace(v), 10, 64); err != nil {
			return Config{}, fmt.Errorf("BENCHMARK_ORDER_SEED: invalid integer %q: %w", v, err)
		}
	}
	if v, ok := lookup("BENCHMARK_NODES"); ok {
		for _, part := range strings.Split(v, ",") {
			name := strings.TrimSpace(part)
			if name == "" {
				return Config{}, fmt.Errorf("BENCHMARK_NODES: empty node name in list %q", v)
			}
			cfg.Nodes = append(cfg.Nodes, name)
		}
	}
	if v, ok := lookup("BENCHMARK_LOAD_CLIENT_IMAGE"); ok {
		if strings.TrimSpace(v) == "" {
			return Config{}, fmt.Errorf("BENCHMARK_LOAD_CLIENT_IMAGE: must not be empty")
		}
		cfg.LoadClientImage = strings.TrimSpace(v)
	}
	if v, ok := os.LookupEnv("ARTIFACT_DIR"); ok {
		cfg.ArtifactDir = v
	}
	if v, ok := lookup("BENCHMARK_REGRESSION_RATE"); ok {
		if cfg.RegressionRate, err = parsePositiveInt("BENCHMARK_REGRESSION_RATE", v); err != nil {
			return Config{}, err
		}
	}
	if v, ok := lookup("BENCHMARK_REGRESSION_REPS"); ok {
		if cfg.RegressionReps, err = parsePositiveInt("BENCHMARK_REGRESSION_REPS", v); err != nil {
			return Config{}, err
		}
	}
	if v, ok := lookup("BENCHMARK_REGRESSION_TOLERANCE"); ok {
		if cfg.RegressionTolerance, err = parseFloatAtLeast("BENCHMARK_REGRESSION_TOLERANCE", v, 0); err != nil {
			return Config{}, err
		}
	}
	if v, ok := lookup("BENCHMARK_REGRESSION_SLOPE_TOLERANCE"); ok {
		if cfg.RegressionSlopeTolerance, err = parseFloatAtLeast("BENCHMARK_REGRESSION_SLOPE_TOLERANCE", v, 0); err != nil {
			return Config{}, err
		}
	}
	if v, ok := lookup("BENCHMARK_REGRESSION_VAR_TOLERANCE"); ok {
		// A ratio limit under 1 would fail a run exactly as noisy as the
		// baseline, so it is rejected.
		if cfg.RegressionVarTolerance, err = parseFloatAtLeast("BENCHMARK_REGRESSION_VAR_TOLERANCE", v, 1); err != nil {
			return Config{}, err
		}
	}

	if bad := unknown(); len(bad) > 0 {
		return Config{}, fmt.Errorf("settings file %s: unknown settings %v (misspelled, or not a benchmark setting)", envFile, bad)
	}
	cfg.EnvFile = envFile
	cfg.EnvFileSettings = used()

	return cfg, nil
}

// repoRoot is the repository root, derived from this source file's location so
// the result is the same regardless of the working directory the suite runs
// from.
func repoRoot() string {
	_, file, _, _ := runtime.Caller(0)
	// file is <repo>/test/benchmark/support/config.go
	return filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(file))))
}

// defaultArtifactDir is <repo-root>/test-output.
func defaultArtifactDir() string {
	return filepath.Join(repoRoot(), "test-output")
}

// BaselinePath is the committed regression baseline,
// <repo-root>/test/benchmark/baseline/viaq-v1.json, anchored like the default
// ArtifactDir so every suite resolves the same file.
func BaselinePath() string {
	return filepath.Join(repoRoot(), "test", "benchmark", "baseline", "viaq-v1.json")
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

func parsePositiveInt(name, value string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return 0, fmt.Errorf("%s: invalid integer %q: %w", name, value, err)
	}
	if n <= 0 {
		return 0, fmt.Errorf("%s: must be positive, got %q", name, value)
	}
	return n, nil
}

func parseFloatAtLeast(name, value string, minimum float64) (float64, error) {
	f, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil {
		return 0, fmt.Errorf("%s: invalid float %q: %w", name, value, err)
	}
	if math.IsNaN(f) || math.IsInf(f, 0) || f < minimum {
		return 0, fmt.Errorf("%s: must be a finite number >= %g, got %q", name, minimum, value)
	}
	return f, nil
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
