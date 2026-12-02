package otelc

import (
	"sort"

	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	internalobs "github.com/openshift/cluster-logging-operator/internal/api/observability"
	"github.com/openshift/cluster-logging-operator/internal/factory"
	"github.com/openshift/cluster-logging-operator/internal/generator/framework"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/filter"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/input"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/output"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/pipeline"
	"github.com/openshift/cluster-logging-operator/internal/utils"
	corev1 "k8s.io/api/core/v1"
)

func NewConfig(secrets map[string]*corev1.Secret, clfspec obs.ClusterLogForwarderSpec, namespace, forwarderName string, resNames factory.ForwarderResourceNames, op utils.Options) (config *api.Config) {

	config = api.NewConfig()

	inputsToReceivers := map[string]api.Receivers{}
	inputProcessors := api.Processors{}
	for _, i := range clfspec.Inputs {
		receivers, processors := input.New(i, resNames, secrets, op)
		inputsToReceivers[i.Name] = receivers
		config.AddReceivers(receivers)
		inputProcessors.Merge(processors)
	}

	// resolve the cluster TLS profile into the options the outputs apply to
	// their exporters' TLS configuration, like the vector implementation
	framework.SetTLSProfileOptionsFrom(op, nil)

	outputsToExporters := map[string]api.Exporters{}
	outputsToTenants := map[string]map[string]string{}
	for _, spec := range clfspec.Outputs {
		// scope the inputs to the ones feeding this output through the
		// pipelines referencing it, like the vector implementation
		inputSpecs := internalobs.ClusterLogForwarderSpec(clfspec).InputSpecsTo(spec)
		exporters, extensions, tenants := output.New(spec, inputSpecs, secrets, op)
		outputsToExporters[spec.Name] = exporters
		outputsToTenants[spec.Name] = tenants
		config.AddExporters(exporters)
		config.AddExtensions(extensions)
	}

	// the processors the inputs require, like the container input's
	// k8sattributes enrichment, run in every pipeline
	config.AddProcessors(inputProcessors)
	processorIDs := make([]string, 0, len(inputProcessors))
	for id := range inputProcessors {
		processorIDs = append(processorIDs, id)
	}
	sort.Strings(processorIDs)

	// the filters are applied by the pipelines referencing them through
	// their filterRefs
	filters := filter.New(clfspec.Filters, clfspec.Pipelines)
	filterProcessors := api.Processors{}
	for _, proc := range filters {
		filterProcessors.Add(proc.ID(), proc)
	}
	config.AddProcessors(filterProcessors)

	// the service pipelines apply the OpenShift Logging tenancy model: each
	// log type is exported only to the exporter of its own tenant
	pipelines, routingConnectors := pipeline.New(clfspec, inputsToReceivers, outputsToExporters, outputsToTenants, processorIDs, filters)
	config.AddConnectors(routingConnectors)
	for _, p := range pipelines {
		config.Service.AddPipeline(p)
	}

	return config
}
