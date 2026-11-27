package support

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/openshift/cluster-logging-operator/internal/runtime"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// LoaderImage is the image used for loader containers (same as the framework util container).
const LoaderImage = "registry.access.redhat.com/ubi9/ubi"

const (
	loaderVolume   = "loader-corpus"
	loaderMountDir = "/tmp/loader"

	// startVolume is a pod-level emptyDir shared by every loader container so a
	// single touch releases all loaders at once.
	startVolume   = "loader-start"
	startMountDir = "/tmp/loader-start"
)

// StartSignalPath is the file whose existence releases a loader: the script
// emits nothing until it appears, so the suites can confirm metrics are
// flowing before load starts. It lives on a volume shared by all loader
// containers, so touching it once (in any loader) releases every loader.
const StartSignalPath = startMountDir + "/start"

const loaderScript = `#!/bin/sh
# Waits until $START_FILE (default /tmp/loader-start/start) exists, then emits LINES_PER_SEC lines/sec from the
# corpus for DURATION_SEC seconds, replacing @SEQ@ with a monotonically
# increasing counter, records the total emitted at /tmp/sent-$LOADER_ID, then
# idles forever.
START_FILE="${START_FILE:-/tmp/loader-start/start}"
while [ ! -e "$START_FILE" ]; do sleep 1; done
end=$(( $(date +%s) + DURATION_SEC ))
n=0
while [ "$(date +%s)" -lt "$end" ]; do
  awk -v n0="$n" -v lps="$LINES_PER_SEC" -v id="$LOADER_ID" '
    { corpus[NR] = $0 }
    END {
      clen = NR
      if (clen == 0) { exit 1 }
      for (i = 0; i < lps; i++) {
        seq = n0 + i
        line = corpus[seq % clen + 1]
        gsub(/@SEQ@/, seq, line)
        printf "%s loader=%s seq=%d\n", line, id, seq
      }
      fflush()
    }' "$CORPUS"
  n=$(( n + LINES_PER_SEC ))
  sleep 1
done
echo "$n" > "/tmp/sent-$LOADER_ID"
while :; do sleep 60; done
`

// LoaderScript returns the sh script run by each loader container.
func LoaderScript() string { return loaderScript }

// NewCorpusConfigMap builds the ConfigMap holding the corpus and loader script.
func NewCorpusConfigMap(namespace, name string, corpus []string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		TypeMeta:   metav1.TypeMeta{Kind: "ConfigMap", APIVersion: "v1"},
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Data: map[string]string{
			"corpus.log": strings.Join(corpus, "\n"),
			"run.sh":     LoaderScript(),
		},
	}
}

// LoaderSpec describes one loader container.
type LoaderSpec struct {
	Name          string
	RatePerSecond int
	Duration      time.Duration
}

// loaderID returns the numeric suffix of name (e.g. "loader-3" -> "3").
func loaderID(name string) string {
	i := len(name)
	for i > 0 && name[i-1] >= '0' && name[i-1] <= '9' {
		i--
	}
	if i == len(name) {
		return "0"
	}
	return name[i:]
}

// LoaderVisitor adds the corpus and shared start-signal volumes and one loader container per spec.
func LoaderVisitor(corpusConfigMapName string, loaders ...LoaderSpec) runtime.PodBuilderVisitor {
	return func(b *runtime.PodBuilder) error {
		b.AddConfigMapVolume(loaderVolume, corpusConfigMapName)
		b.AddEmptyDirVolume(startVolume)
		for _, l := range loaders {
			b.AddContainer(l.Name, LoaderImage).
				WithCmd([]string{"sh", loaderMountDir + "/run.sh"}).
				AddEnvVar("LINES_PER_SEC", strconv.Itoa(l.RatePerSecond)).
				AddEnvVar("DURATION_SEC", strconv.Itoa(int(l.Duration.Seconds()))).
				AddEnvVar("LOADER_ID", loaderID(l.Name)).
				AddEnvVar("CORPUS", loaderMountDir+"/corpus.log").
				AddEnvVar("START_FILE", StartSignalPath).
				AddVolumeMount(loaderVolume, loaderMountDir, "", false).
				AddVolumeMount(startVolume, startMountDir, "", false).
				End()
		}
		return nil
	}
}

// DivideRate splits total across n loaders; the remainder goes to the first ones.
func DivideRate(total, n int) []int {
	if n <= 0 {
		return nil
	}
	out := make([]int, n)
	for i := range out {
		out[i] = total / n
		if i < total%n {
			out[i]++
		}
	}
	return out
}

// PollSentCount calls read every interval until it returns a parseable
// integer (a loader's /tmp/sent-N contents) or timeout elapses. The file is
// written about a second after the emission window ends, so a single read
// races its appearance. On timeout it returns the last read or parse error.
func PollSentCount(read func() (string, error), interval, timeout time.Duration) (int, error) {
	deadline := time.Now().Add(timeout)
	for {
		out, err := read()
		if err == nil {
			var n int
			if n, err = ParseCount(out); err == nil {
				return n, nil
			}
		}
		if time.Now().After(deadline) {
			return 0, fmt.Errorf("sent count unavailable after %s: %w", timeout, err)
		}
		time.Sleep(interval)
	}
}

// CountCommand returns a shell pipeline counting unique loader/seq pairs in logPath.
// Run it via `sh -c`. Missing or empty files yield 0.
func CountCommand(logPath string) string {
	return fmt.Sprintf(`grep -o "loader=[0-9]* seq=[0-9]*" %s 2>/dev/null | sort -u | wc -l`, logPath)
}

// ParseCount parses the output of CountCommand.
func ParseCount(output string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(output))
	if err != nil {
		return 0, fmt.Errorf("parsing count %q: %w", output, err)
	}
	return n, nil
}
