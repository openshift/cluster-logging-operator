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
// requires, like the container input's k8sattributes enrichment
func New(spec obs.InputSpec, resNames factory.ForwarderResourceNames, secrets internalobs.Secrets, op utils.Options) (receivers api.Receivers, inputProcessors api.Processors) {
	// inputs carry no TLS security profile of their own: the cluster profile
	// from the options applies
	framework.SetTLSProfileOptionsFrom(op, nil)
	receivers = api.Receivers{}
	inputProcessors = api.Processors{}
	if internalobs.Inputs([]obs.InputSpec{spec}).HasContainerSource() {
		receiver, processors := container.New(spec)
		// exclude the collector's own pod: deployed by the OpenTelemetry
		// operator as <forwarder name>-collector-<suffix>, or directly as a
		// daemonset named <forwarder name>. Collecting it would feed the
		// collector's own logs back through the forwarder. This is the
		// counterpart of the vector implementation's vector.dev/exclude pod
		// label, which its kubernetes_logs source honors; the filelog
		// receiver has no label-based exclusion, so the pod directory is
		// excluded by glob instead. The whole pod is excluded, like the
		// vector label: its container name differs between the deployment
		// shapes (otc-container for the operator, collector for a direct
		// daemonset), and pinning it would exclude only part of the
		// forwarder's own pod
		receiver.Exclude = append(receiver.Exclude, collectorPodExclusion(resNames))
		receivers.Add(receiver)
		inputProcessors.Merge(processors)
	}

	return receivers, inputProcessors
}

// collectorPodExclusion returns the glob excluding the collector pod's own
// log files from a container input, matching the pod directory
// <namespace>_<forwarder name>-<suffix> of either deployment shape
func collectorPodExclusion(resNames factory.ForwarderResourceNames) string {
	return fmt.Sprintf("/var/log/pods/*_%s-*/*/*", resNames.CommonName)
}
