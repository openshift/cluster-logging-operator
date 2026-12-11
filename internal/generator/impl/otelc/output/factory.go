package output

import (
	configv1 "github.com/openshift/api/config/v1"
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	"github.com/openshift/cluster-logging-operator/internal/generator/framework"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/output/lokistack"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/output/otlp"
	"github.com/openshift/cluster-logging-operator/internal/utils"
	corev1 "k8s.io/api/core/v1"
)

// IsSupportedType returns true when the otelc generator maps the output
// type to collector exporters; New produces no exporter for any other type,
// so the forwarder validation rejects those output types for an otel
// collector instead of silently omitting their destination from the
// generated configuration
func IsSupportedType(outputType obs.OutputType) bool {
	switch outputType {
	case obs.OutputTypeLokiStack, obs.OutputTypeOTLP:
		return true
	}
	return false
}

// New creates the exporters of an output spec. The tenants return value maps
// each tenant-scoped exporter ID to the tenant (log type) it is restricted
// to, so the pipeline generation can split the stream per log type; it is
// empty when no exporter is tenant scoped
func New(spec obs.OutputSpec, inputs []obs.InputSpec, secrets map[string]*corev1.Secret, op utils.Options) (api.Exporters, api.Extensions, map[string]string) {

	exporters := api.Exporters{}
	extensions := api.Extensions{}
	tenants := map[string]string{}

	// resolve the TLS profile per output: the output's own TLS security
	// profile when it sets one, the cluster profile otherwise. The options
	// are a private copy, so one output's override cannot leak into
	// another's configuration
	outputOp := utils.Options{}
	for key, value := range op {
		outputOp[key] = value
	}
	framework.SetTLSProfileOptionsFrom(outputOp, outputTLS{spec: spec})

	switch spec.Type {
	case obs.OutputTypeLokiStack:
		e, x, t := lokistack.New(spec.Name, spec, inputs, secrets, outputOp)
		exporters.Merge(e)
		extensions.Merge(x)
		for id, tenant := range t {
			tenants[id] = tenant
		}
	case obs.OutputTypeOTLP:
		e, x := otlp.New(spec, secrets)
		exporters.Merge(e)
		extensions.Merge(x)
	}
	return exporters, extensions, tenants
}

// outputTLS adapts the output spec to the TransportLayerSecurity interface
// the TLS profile helpers resolve an output's own TLSSecurityProfile
// through, falling back to the cluster profile when the output sets none
type outputTLS struct {
	spec obs.OutputSpec
}

func (o outputTLS) GetTlsSpec() *obs.TLSSpec {
	if o.spec.TLS == nil {
		return nil
	}
	tlsSpec := o.spec.TLS.TLSSpec
	return &tlsSpec
}

func (o outputTLS) IsInsecureSkipVerify() bool {
	return o.spec.TLS != nil && o.spec.TLS.InsecureSkipVerify
}

func (o outputTLS) GetTlsSecurityProfile() *configv1.TLSSecurityProfile {
	if o.spec.TLS == nil {
		return nil
	}
	return o.spec.TLS.TLSSecurityProfile
}
