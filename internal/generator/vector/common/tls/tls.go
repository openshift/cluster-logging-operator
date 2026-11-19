package tls

import (
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	"github.com/openshift/cluster-logging-operator/internal/api/observability"
	"github.com/openshift/cluster-logging-operator/internal/generator/framework"
	"github.com/openshift/cluster-logging-operator/internal/generator/url"
	"github.com/openshift/cluster-logging-operator/internal/generator/vector/api/types/transport"
	"github.com/openshift/cluster-logging-operator/internal/generator/vector/helpers"
	"github.com/openshift/cluster-logging-operator/internal/utils"
)

const (
	ExcludeInsecureSkipVerify = "ExcludeInsecureSkipVerify"
)

var (
	emptyTLSConf = transport.TLS{}
)

// HasFileMaterial returns true when the resolved TLS conf carries any
// file-based material (CA, certificate, key, or key passphrase). It is the
// single definition shared by NewTlsEnabled and the output generators for
// deciding whether verification settings alone may enable TLS, so a spec
// reference that does not resolve (e.g. a ValueReference with a key but no
// secret/configmap name) never counts as file material.
func HasFileMaterial(conf *transport.TLS) bool {
	return conf != nil && (conf.CAFile != "" || conf.CRTFile != "" || conf.KeyFile != "" || conf.KeyPass != "")
}

func NewTlsEnabled(comp observability.TransportLayerSecurity, secrets observability.Secrets, op utils.Options, options ...framework.Option) *transport.TlsEnabled {
	tls := NewTls(comp, secrets, op, options...)
	if tls == nil {
		return nil
	}
	hasCertKeyPair := tls.CRTFile != "" && tls.KeyFile != ""
	// LOG-10600: verification settings (insecureSkipVerify) alone enable TLS,
	// but only when no TLS file material is configured. A half-configured
	// cert/key pair or a lone key passphrase must stay ignored as before:
	// vector requires crt_file and key_file together, and the operator does
	// not validate the generated config, so emitting a partial pair would
	// produce a config vector rejects outright.
	if tls.CAFile != "" || hasCertKeyPair || (tls.VerifyCertificate != nil && !HasFileMaterial(tls)) {
		return &transport.TlsEnabled{
			TLS:     *tls,
			Enabled: true,
		}
	}
	return nil
}
func NewTls(comp observability.TransportLayerSecurity, secrets observability.Secrets, op utils.Options, options ...framework.Option) (conf *transport.TLS) {
	if outURL, found := framework.HasOption(framework.URL, options); found {
		if !url.IsSecure(outURL.(string)) {
			return nil
		}
	}
	conf = &transport.TLS{}
	if comp != nil && comp.GetTlsSpec() != nil {
		spec := comp.GetTlsSpec()
		conf.CAFile = ValuePath(spec.CA, "%s")
		conf.CRTFile = ValuePath(spec.Certificate, "%s")
		conf.KeyFile = SecretPath(spec.Key, "%s")
		conf.KeyPass = secrets.AsString(spec.KeyPassphrase)
		if _, found := framework.HasOption(ExcludeInsecureSkipVerify, options); !found && comp.IsInsecureSkipVerify() {
			conf.VerifyCertificate = utils.GetPtr(false)
			conf.VerifyHostname = utils.GetPtr(false)
		}
	}
	SetTLSProfile(conf, op)
	if *conf == emptyTLSConf {
		return nil
	}
	return conf
}

// SetTLSProfile updates the tls, cipher, and curve specs from the options given
func SetTLSProfile(t *transport.TLS, op utils.Options) *transport.TLS {
	if version, found := op[framework.MinTLSVersion]; found {
		t.MinTlsVersion = version.(string)
	}
	if ciphers, found := op[framework.Ciphers]; found {
		t.CipherSuites = ciphers.(string)
	}
	if groups, found := op[framework.Groups]; found {
		t.Curves = groups.(string)
	}
	return t
}

func ValuePath(resource *obs.ValueReference, formatter ...string) string {
	if resource == nil {
		return ""
	}
	if resource.SecretName != "" {
		return helpers.SecretPath(resource.SecretName, resource.Key, formatter...)
	} else if resource.ConfigMapName != "" {
		return helpers.ConfigPath(resource.ConfigMapName, resource.Key, formatter...)
	}
	return ""
}

func SecretPath(resource *obs.SecretReference, formatter ...string) string {
	if resource == nil || resource.SecretName == "" {
		return ""
	}
	return helpers.SecretPath(resource.SecretName, resource.Key, formatter...)
}
