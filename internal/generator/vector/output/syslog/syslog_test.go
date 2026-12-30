package syslog_test

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	"github.com/openshift/cluster-logging-operator/internal/constants"
	"github.com/openshift/cluster-logging-operator/internal/generator/framework"
	"github.com/openshift/cluster-logging-operator/internal/generator/vector/adapters"
	"github.com/openshift/cluster-logging-operator/internal/generator/vector/api"
	"github.com/openshift/cluster-logging-operator/internal/generator/vector/helpers"
	"github.com/openshift/cluster-logging-operator/internal/generator/vector/output/syslog"
	. "github.com/openshift/cluster-logging-operator/test/matchers"
	corev1 "k8s.io/api/core/v1"
)

var _ = Describe("vector syslog clf output", func() {

	const (
		secretName = "syslog-tls"
	)

	var (
		tlsSpec = &obs.OutputTLSSpec{
			TLSSpec: obs.TLSSpec{
				CA: &obs.ValueReference{
					Key:        constants.TrustedCABundleKey,
					SecretName: secretName,
				},
				Certificate: &obs.ValueReference{
					Key:        constants.ClientCertKey,
					SecretName: secretName,
				},
				Key: &obs.SecretReference{
					Key:        constants.ClientPrivateKey,
					SecretName: secretName,
				},
				KeyPassphrase: &obs.SecretReference{
					Key:        constants.Passphrase,
					SecretName: secretName,
				},
			},
		}

		initOutput = func() obs.OutputSpec {
			return obs.OutputSpec{
				Type: obs.OutputTypeSyslog,
				Name: "example",
				Syslog: &obs.Syslog{
					RFC: obs.SyslogRFC5424,
					URL: "tcp://logserver:514",
				},
			}
		}
		secrets = map[string]*corev1.Secret{
			secretName: {
				Data: map[string][]byte{
					"passphrase":    []byte("mysecretpassword"),
					"tls.key":       []byte("boo"),
					"tls.crt":       []byte("bar"),
					"ca-bundle.crt": []byte("baz"),
				},
			},
		}
	)
	DescribeTable("#New", func(expFile string, visit func(spec *obs.OutputSpec), tune bool) {
		exp, err := tomlContent.ReadFile(expFile)
		if err != nil {
			Fail(fmt.Sprintf("Error reading the file %q with exp config: %v", expFile, err))
		}
		outputSpec := initOutput()
		if visit != nil {
			visit(&outputSpec)
		}

		adapter := adapters.NewOutput(outputSpec)
		id, sink, transforms := syslog.New(helpers.MakeID(outputSpec.Name), adapter, []string{"application"}, secrets, framework.NoOptions)
		Expect(exp).To(EqualConfigFrom(api.NewConfig(func(c *api.Config) {
			c.Sinks[id] = sink
			c.AddTransforms(transforms)
		})))
	},
		Entry("should configure TCP with defaults", "tcp_with_defaults.toml", func(spec *obs.OutputSpec) {
			spec.Syslog.URL = "tcp://logserver:514"
		}, false),

		Entry("should configure UDP with every setting", "udp_with_every_setting.toml", func(spec *obs.OutputSpec) {
			spec.Syslog = &obs.Syslog{
				URL:        "udp://logserver:514",
				RFC:        obs.SyslogRFC3164,
				Facility:   "kern",
				Severity:   "critical",
				AppName:    "appName",
				MsgId:      "msgID",
				ProcId:     "procID",
				PayloadKey: "{.plKey}",
			}
		}, false),

		Entry("should configure with defaults RFC3164", "rfc3164_with_defaults.toml", func(spec *obs.OutputSpec) {
			spec.Syslog = &obs.Syslog{
				URL: "udp://logserver:514",
				RFC: obs.SyslogRFC3164,
			}
		}, false),

		Entry("should configure TLS with insecureSkipVerify and no CA, certificate, or key (LOG-10600)", "tls_insecure_skip_verify.toml", func(spec *obs.OutputSpec) {
			spec.Syslog.URL = "tls://logserver:6514"
			spec.TLS = &obs.OutputTLSSpec{
				InsecureSkipVerify: true,
			}
		}, false),

		Entry("should not configure TLS with insecureSkipVerify and a non-secure URL (LOG-10600)", "tcp_with_defaults.toml", func(spec *obs.OutputSpec) {
			spec.TLS = &obs.OutputTLSSpec{
				InsecureSkipVerify: true,
			}
		}, false),

		Entry("should configure TLS with log record field references", "tls_with_field_references.toml", func(spec *obs.OutputSpec) {
			spec.TLS = tlsSpec
			spec.Syslog = &obs.Syslog{
				URL:        "tls://logserver:6514",
				RFC:        obs.SyslogRFC5424,
				Facility:   `{.structured.facility||"user"}`,
				Severity:   `{.structured.severity||"informational"}`,
				AppName:    `{.structured.app_name||"none"}`,
				MsgId:      `{.structured.msg_id||"none"}`,
				ProcId:     `{.structured proc_id||"none"}`,
				PayloadKey: `{.payload_key}`,
			}
		}, false),

		Entry("should set buffer tuning parameters", "tcp_with_tuning.toml", func(spec *obs.OutputSpec) {
			spec.Syslog.URL = "tcp://logserver:514"
			spec.Syslog.Tuning = &obs.SyslogTuningSpec{
				DeliveryMode: obs.DeliveryModeAtLeastOnce,
			}
		}, true),

		Entry("should configure KubernetesMinimal enrichment", "tcp_with_kubernetes_minimal_enrichment.toml", func(spec *obs.OutputSpec) {
			spec.Syslog.URL = "tcp://logserver:514"
			spec.Syslog.Enrichment = obs.EnrichmentTypeKubernetesMinimal
		}, false),
	)

})
