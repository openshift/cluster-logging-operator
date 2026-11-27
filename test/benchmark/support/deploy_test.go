package support

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestWaitForDrainReturnsStableCount(t *testing.T) {
	old := drainPollInterval
	drainPollInterval = 5 * time.Millisecond
	defer func() { drainPollInterval = old }()

	counts := []int{1, 5, 9, 10}
	i := 0
	fn := func() (int, error) {
		c := counts[min(i, len(counts)-1)]
		i++
		return c, nil
	}
	got, err := WaitForDrain(fn, 30*time.Millisecond, 2*time.Second)
	if err != nil || got != 10 {
		t.Fatalf("got %d, %v; want 10, nil", got, err)
	}
}

func TestWaitForDrainTimesOutWhenAlwaysChanging(t *testing.T) {
	old := drainPollInterval
	drainPollInterval = 5 * time.Millisecond
	defer func() { drainPollInterval = old }()

	n := 0
	fn := func() (int, error) { n++; return n, nil }
	got, err := WaitForDrain(fn, 50*time.Millisecond, 100*time.Millisecond)
	if err == nil {
		t.Fatalf("expected timeout error, got count %d", got)
	}
	if got == 0 {
		t.Fatalf("expected last observed count, got 0")
	}
}

func TestWaitForDrainToleratesTransientErrors(t *testing.T) {
	old := drainPollInterval
	drainPollInterval = 5 * time.Millisecond
	defer func() { drainPollInterval = old }()

	calls := 0
	fn := func() (int, error) {
		calls++
		if calls == 2 {
			return 0, errors.New("exec failed")
		}
		return 7, nil
	}
	got, err := WaitForDrain(fn, 30*time.Millisecond, 2*time.Second)
	if err != nil || got != 7 {
		t.Fatalf("got %d, %v; want 7, nil", got, err)
	}
}

func TestWaitForDrainTimeoutIncludesLastError(t *testing.T) {
	old := drainPollInterval
	drainPollInterval = 5 * time.Millisecond
	defer func() { drainPollInterval = old }()

	fn := func() (int, error) { return 0, errors.New("receiver exec failed") }
	_, err := WaitForDrain(fn, 50*time.Millisecond, 30*time.Millisecond)
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if !strings.Contains(err.Error(), "receiver exec failed") {
		t.Fatalf("timeout error %q does not include the last count error", err)
	}
}

func TestClusterVersionEmptyOnError(t *testing.T) {
	old := clusterVersionRun
	clusterVersionRun = func() (string, error) { return "", errors.New("no cluster") }
	defer func() { clusterVersionRun = old }()
	if v := ClusterVersion(); v != "" {
		t.Fatalf("got %q, want empty", v)
	}
	clusterVersionRun = func() (string, error) { return " 4.22.22\n", nil }
	if v := ClusterVersion(); v != "4.22.22" {
		t.Fatalf("got %q", v)
	}
}
