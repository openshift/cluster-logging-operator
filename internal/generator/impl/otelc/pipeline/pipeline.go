// Package pipeline builds the service pipelines of the collector
// configuration from the forwarder spec, applying the OpenShift Logging
// tenancy model the same way the vector implementation does with its route
// transform: the records of a pipeline are enriched once, then a routing
// connector splits them by log type so a record is exported only to the
// LokiStack exporter of its own tenant
package pipeline

import (
	"fmt"
	"sort"

	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	"github.com/openshift/cluster-logging-operator/internal/generator/helpers"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/connectors"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/receivers/operators"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/types"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/filter"
)

// New builds the logs pipelines of every forwarder pipeline. The exporters
// referenced by a forwarder pipeline are partitioned by tenant (log type):
//
//   - the forwarder pipeline itself carries the receivers, the shared
//     processors, and the exporters that are not tenant scoped; when it has
//     tenant-scoped exporters it exports to a routing connector instead
//   - each tenant gets its own pipeline receiving from the routing
//     connector, carrying only the exporters of that log type
//
// A record reaches only the tenant exporter matching its log type. Records
// with no log type match no route and are dropped by the connector, like
// the unmatched records of the vector route transform.
//
// sharedProcessors are the processor IDs every forwarder pipeline runs, and
// filters are the processors of the forwarder's declared filters keyed by
// filter name: a pipeline runs the processors of the filters its filterRefs
// reference, like the vector implementation applies its filter transforms
// per pipeline. It returns the pipelines and the routing connectors they
// reference
func New(clfspec obs.ClusterLogForwarderSpec, inputsToReceivers map[string]api.Receivers,
	outputsToExporters map[string]api.Exporters, outputsToTenants map[string]map[string]string,
	sharedProcessors []string, filters filter.Filters) ([]*api.Pipeline, api.Connectors) {

	pipelines := []*api.Pipeline{}
	connectorsMap := api.Connectors{}

	for _, p := range clfspec.Pipelines {

		receiverIDs := []string{}
		for _, inputRefs := range p.InputRefs {
			receivers := inputsToReceivers[inputRefs]
			for _, rec := range receivers {
				receiverIDs = append(receiverIDs, rec.ID())
			}
		}
		sort.Strings(receiverIDs)

		// the processors of the filters this pipeline references, in the
		// order of the filterRefs: processors apply in their pipeline list
		// order, so the declared filter application order is preserved
		filterIDs := []string{}
		for _, ref := range p.FilterRefs {
			if proc, found := filters[ref]; found {
				filterIDs = append(filterIDs, proc.ID())
			}
		}

		tenantExporters := map[string][]string{}
		otherExporters := []string{}
		for _, outputRefs := range p.OutputRefs {
			exporters := outputsToExporters[outputRefs]
			tenants := outputsToTenants[outputRefs]
			for _, ex := range exporters {
				if tenant, found := tenants[ex.ID()]; found {
					tenantExporters[tenant] = append(tenantExporters[tenant], ex.ID())
				} else {
					otherExporters = append(otherExporters, ex.ID())
				}
			}
		}
		sort.Strings(otherExporters)

		tenants := make([]string, 0, len(tenantExporters))
		for tenant := range tenantExporters {
			tenants = append(tenants, tenant)
		}
		sort.Strings(tenants)

		exporterIDs := otherExporters
		if len(tenants) > 0 {
			// the routing connector splits the records of the pipeline by
			// log type, one route per tenant; a record with no log type
			// matches no route and is dropped
			routing := connectors.NewRouting(helpers.MakeID(p.Name))
			routing.ErrorMode = types.ErrorModeIgnore
			for _, tenant := range tenants {
				// the tenant pipeline is egress only: it receives from the
				// routing connector and exports to the tenant's exporters.
				// Its ID joins the sanitized forwarder pipeline name and the
				// tenant with a dash: a sanitized name never contains one
				// (MakeID rewrites them to underscores), so a tenant pipeline
				// ID can never collide with a forwarder pipeline's own ID,
				// however the forwarder pipelines are named
				tenantPipeline := api.NewLogsPipeline(fmt.Sprintf("%s-%s", helpers.MakeID(p.Name), tenant))
				tenantPipeline.Receivers = append(tenantPipeline.Receivers, routing.ID())
				ids := tenantExporters[tenant]
				sort.Strings(ids)
				tenantPipeline.Exporters = append(tenantPipeline.Exporters, ids...)
				pipelines = append(pipelines, tenantPipeline)

				routing.Table = append(routing.Table, connectors.RoutingTableItem{
					Context:   types.OttlContextLog,
					Condition: logTypeCondition(tenant),
					Pipelines: []string{tenantPipeline.ID()},
				})
			}
			connectorsMap.Add(routing.ID(), routing)
			exporterIDs = append(exporterIDs, routing.ID())
		}

		pipeline := api.NewLogsPipeline(helpers.MakeID(p.Name))
		pipeline.Receivers = append(pipeline.Receivers, receiverIDs...)
		pipeline.Processors = append(pipeline.Processors, sharedProcessors...)
		pipeline.Processors = append(pipeline.Processors, filterIDs...)
		pipeline.Exporters = append(pipeline.Exporters, exporterIDs...)
		pipelines = append(pipelines, pipeline)
	}

	return pipelines, connectorsMap
}

// logTypeCondition returns the OTTL condition matching the records of the
// given log type, evaluated against the log type resource attribute set by
// the input receivers
func logTypeCondition(logType string) string {
	return fmt.Sprintf("resource.attributes[%q] == %q", operators.AttrOpenshiftLogType, logType)
}
