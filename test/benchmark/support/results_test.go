package support

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestComputeLossRatio(t *testing.T) {
	tests := []struct {
		name           string
		sent, received int
		want           float64
	}{
		{"nothing sent", 0, 0, 0},
		{"one percent lost", 100, 99, 0.01},
		{"nothing lost", 100, 100, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ComputeLossRatio(tt.sent, tt.received); got != tt.want {
				t.Errorf("ComputeLossRatio(%d, %d) = %v, want %v", tt.sent, tt.received, got, tt.want)
			}
		})
	}
}

func TestComputeCeiling(t *testing.T) {
	rungs := []RungResult{
		{Rate: 1000, LossRatio: 0},
		{Rate: 2000, LossRatio: 0},
		{Rate: 4000, LossRatio: 0.02},
		{Rate: 8000, LossRatio: 0.5},
	}
	if got := ComputeCeiling(rungs, 0.01); got != 2000 {
		t.Errorf("ComputeCeiling(maxLoss=0.01) = %d, want 2000", got)
	}

	failing := []RungResult{
		{Rate: 1000, LossRatio: 0.1},
		{Rate: 2000, LossRatio: 0.2},
	}
	if got := ComputeCeiling(failing, 0.01); got != 0 {
		t.Errorf("ComputeCeiling(all failing) = %d, want 0", got)
	}
	if got := ComputeCeiling(nil, 0.01); got != 0 {
		t.Errorf("ComputeCeiling(no rungs) = %d, want 0", got)
	}
}

func TestSuiteResultRoundTrip(t *testing.T) {
	dir := t.TempDir()
	want := SuiteResult{
		Suite:          "singlecontainer",
		Timestamp:      time.Date(2026, 11, 27, 10, 30, 0, 0, time.UTC),
		Seed:           42,
		ClusterVersion: "4.20.0",
		Rungs: []RungResult{
			{
				Loaders:       2,
				Rate:          1000,
				Sent:          120000,
				SentEstimated: true,
				Received:      120000,
				Throughput:    1000,
				LossRatio:     0,
				Resources: ResourceStats{
					Samples:   24,
					MeanCores: 0.25,
					PeakCores: 0.4,
					MeanBytes: 1.5e8,
					PeakBytes: 2e8,
					Source:    "metrics-server",
				},
			},
		},
		Ceiling: 1000,
	}

	path, err := want.Write(dir)
	if err != nil {
		t.Fatalf("Write() error: %v", err)
	}
	if wantPath := filepath.Join(dir, "benchmark", "singlecontainer-results.json"); path != wantPath {
		t.Errorf("Write() path = %q, want %q", path, wantPath)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("expected artifact at %q: %v", path, err)
	}

	got, err := LoadSuiteResult(path)
	if err != nil {
		t.Fatalf("LoadSuiteResult() error: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("round trip mismatch:\n got: %+v\nwant: %+v", got, want)
	}
}

func TestResolveCeiling(t *testing.T) {
	dir := t.TempDir()
	artifact := SuiteResult{Suite: "singlecontainer", Ceiling: 4000}
	written, err := artifact.Write(dir)
	if err != nil {
		t.Fatalf("Write() error: %v", err)
	}

	t.Run("env wins over artifact", func(t *testing.T) {
		got, err := ResolveCeiling(2000, written)
		if err != nil {
			t.Fatalf("ResolveCeiling() error: %v", err)
		}
		if got != 2000 {
			t.Errorf("ResolveCeiling(2000, ...) = %d, want 2000", got)
		}
	})

	t.Run("artifact used when env unset", func(t *testing.T) {
		got, err := ResolveCeiling(0, written)
		if err != nil {
			t.Fatalf("ResolveCeiling() error: %v", err)
		}
		if got != 4000 {
			t.Errorf("ResolveCeiling(0, artifact) = %d, want 4000", got)
		}
	})

	t.Run("missing artifact and env unset is an error", func(t *testing.T) {
		missingPath := filepath.Join(t.TempDir(), "benchmark", "singlecontainer-results.json")
		_, err := ResolveCeiling(0, missingPath)
		if err == nil {
			t.Fatal("ResolveCeiling(0, missing) returned nil error")
		}
		if !strings.Contains(err.Error(), "BENCHMARK_CEILING") {
			t.Errorf("error %q does not mention BENCHMARK_CEILING", err)
		}
		if !strings.Contains(err.Error(), "singlecontainer") {
			t.Errorf("error %q does not mention running singlecontainer first", err)
		}
	})

	t.Run("artifact with zero ceiling and env unset is an error", func(t *testing.T) {
		zeroPath, err := SuiteResult{Suite: "singlecontainer", Ceiling: 0}.Write(t.TempDir())
		if err != nil {
			t.Fatalf("Write() error: %v", err)
		}
		_, err = ResolveCeiling(0, zeroPath)
		if err == nil {
			t.Fatal("ResolveCeiling(0, zero-ceiling artifact) returned nil error")
		}
		if !strings.Contains(err.Error(), "BENCHMARK_CEILING") {
			t.Errorf("error %q does not mention BENCHMARK_CEILING", err)
		}
	})
}

func TestSummary(t *testing.T) {
	r := SuiteResult{
		Suite: "singlecontainer",
		Rungs: []RungResult{
			{Loaders: 2, Rate: 1000, Sent: 1000, Received: 1000, Throughput: 1000, LossRatio: 0,
				Resources: ResourceStats{MeanCores: 0.1, PeakCores: 0.2, MeanBytes: 1 << 20, PeakBytes: 2 << 20}},
			{Loaders: 2, Rate: 2000, Sent: 2000, Received: 1990, Throughput: 1990, LossRatio: 0.005,
				Resources: ResourceStats{MeanCores: 0.3, PeakCores: 0.5, MeanBytes: 3 << 20, PeakBytes: 4 << 20}},
			{Loaders: 2, Rate: 4000, Sent: 4000, Received: 3000, Throughput: 3000, LossRatio: 0.25,
				Resources: ResourceStats{MeanCores: 0.9, PeakCores: 1.2, MeanBytes: 5 << 20, PeakBytes: 6 << 20}},
		},
		Ceiling: 2000,
	}

	out := r.Summary()
	for _, header := range []string{"Loaders", "Rate", "Sent", "Received", "Throughput", "Loss", "CPU", "Mem"} {
		if !strings.Contains(out, header) {
			t.Errorf("Summary() missing header %q:\n%s", header, out)
		}
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	// header + one line per rung
	if len(lines) != 1+len(r.Rungs) {
		t.Fatalf("Summary() has %d lines, want %d:\n%s", len(lines), 1+len(r.Rungs), out)
	}
	for i, rung := range r.Rungs {
		fields := strings.Fields(lines[1+i])
		if len(fields) < 2 || fields[1] != strconv.Itoa(rung.Rate) {
			t.Errorf("row %d does not carry rate %d: %q", i, rung.Rate, lines[1+i])
		}
	}
	ceilingLines := 0
	for _, line := range lines[1:] {
		if strings.Contains(line, "<- ceiling") {
			ceilingLines++
			if !strings.Contains(line, "2000") {
				t.Errorf("ceiling marker on wrong row: %q", line)
			}
		}
	}
	if ceilingLines != 1 {
		t.Errorf("expected exactly one ceiling row, got %d:\n%s", ceilingLines, out)
	}

	if strings.Contains(out, "sent estimated") {
		t.Errorf("no rung is estimated but summary marks one:\n%s", out)
	}
	r.Rungs[2].SentEstimated = true
	lines = strings.Split(strings.TrimSpace(r.Summary()), "\n")
	if !strings.Contains(lines[3], "(sent estimated)") || strings.Contains(lines[1], "(sent estimated)") {
		t.Errorf("estimated marker on wrong row:\n%s", strings.Join(lines, "\n"))
	}
}

func TestFormatRung(t *testing.T) {
	r := RungResult{Loaders: 1, Rate: 1000, Sent: 59000, Received: 59000,
		Resources: ResourceStats{Samples: 12, MeanCores: 0.25, PeakCores: 0.5, MeanBytes: 100 << 20, PeakBytes: 120 << 20, Source: "prometheus"}}
	got := FormatRung(r)
	for _, want := range []string{"rate=1000", "sent=59000 received=59000", "cpu(mean/peak)=0.250/0.500", "mem(mean/peak MiB)=100.0/120.0", "samples=12", "source=prometheus"} {
		if !strings.Contains(got, want) {
			t.Errorf("FormatRung() = %q, missing %q", got, want)
		}
	}
	r.SentEstimated = true
	if got := FormatRung(r); !strings.Contains(got, "sent=59000 (ESTIMATED)") {
		t.Errorf("estimated rung not flagged: %q", got)
	}
}
