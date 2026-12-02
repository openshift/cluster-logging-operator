package input

import (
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
		receivers.Add(receiver)
		inputProcessors.Merge(processors)
	}

	return receivers, inputProcessors
}
