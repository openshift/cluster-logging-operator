package support

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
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
	"BENCHMARK_SEED",
	"ARTIFACT_DIR",
}

// clearBenchmarkEnv unsets every benchmark env var for the duration of the test.
func clearBenchmarkEnv(t *testing.T) {
	t.Helper()
	for _, name := range benchmarkEnvVars {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatalf("unsetting %s: %v", name, err)
		}
	}
}

func TestLoadConfigDefaults(t *testing.T) {
	clearBenchmarkEnv(t)

	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() returned error: %v", err)
	}

	if cfg.RunBenchmark {
		t.Error("RunBenchmark: want false when RUN_BENCHMARK_TESTS is unset")
	}
	if want := []int{1000, 2000, 4000, 8000, 16000}; !reflect.DeepEqual(cfg.Rates, want) {
		t.Errorf("Rates: want %v, got %v", want, cfg.Rates)
	}
	if cfg.RunDuration != 2*time.Minute {
		t.Errorf("RunDuration: want 2m, got %v", cfg.RunDuration)
	}
	if cfg.SettleDuration != 15*time.Second {
		t.Errorf("SettleDuration: want 15s, got %v", cfg.SettleDuration)
	}
	if cfg.SampleInterval != 5*time.Second {
		t.Errorf("SampleInterval: want 5s, got %v", cfg.SampleInterval)
	}
	if cfg.MaxLossRatio != 0.01 {
		t.Errorf("MaxLossRatio: want 0.01, got %v", cfg.MaxLossRatio)
	}
	if want := []int{2, 4, 8}; !reflect.DeepEqual(cfg.Loaders, want) {
		t.Errorf("Loaders: want %v, got %v", want, cfg.Loaders)
	}
	if cfg.Ceiling != 0 {
		t.Errorf("Ceiling: want 0 (unset), got %d", cfg.Ceiling)
	}
	if cfg.Seed != 1 {
		t.Errorf("Seed: want 1, got %d", cfg.Seed)
	}
	if cfg.CorpusSize != 2000 {
		t.Errorf("CorpusSize: want 2000, got %d", cfg.CorpusSize)
	}
	if !filepath.IsAbs(cfg.ArtifactDir) {
		t.Errorf("ArtifactDir: want absolute path, got %q", cfg.ArtifactDir)
	}
	if !strings.HasSuffix(cfg.ArtifactDir, string(filepath.Separator)+"test-output") {
		t.Errorf("ArtifactDir: want suffix /test-output, got %q", cfg.ArtifactDir)
	}
}

func TestLoadConfigOverrides(t *testing.T) {
	clearBenchmarkEnv(t)
	t.Setenv("RUN_BENCHMARK_TESTS", "true")
	t.Setenv("BENCHMARK_RATES", "500,750")
	t.Setenv("BENCHMARK_RUN_DURATION", "30s")
	t.Setenv("BENCHMARK_SETTLE_DURATION", "3s")
	t.Setenv("BENCHMARK_SAMPLE_INTERVAL", "1s")
	t.Setenv("BENCHMARK_MAX_LOSS_RATIO", "0.05")
	t.Setenv("BENCHMARK_LOADERS", "3,5")
	t.Setenv("BENCHMARK_CEILING", "6000")
	t.Setenv("BENCHMARK_SEED", "42")
	t.Setenv("ARTIFACT_DIR", "/tmp/bench-artifacts")

	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() returned error: %v", err)
	}

	if !cfg.RunBenchmark {
		t.Error("RunBenchmark: want true")
	}
	if want := []int{500, 750}; !reflect.DeepEqual(cfg.Rates, want) {
		t.Errorf("Rates: want %v, got %v", want, cfg.Rates)
	}
	if cfg.RunDuration != 30*time.Second {
		t.Errorf("RunDuration: want 30s, got %v", cfg.RunDuration)
	}
	if cfg.SettleDuration != 3*time.Second {
		t.Errorf("SettleDuration: want 3s, got %v", cfg.SettleDuration)
	}
	if cfg.SampleInterval != time.Second {
		t.Errorf("SampleInterval: want 1s, got %v", cfg.SampleInterval)
	}
	if cfg.MaxLossRatio != 0.05 {
		t.Errorf("MaxLossRatio: want 0.05, got %v", cfg.MaxLossRatio)
	}
	if want := []int{3, 5}; !reflect.DeepEqual(cfg.Loaders, want) {
		t.Errorf("Loaders: want %v, got %v", want, cfg.Loaders)
	}
	if cfg.Ceiling != 6000 {
		t.Errorf("Ceiling: want 6000, got %d", cfg.Ceiling)
	}
	if cfg.Seed != 42 {
		t.Errorf("Seed: want 42, got %d", cfg.Seed)
	}
	if cfg.ArtifactDir != "/tmp/bench-artifacts" {
		t.Errorf("ArtifactDir: want /tmp/bench-artifacts, got %q", cfg.ArtifactDir)
	}
}

func TestLoadConfigRunBenchmarkOnlyLiteralTrue(t *testing.T) {
	for _, value := range []string{"1", "TRUE", "yes", "false", ""} {
		t.Run(value, func(t *testing.T) {
			clearBenchmarkEnv(t)
			t.Setenv("RUN_BENCHMARK_TESTS", value)

			cfg, err := LoadConfig()
			if err != nil {
				t.Fatalf("LoadConfig() returned error: %v", err)
			}
			if cfg.RunBenchmark {
				t.Errorf("RunBenchmark: want false for %q", value)
			}
		})
	}
}

func TestLoadConfigAcceptsBoundaryValues(t *testing.T) {
	clearBenchmarkEnv(t)
	t.Setenv("BENCHMARK_RUN_DURATION", "1s")
	t.Setenv("BENCHMARK_SETTLE_DURATION", "1s")
	t.Setenv("BENCHMARK_SAMPLE_INTERVAL", "1s")
	t.Setenv("BENCHMARK_MAX_LOSS_RATIO", "0")
	t.Setenv("BENCHMARK_CEILING", "0")
	t.Setenv("BENCHMARK_RATES", "1")
	t.Setenv("BENCHMARK_LOADERS", "1")
	if _, err := LoadConfig(); err != nil {
		t.Fatalf("LoadConfig() rejected boundary values: %v", err)
	}
}

func TestLoadConfigRejectsInvalid(t *testing.T) {
	cases := map[string]struct {
		envVar string
		value  string
	}{
		"duration":        {"BENCHMARK_RUN_DURATION", "abc"},
		"rates":           {"BENCHMARK_RATES", "foo,x"},
		"loaders":         {"BENCHMARK_LOADERS", "2,bar"},
		"loss ratio":      {"BENCHMARK_MAX_LOSS_RATIO", "lots"},
		"seed":            {"BENCHMARK_SEED", "one"},
		"ceiling":         {"BENCHMARK_CEILING", "high"},
		"settle duration": {"BENCHMARK_SETTLE_DURATION", "soon"},
		"sample interval": {"BENCHMARK_SAMPLE_INTERVAL", "often"},
		// semantically invalid: would make a run vacuous or panic
		"zero rate":            {"BENCHMARK_RATES", "1000,0"},
		"negative rate":        {"BENCHMARK_RATES", "-5"},
		"zero loaders":         {"BENCHMARK_LOADERS", "0"},
		"negative loaders":     {"BENCHMARK_LOADERS", "2,-1"},
		"zero run duration":    {"BENCHMARK_RUN_DURATION", "0s"},
		"sub-second duration":  {"BENCHMARK_RUN_DURATION", "500ms"},
		"negative settle":      {"BENCHMARK_SETTLE_DURATION", "-1s"},
		"zero sample interval": {"BENCHMARK_SAMPLE_INTERVAL", "0"},
		"negative loss ratio":  {"BENCHMARK_MAX_LOSS_RATIO", "-0.1"},
		"negative ceiling":     {"BENCHMARK_CEILING", "-100"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			clearBenchmarkEnv(t)
			t.Setenv(tc.envVar, tc.value)

			_, err := LoadConfig()
			if err == nil {
				t.Fatalf("LoadConfig() with %s=%q: want error, got nil", tc.envVar, tc.value)
			}
			if !strings.Contains(err.Error(), tc.envVar) {
				t.Errorf("error %q does not name %s", err, tc.envVar)
			}
		})
	}
}
