package support

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// TimeToConsumeUnreached is the TimeToConsumeMs recorded when the receiver
// never reached the sent count within the timeout (loss, or an overstated
// sent estimate). Curve fits and medians skip it.
const TimeToConsumeUnreached int64 = -1

// consumePollInterval is how often WaitForConsumed polls; consumeNow is its
// clock. Both are injectable for tests.
var (
	consumePollInterval = time.Second
	consumeNow          = time.Now
)

// WaitForConsumed polls countFn every second until it reports at least
// expected records, and returns the milliseconds elapsed since released (the
// loader release time). The timeout bounds the polling and is measured from
// the call, not from released. Transient countFn errors are tolerated. On
// timeout it returns TimeToConsumeUnreached and an error naming the last count
// and the last countFn error, if any.
func WaitForConsumed(countFn func() (int, error), expected int, released time.Time, timeout time.Duration) (int64, error) {
	deadline := consumeNow().Add(timeout)
	last := 0
	var lastErr error
	for {
		if n, err := countFn(); err == nil {
			last = n
			if n >= expected {
				return consumeNow().Sub(released).Milliseconds(), nil
			}
		} else {
			lastErr = err
		}
		if consumeNow().After(deadline) {
			if lastErr != nil {
				return TimeToConsumeUnreached, fmt.Errorf("timed out after %s waiting for %d records (last=%d, last count error: %v)", timeout, expected, last, lastErr)
			}
			return TimeToConsumeUnreached, fmt.Errorf("timed out after %s waiting for %d records (last=%d)", timeout, expected, last)
		}
		time.Sleep(consumePollInterval)
	}
}

// PlotPath is <artifactDir>/benchmark/<suite>-<metric>.png.
func PlotPath(artifactDir, suite, metric string) string {
	return filepath.Join(artifactDir, "benchmark", suite+"-"+metric+".png")
}

// gitRun runs git in the repository root. Injectable for tests.
var gitRun = func(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = repoRoot()
	out, err := cmd.Output()
	return string(out), err
}

// CurrentCommit returns the repository HEAD commit, suffixed "-dirty" when
// tracked files have uncommitted changes, or "" when git is unavailable.
func CurrentCommit() string {
	out, err := gitRun("rev-parse", "HEAD")
	if err != nil {
		return ""
	}
	commit := strings.TrimSpace(out)
	if status, err := gitRun("status", "--porcelain", "--untracked-files=no"); err == nil && strings.TrimSpace(status) != "" {
		commit += "-dirty"
	}
	return commit
}
