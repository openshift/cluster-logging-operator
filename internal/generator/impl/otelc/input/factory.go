package input

import (
	"fmt"

	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	internalobs "github.com/openshift/cluster-logging-operator/internal/api/observability"
	"github.com/openshift/cluster-logging-operator/internal/factory"
	"github.com/openshift/cluster-logging-operator/internal/generator/framework"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/input/container"
	"github.com/openshift/cluster-logging-operator/internal/utils"
)

// New creates the receivers of an input, and the processors the input
// requires, like the container input's k8sattributes enrichment. The
// namespace is the forwarder's, where the collector pod runs
func New(spec obs.InputSpec, resNames factory.ForwarderResourceNames, namespace string, secrets internalobs.Secrets, op utils.Options) (receivers api.Receivers, inputProcessors api.Processors) {
	// inputs carry no TLS security profile of their own: the cluster profile
	// from the options applies
	framework.SetTLSProfileOptionsFrom(op, nil)
	receivers = api.Receivers{}
	inputProcessors = api.Processors{}
	if internalobs.Inputs([]obs.InputSpec{spec}).HasContainerSource() {
		receiver, processors := container.New(spec)
		// exclude the collector's own pod from collection: it would feed
		// the collector's logs back through the forwarder. This is the
		// counterpart of the vector implementation's vector.dev/exclude pod
		// label, which its kubernetes_logs source honors; the filelog
		// receiver has no label-based exclusion, so the pod directory is
		// excluded by glob instead
		receiver.Exclude = append(receiver.Exclude, collectorPodExclusion(resNames, namespace))
		receivers.Add(receiver)
		inputProcessors.Merge(processors)
	}

	return receivers, inputProcessors
}

// collectorPodExclusion returns the glob excluding the collector pod's own
// log files from a container input. The OpenTelemetry operator deploys the
// collector pod as <forwarder name>-collector-<suffix> in the forwarder's
// namespace: scoping to that actual pod-name pattern excludes the collector
// without also excluding unrelated pods whose names merely start with the
// forwarder name. A directly deployed daemonset's pods (<forwarder
// name>-<suffix>, without the -collector segment) are not covered by the
// precise pattern
func collectorPodExclusion(resNames factory.ForwarderResourceNames, namespace string) string {
	return fmt.Sprintf("/var/log/pods/%s_%s-collector-*/*/*", namespace, resNames.CommonName)
}
