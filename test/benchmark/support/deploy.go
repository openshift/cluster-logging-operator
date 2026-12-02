package support

import (
	"fmt"
	"strings"
	"time"

	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	"github.com/openshift/cluster-logging-operator/internal/constants"
	"github.com/openshift/cluster-logging-operator/internal/runtime"
	"github.com/openshift/cluster-logging-operator/test/framework/functional"
	"github.com/openshift/cluster-logging-operator/test/helpers/oc"
	testruntime "github.com/openshift/cluster-logging-operator/test/runtime/observability"
)

const (
	containerVolumeName = "container"
	podLogsVolumeName   = "varlogpods"

	// PayloadConfigMapName is the name of the ConfigMap holding the loader payload config.
	PayloadConfigMapName = "loader-payload"

	// BenchmarkNamespaceLabel marks benchmark rung namespaces (value "true"),
	// so leftovers can be removed with `oc delete ns -l test-benchmark=true`
	// without touching other functional tests' namespaces, which share the
	// test-client=true label.
	BenchmarkNamespaceLabel = "test-benchmark"
)

// drainPollInterval is how often WaitForDrain polls. Injectable for tests.
var drainPollInterval = 5 * time.Second

const (
	// sentPollInterval and sentPollTimeout bound the wait for a loader's
	// sent-count file after its emission window.
	sentPollInterval = time.Second
	sentPollTimeout  = 30 * time.Second
)

// clusterVersionRun returns the desired cluster version. Injectable for tests.
var clusterVersionRun = func() (string, error) {
	return oc.Literal().From("oc get clusterversion version -o jsonpath={.status.desired.version}").Run()
}

func hostPathVisitor() runtime.PodBuilderVisitor {
	return func(b *runtime.PodBuilder) error {
		b.AddHostPathVolume(containerVolumeName, constants.ContainerLogDir)
		b.AddHostPathVolume(podLogsVolumeName, constants.PodLogDir)
		b.GetContainer(constants.CollectorName).
			AddVolumeMount(containerVolumeName, constants.ContainerLogDir, "", true).
			AddVolumeMount(podLogsVolumeName, constants.PodLogDir, "", true).
			AddEnvVarFromFieldRef("NAMESPACE", "metadata.namespace").
			WithPrivilege().
			Update()
		return nil
	}
}

// DeployBenchmarkFramework deploys a collector pod (viaq v1 default) with an
// http receiver and the given loader containers (running the load-client
// image with the payload config doc), all in a fresh test namespace, pinned to
// node (a zero Node leaves it to the scheduler). The caller owns fw.Cleanup().
func DeployBenchmarkFramework(image string, doc PayloadConfigDoc, node Node, loaders ...LoaderSpec) (*functional.CollectorFunctionalFramework, error) {
	fw := functional.NewCollectorFunctionalFramework()

	testruntime.NewClusterLogForwarderBuilder(fw.Forwarder).
		FromInputName("benchmark", func(spec *obs.InputSpec) {
			spec.Type = obs.InputTypeApplication
			spec.Application = &obs.Application{
				Includes: []obs.NamespaceContainerSpec{{Namespace: fw.Namespace}},
				Excludes: []obs.NamespaceContainerSpec{{Container: "collector"}, {Container: "http"}},
			}
		}).
		ToHttpOutput()

	payload, err := doc.JSON()
	if err != nil {
		fw.Cleanup()
		return nil, fmt.Errorf("encoding payload config: %w", err)
	}
	if err := fw.Test.Create(NewPayloadConfigMap(fw.Namespace, PayloadConfigMapName, payload)); err != nil {
		fw.Cleanup()
		return nil, fmt.Errorf("creating payload configmap: %w", err)
	}

	visitors := append(fw.AddOutputContainersVisitors(), hostPathVisitor(), LoaderVisitor(image, PayloadConfigMapName, loaders...), NodeVisitor(node))
	if err := fw.DeployWithVisitors(visitors); err != nil {
		fw.Cleanup()
		return nil, fmt.Errorf("deploying benchmark framework: %w", err)
	}

	if err := oc.Literal().From("oc label namespace %s openshift.io/cluster-monitoring=true %s=true --overwrite", fw.Namespace, BenchmarkNamespaceLabel).Output(); err != nil {
		fw.Cleanup()
		return nil, fmt.Errorf("labeling namespace for monitoring: %w", err)
	}
	return fw, nil
}

// CPUMHzSampleInterval is how often a rung reads the node's clock speed
// during its emission window.
const CPUMHzSampleInterval = 15 * time.Second

// CPUMHzReader returns /proc/cpuinfo as seen from the framework pod's util
// container. /proc/cpuinfo is not namespaced, so it shows the node's CPUs.
func CPUMHzReader(fw *functional.CollectorFunctionalFramework) func() (string, error) {
	return func() (string, error) {
		return fw.RunCommand(functional.UtilContainerName, "cat", "/proc/cpuinfo")
	}
}

// ReleaseLoaders creates the start signal once, in the first loader's
// container; all loaders share the signal volume, so they start together.
func ReleaseLoaders(fw *functional.CollectorFunctionalFramework, loaders ...LoaderSpec) error {
	if len(loaders) == 0 {
		return nil
	}
	if _, err := fw.RunCommand(loaders[0].Name, "touch", StartSignalPath); err != nil {
		return fmt.Errorf("releasing loaders via %s: %w", loaders[0].Name, err)
	}
	return nil
}

// SentCount polls the loader's /tmp/sent-N file for its emitted line count.
// If the file cannot be read within sentPollTimeout it returns the
// rate x duration estimate with estimated=true and the read error; the
// estimate overstates what the loader emitted, so callers must flag it.
func SentCount(fw *functional.CollectorFunctionalFramework, l LoaderSpec) (sent int, estimated bool, err error) {
	read := func() (string, error) {
		return fw.RunCommand(l.Name, "cat", "/tmp/sent-"+loaderID(l.Name))
	}
	n, err := PollSentCount(read, sentPollInterval, sentPollTimeout)
	if err != nil {
		return l.RatePerSecond * int(l.Duration.Seconds()), true, err
	}
	return n, false, nil
}

// WaitForDrain polls countFn every 5s until the count is unchanged for
// stableFor, and returns that count. Transient countFn errors are tolerated. On
// timeout it returns the last observed count and an error that includes the
// most recent countFn error, if any.
func WaitForDrain(countFn func() (int, error), stableFor, timeout time.Duration) (int, error) {
	deadline := time.Now().Add(timeout)
	last, have := 0, false
	var lastErr error
	stableSince := time.Now()
	for {
		if n, err := countFn(); err == nil {
			if !have || n != last {
				last, have, stableSince = n, true, time.Now()
			}
			if time.Since(stableSince) >= stableFor {
				return last, nil
			}
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			if lastErr != nil {
				return last, fmt.Errorf("timed out after %s waiting for count to stabilize (last=%d, last count error: %v)", timeout, last, lastErr)
			}
			return last, fmt.Errorf("timed out after %s waiting for count to stabilize (last=%d)", timeout, last)
		}
		time.Sleep(drainPollInterval)
	}
}

// ClusterVersion returns the cluster's desired version, or "" on error.
func ClusterVersion() string {
	out, err := clusterVersionRun()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}
