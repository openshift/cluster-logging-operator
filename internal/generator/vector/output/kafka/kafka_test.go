package kafka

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
	"github.com/openshift/cluster-logging-operator/internal/utils"
	. "github.com/openshift/cluster-logging-operator/test/matchers"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

var _ = Describe("Generate vector config", func() {
	const (
		secretName = "kafka-receiver-1"
	)

	var (
		adapter *adapters.Output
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
			},
		}
		saslAuth = &obs.SASLAuthentication{
			Username: &obs.SecretReference{
				Key:        constants.ClientUsername,
				SecretName: secretName,
			},
			Password: &obs.SecretReference{
				Key:        constants.ClientPassword,
				SecretName: secretName,
			},
		}
		initOutput = func() obs.OutputSpec {
			return obs.OutputSpec{
				Type: obs.OutputTypeKafka,
				Name: "kafka-receiver",
				Kafka: &obs.Kafka{
					URL:   "tcp://broker1-kafka.svc.messaging.cluster.local:9092/topic",
					Topic: "build_complete",
				},
			}
		}

		secrets = map[string]*corev1.Secret{
			secretName: {
				Data: map[string][]byte{
					constants.ClientUsername:     []byte("testuser"),
					constants.ClientPassword:     []byte("testpass"),
					constants.ClientPrivateKey:   []byte("akey"),
					constants.ClientCertKey:      []byte("acert"),
					constants.TrustedCABundleKey: []byte("aca"),
				},
			},
		}
	)

	DescribeTable("for kafka output", func(expFile string, op utils.Options, visit func(spec *obs.OutputSpec)) {
		exp, err := tomlContent.ReadFile(expFile)
		if err != nil {
			Fail(fmt.Sprintf("Error reading the file %q with exp config: %v", expFile, err))
		}
		outputSpec := initOutput()
		if visit != nil {
			visit(&outputSpec)
		}
		adapter = adapters.NewOutput(outputSpec)
		id, sink, transforms := New(helpers.MakeID(outputSpec.Name), adapter, []string{"pipeline_1", "pipeline_2"}, secrets, op)
		Expect(exp).To(EqualConfigFrom(api.NewConfig(func(c *api.Config) {
			c.Sinks[id] = sink
			c.AddTransforms(transforms)
		})))
	},
		Entry("with plaintext sasl, to single topic", "kafka_sasl_plaintext_single_topic.toml", framework.NoOptions, func(spec *obs.OutputSpec) {
			spec.Kafka.Authentication = &obs.KafkaAuthentication{
				SASL: saslAuth,
			}
		}),
		Entry("with plaintext sasl, to single topic", "kafka_sasl_with_tls_single_topic.toml", framework.NoOptions, func(spec *obs.OutputSpec) {
			spec.Kafka.Authentication = &obs.KafkaAuthentication{
				SASL: saslAuth,
			}
			spec.TLS = tlsSpec
		}),
		Entry("with tls sasl, with SCRAM-SHA-256 mechanism to single topic", "kafka_insecure_skipverify.toml", framework.NoOptions, func(spec *obs.OutputSpec) {
			spec.Kafka.URL = "tls://broker1-kafka.svc.messaging.cluster.local:9092/mytopic"
			spec.Kafka.Topic = ""
			spec.TLS = tlsSpec
			tlsSpec.InsecureSkipVerify = true

		}),
		Entry("without security", "kafka_no_security.toml", framework.NoOptions, func(spec *obs.OutputSpec) {
			spec.Kafka.URL = "tcp://broker1-kafka.svc.messaging.cluster.local:9092/topic"
			spec.Kafka.Topic = ""
		}),
		Entry("without custom topic template", "kafka_custom_topic.toml", framework.NoOptions, func(spec *obs.OutputSpec) {
			spec.Kafka.URL = "tcp://broker1-kafka.svc.messaging.cluster.local:9092"
			spec.Kafka.Topic = `foo-bar{.log_type||"none"}`
		}),
		Entry("with NOT tls brokers", "kafka_not_tls_brokers.toml", framework.NoOptions, func(spec *obs.OutputSpec) {
			spec.Kafka.URL = ""
			spec.Kafka.Topic = ""
			spec.Kafka.Brokers = []obs.BrokerURL{`tcp://broker1:9092`, `tcp://broker2:9092`, `tcp://broker3:9092`}
		}),
		Entry("with NOT tls brokers and insecureSkipVerify only (LOG-10600)", "kafka_not_tls_brokers_insecure_skipverify.toml", framework.NoOptions, func(spec *obs.OutputSpec) {
			spec.Kafka.URL = ""
			spec.Kafka.Topic = ""
			spec.Kafka.Brokers = []obs.BrokerURL{`tcp://broker1:9092`, `tcp://broker2:9092`, `tcp://broker3:9092`}
			spec.TLS = &obs.OutputTLSSpec{
				InsecureSkipVerify: true,
			}
		}),
		Entry("with NOT tls brokers, CA, and insecureSkipVerify (LOG-10600)", "kafka_not_tls_brokers_ca_insecure_skipverify.toml", framework.NoOptions, func(spec *obs.OutputSpec) {
			spec.Kafka.URL = ""
			spec.Kafka.Topic = ""
			spec.Kafka.Brokers = []obs.BrokerURL{`tcp://broker1:9092`, `tcp://broker2:9092`, `tcp://broker3:9092`}
			spec.TLS = &obs.OutputTLSSpec{
				TLSSpec: obs.TLSSpec{
					CA: &obs.ValueReference{
						Key:        constants.TrustedCABundleKey,
						SecretName: secretName,
					},
				},
				InsecureSkipVerify: true,
			}
		}),
		Entry("with NOT tls brokers, insecureSkipVerify, and a certificate without key (LOG-10600)", "kafka_not_tls_brokers_insecure_skipverify.toml", framework.NoOptions, func(spec *obs.OutputSpec) {
			spec.Kafka.URL = ""
			spec.Kafka.Topic = ""
			spec.Kafka.Brokers = []obs.BrokerURL{`tcp://broker1:9092`, `tcp://broker2:9092`, `tcp://broker3:9092`}
			spec.TLS = &obs.OutputTLSSpec{
				TLSSpec: obs.TLSSpec{
					Certificate: &obs.ValueReference{
						Key:        constants.ClientCertKey,
						SecretName: secretName,
					},
				},
				InsecureSkipVerify: true,
			}
		}),
		Entry("with NOT tls brokers, insecureSkipVerify, and an unresolvable CA reference (LOG-10600)", "kafka_not_tls_brokers_insecure_skipverify.toml", framework.NoOptions, func(spec *obs.OutputSpec) {
			spec.Kafka.URL = ""
			spec.Kafka.Topic = ""
			spec.Kafka.Brokers = []obs.BrokerURL{`tcp://broker1:9092`, `tcp://broker2:9092`, `tcp://broker3:9092`}
			spec.TLS = &obs.OutputTLSSpec{
				TLSSpec: obs.TLSSpec{
					CA: &obs.ValueReference{
						Key: constants.TrustedCABundleKey,
					},
				},
				InsecureSkipVerify: true,
			}
		}),
		Entry("with tuning", "kafka_tuning.toml", framework.NoOptions, func(spec *obs.OutputSpec) {
			spec.Kafka.URL = "tcp://broker1-kafka.svc.messaging.cluster.local:9092/topic"
			spec.Kafka.Topic = ""
			spec.Kafka.Tuning = &obs.KafkaTuningSpec{
				DeliveryMode: obs.DeliveryModeAtLeastOnce,
				MaxWrite:     utils.GetPtr(resource.MustParse("10M")),
			}
		}),
		Entry("with tls sasl, with SCRAM-SHA-256 mechanism to single topic and custom CA", "kafka_sasl_ca_with_tls.toml", framework.NoOptions, func(spec *obs.OutputSpec) {
			spec.Kafka.URL = "tls://broker1-kafka.svc.messaging.cluster.local:9092/mytopic"
			spec.Kafka.Topic = "topic"
			spec.TLS = &obs.OutputTLSSpec{
				TLSSpec: obs.TLSSpec{
					CA: &obs.ValueReference{
						Key:        constants.TrustedCABundleKey,
						SecretName: secretName,
					},
				},
			}
			spec.Kafka.Authentication = &obs.KafkaAuthentication{
				SASL: saslAuth,
			}
			spec.Kafka.Authentication.SASL.Mechanism = SASL_SCRAM_256
		}),
	)
})
