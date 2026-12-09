package pipeline_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/connectors"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/exporters"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/processors"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/receivers"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/filter"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/pipeline"
)

func TestPipeline(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Pipeline Suite")
}

var _ = Describe("pipeline.New", func() {

	forwarderSpec := func(filterRefs ...string) obs.ClusterLogForwarderSpec {
		return obs.ClusterLogForwarderSpec{
			Inputs: []obs.InputSpec{
				{Name: "app", Type: obs.InputTypeApplication},
			},
			Pipelines: []obs.PipelineSpec{
				{
					Name:       "mypipeline",
					InputRefs:  []string{"app"},
					OutputRefs: []string{"out"},
					FilterRefs: filterRefs,
				},
			},
			Outputs: []obs.OutputSpec{
				{Name: "out", Type: obs.OutputTypeOTLP},
			},
		}
	}

	inputsToReceivers := map[string]api.Receivers{
		"app": func() api.Receivers {
			r := api.Receivers{}
			r.Add(receivers.NewFileLog("app"))
			return r
		}(),
	}
	outputsToExportersFor := func(name string) api.Exporters {
		e := api.Exporters{}
		exporter := exporters.NewOtlpHttp(name, "http://localhost:4318")
		e.Add(exporter.ID(), exporter)
		return e
	}
	outputsToExporters := map[string]api.Exporters{
		"out": outputsToExportersFor("out"),
	}
	outputsToTenants := map[string]map[string]string{
		"out": {},
	}

	It("applies the filters in the order of the filterRefs", func() {
		filters := filter.Filters{
			"aaa": processors.NewResource("aaa"),
			"zzz": processors.NewResource("zzz"),
		}

		pipelines, connectors := pipeline.New(
			forwarderSpec("zzz", "aaa"),
			inputsToReceivers, outputsToExporters, outputsToTenants,
			nil, filters)

		Expect(connectors).To(BeEmpty())
		Expect(pipelines).To(HaveLen(1))
		// the filter processors follow the declared filterRefs order, not
		// their alphabetical order: processors apply in list order
		Expect(pipelines[0].Processors).To(Equal([]string{
			processors.NewResource("zzz").ID(),
			processors.NewResource("aaa").ID(),
		}))
	})

	It("generates tenant pipeline IDs that cannot collide with forwarder pipeline IDs", func() {
		// a forwarder pipeline named exactly like a tenant pipeline ID would
		// be: under the dash-separated tenant scheme the two IDs are distinct
		tenantExporters := func() api.Exporters {
			e := api.Exporters{}
			exporter := exporters.NewOtlpHttp("tenant-out", "http://localhost:4318")
			e.Add(exporter.ID(), exporter)
			return e
		}()
		tenantOut := obs.OutputSpec{Name: "tenant-out", Type: obs.OutputTypeOTLP}

		forwarder := func(pipelines ...obs.PipelineSpec) obs.ClusterLogForwarderSpec {
			return obs.ClusterLogForwarderSpec{
				Inputs:    []obs.InputSpec{{Name: "app", Type: obs.InputTypeApplication}},
				Pipelines: pipelines,
				Outputs:   []obs.OutputSpec{tenantOut, {Name: "out", Type: obs.OutputTypeOTLP}},
			}
		}
		tenantPipelineSpec := obs.PipelineSpec{
			Name: "mypipeline", InputRefs: []string{"app"}, OutputRefs: []string{"tenant-out"},
		}
		collidingPipelineSpec := obs.PipelineSpec{
			Name: "mypipeline_application", InputRefs: []string{"app"}, OutputRefs: []string{"out"},
		}
		outputsToExporters := map[string]api.Exporters{
			"out":        outputsToExportersFor("out"),
			"tenant-out": tenantExporters,
		}
		outputsToTenants := map[string]map[string]string{
			"out": {},
			"tenant-out": {
				// the tenant exporter's ID, scoped to the application tenant
				exporters.NewOtlpHttp("tenant-out", "").ID(): string(obs.InputTypeApplication),
			},
		}

		// both declaration orders of the colliding names
		for _, spec := range []obs.ClusterLogForwarderSpec{
			forwarder(tenantPipelineSpec, collidingPipelineSpec),
			forwarder(collidingPipelineSpec, tenantPipelineSpec),
		} {
			pipelines, connectorsMap := pipeline.New(
				spec, inputsToReceivers, outputsToExporters, outputsToTenants, nil, nil)

			ids := map[string]bool{}
			for _, p := range pipelines {
				Expect(ids).ToNot(HaveKey(p.ID()), "pipeline IDs must be unique")
				ids[p.ID()] = true
			}
			// the forwarder pipeline, its application tenant pipeline, and
			// the pipeline named like the old tenant ID scheme would have
			// been
			Expect(ids).To(HaveLen(3))
			Expect(ids).To(HaveKey("logs/mypipeline"))
			Expect(ids).To(HaveKey("logs/mypipeline-application"))
			Expect(ids).To(HaveKey("logs/mypipeline_application"))

			// the routing table reaches only the tenant pipeline
			routing := connectorsMap["routing/mypipeline"].(*connectors.Routing)
			Expect(routing).ToNot(BeNil())
			Expect(routing.Table).To(HaveLen(1))
			Expect(routing.Table[0].Pipelines).To(Equal([]string{"logs/mypipeline-application"}))
		}
	})

	It("carries the shared processors before the filters", func() {
		filters := filter.Filters{
			"labels": processors.NewResource("labels"),
		}

		pipelines, _ := pipeline.New(
			forwarderSpec("labels"),
			inputsToReceivers, outputsToExporters, outputsToTenants,
			[]string{"k8s_attributes"},
			filters)

		Expect(pipelines).To(HaveLen(1))
		Expect(pipelines[0].Processors).To(Equal([]string{
			"k8s_attributes",
			processors.NewResource("labels").ID(),
		}))
	})
})
