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

const (
	loaderVolume   = "loader-payload"
	loaderMountDir = "/tmp/loader"

	// payloadFile is the ConfigMap key (and file name under loaderMountDir)
	// holding the load-client payload config.
	payloadFile = "payload.json"

	// startVolume is a pod-level emptyDir shared by every loader container so a
	// single touch releases all loaders at once.
	startVolume   = "loader-start"
	startMountDir = "/tmp/loader-start"
)

// StartSignalPath is the file whose existence releases a loader: the
// load-client (--start-signal-file) emits nothing until it appears, so the
// suites can confirm metrics are flowing before load starts. It lives on a
// volume shared by all loader containers, so touching it once (in any loader)
// releases every loader.
const StartSignalPath = startMountDir + "/start"

// NewPayloadConfigMap builds the ConfigMap holding the load-client payload
// config JSON under the payload.json key.
func NewPayloadConfigMap(namespace, name string, payloadJSON []byte) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		TypeMeta:   metav1.TypeMeta{Kind: "ConfigMap", APIVersion: "v1"},
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Data:       map[string]string{payloadFile: string(payloadJSON)},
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

// LoaderVisitor adds the payload and shared start-signal volumes and one
// load-client container per spec.
func LoaderVisitor(image, payloadConfigMapName string, loaders ...LoaderSpec) runtime.PodBuilderVisitor {
	return func(b *runtime.PodBuilder) error {
		b.AddConfigMapVolume(loaderVolume, payloadConfigMapName)
		b.AddEmptyDirVolume(startVolume)
		for _, l := range loaders {
			id := loaderID(l.Name)
			b.AddContainer(l.Name, image).
				WithCmdArgs([]string{
					"--command=generate",
					"--destination=stdout",
					"--log-format=raw",
					"--log-type=config",
					"--payload-config=" + loaderMountDir + "/" + payloadFile,
					"--logs-per-second=" + strconv.Itoa(l.RatePerSecond),
					"--loader-id=" + id,
					"--start-signal-file=" + StartSignalPath,
					"--duration=" + strconv.Itoa(int(l.Duration.Seconds())) + "s",
					"--sent-count-file=/tmp/sent-" + id,
					// Pod containers share one network namespace; without
					// disabling the load-client's default :8081 metrics
					// listener, every loader after the first fatal-errors
					// ("address already in use") and crash-loops.
					"--web-listen-address=",
				}).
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
