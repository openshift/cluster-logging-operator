package tls

import (
	"strings"

	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	collectorcommon "github.com/openshift/cluster-logging-operator/internal/collector/common"
	"github.com/openshift/cluster-logging-operator/internal/generator/framework"
	"github.com/openshift/cluster-logging-operator/internal/generator/helpers"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/types"
	tlsprofile "github.com/openshift/cluster-logging-operator/internal/tls"
	"github.com/openshift/cluster-logging-operator/internal/utils"
)

// valuePath resolves a ValueReference for the otelc collector. Secret
// references resolve through the shared helpers.ValuePath (unquoted); only
// the configmap branch is otelc-specific, using the OpenTelemetry operator's
// mount convention instead of the vector configmap directory
func valuePath(resource *obs.ValueReference) string {
	if resource == nil {
		return ""
	}
	if resource.SecretName != "" {
		return helpers.ValuePath(resource, "%s")
	}
	if resource.ConfigMapName != "" {
		return collectorcommon.OtelConfigMapPath(resource.ConfigMapName, resource.Key)
	}
	return ""
}

// NewTlsClientConfig converts observability OutputTLSSpec to OTLP TlsClientConfig.
func NewTlsClientConfig(spec *obs.OutputTLSSpec, op utils.Options) *types.TlsClientConfig {
	if spec == nil {
		return nil
	}

	config := &types.TlsClientConfig{
		InsecureSkipVerify: spec.InsecureSkipVerify,
		CAFile:             valuePath(spec.CA),
		CertFile:           valuePath(spec.Certificate),
		KeyFile:            helpers.SecretPath(spec.Key, "%s"),
	}

	return config
}

// collectorTLSVersions maps the TLS version names of the internal helpers
// (the OpenShift API's TLSVersion constants) to the values the collector's
// configtls accepts for min_version. An unrecognized value passes through
// unchanged: the collector rejects it at startup with the offending value
// in the message
var collectorTLSVersions = map[string]string{
	"VersionTLS10": "1.0",
	"VersionTLS11": "1.1",
	"VersionTLS12": "1.2",
	"VersionTLS13": "1.3",
}

// collectorTLSVersion converts a TLS version name to the value the
// collector's configtls accepts for min_version, passing an unrecognized
// value through unchanged: the collector rejects it at startup with the
// offending value in the message
func collectorTLSVersion(version string) string {
	if mapped, found := collectorTLSVersions[version]; found {
		return mapped
	}
	return version
}

// SetTLSProfile updates the tls and cipher specs from the options given,
// converting the minimum version to the collector-supported form, and each
// resolved cipher to the collector's suite form: the minimum version alone
// does not enforce a custom TLS security profile's cipher restrictions
// TODO: Remove internal/generator/vector/output/common/tls
func SetTLSProfile(t *types.TlsClientConfig, op utils.Options) *types.TlsClientConfig {
	if version, found := op[framework.MinTLSVersion]; found {
		t.MinVersion = collectorTLSVersion(version.(string))
	}
	if ciphers, found := op[framework.Ciphers]; found {
		suites := strings.Split(ciphers.(string), ",")
		// the collector accepts the Go crypto/tls CipherSuite.Name values
		// (IANA form); the OpenShift profiles carry the OpenSSL names for
		// their TLS 1.2 suites. Unmapped names pass through unchanged: the
		// TLS 1.3 suites share both forms
		for i, suite := range suites {
			suites[i] = tlsprofile.OpenSSLToIANAName(suite)
		}
		t.CipherSuites = suites
	}
	return t
}
