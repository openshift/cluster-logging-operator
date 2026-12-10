package outputs

import (
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	internalcontext "github.com/openshift/cluster-logging-operator/internal/api/context"
	internalobs "github.com/openshift/cluster-logging-operator/internal/api/observability"
	"github.com/openshift/cluster-logging-operator/internal/constants"
	"github.com/openshift/cluster-logging-operator/internal/utils"
	"github.com/openshift/cluster-logging-operator/test/matchers"
	corev1 "k8s.io/api/core/v1"
	v1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var _ = Describe("Validating outputs", func() {

	var (
		foo = "foo"
		bar = "bar"

		myRoleArn    = "arn:aws:iam::123456789012:role/my-role-to-assume"
		otherRoleArn = "arn:aws:iam::123456789012:role/other-role-to-assume"

		fooSecret = &corev1.Secret{
			ObjectMeta: v1.ObjectMeta{
				Name:      foo,
				Namespace: constants.OpenshiftNS,
			},
			Data: map[string][]byte{
				constants.AwsSecretAccessKey: []byte("some-key"),
				constants.AwsAccessKeyID:     []byte("some-key-id"),
				constants.AwsCredentialsKey:  []byte(myRoleArn),
			},
		}

		barSecret = &corev1.Secret{
			ObjectMeta: v1.ObjectMeta{
				Name:      bar,
				Namespace: constants.OpenshiftNS,
			},
			Data: map[string][]byte{
				constants.AwsSecretAccessKey: []byte("other-key"),
				constants.AwsAccessKeyID:     []byte("other-key-id"),
				constants.AwsCredentialsKey:  []byte(otherRoleArn),
			},
		}
	)

	// Helper function to create context
	createContext := func(outputs []obs.OutputSpec) internalcontext.ForwarderContext {
		return internalcontext.ForwarderContext{
			Forwarder: &obs.ClusterLogForwarder{
				Spec: obs.ClusterLogForwarderSpec{
					Outputs: outputs,
					Pipelines: []obs.PipelineSpec{
						{
							Name:       "dummy",
							OutputRefs: internalobs.Outputs(outputs).Names(),
						},
					},
				},
			},
			Secrets: map[string]*corev1.Secret{
				fooSecret.Name: fooSecret,
				barSecret.Name: barSecret,
			},
			AdditionalContext: utils.Options{},
		}
	}

	// Helper function to create CloudWatch output spec with AccessKey auth
	createAccessKeySpec := func(name, secretName string) obs.OutputSpec {
		return obs.OutputSpec{
			Name: name,
			Type: obs.OutputTypeCloudwatch,
			Cloudwatch: &obs.Cloudwatch{
				Authentication: &obs.AwsAuthentication{
					Type: obs.AwsAuthTypeAccessKey,
					AwsAccessKey: &obs.AwsAccessKey{
						KeySecret: obs.SecretReference{
							SecretName: secretName,
							Key:        constants.AwsSecretAccessKey,
						},
						KeyId: obs.SecretReference{
							SecretName: secretName,
							Key:        constants.AwsAccessKeyID,
						},
					},
				},
			},
		}
	}

	// Helper function to create CloudWatch output spec with IamRole auth
	createIAMRoleSpec := func(name, secretName string) obs.OutputSpec {
		return obs.OutputSpec{
			Name: name,
			Type: obs.OutputTypeCloudwatch,
			Cloudwatch: &obs.Cloudwatch{
				Authentication: &obs.AwsAuthentication{
					Type: obs.AwsAuthTypeIAMRole,
					IamRole: &obs.AwsRole{
						RoleARN: obs.SecretReference{
							SecretName: secretName,
							Key:        constants.AwsCredentialsKey,
						},
						Token: obs.BearerToken{
							From: obs.BearerTokenFromServiceAccount,
						},
					},
				},
			},
		}
	}

	Context("with multiple CloudWatch", func() {
		DescribeTable("when validating auth",
			func(outputs []obs.OutputSpec, expectedMessages []string) {
				context := createContext(outputs)
				Validate(context)
				Expect(context.Forwarder.Status.OutputConditions).To(HaveLen(len(outputs)))
				for i, message := range expectedMessages {
					Expect(context.Forwarder.Status.OutputConditions[i].Message).To(ContainSubstring(message))
				}
			},
			Entry("should accept multiple CloudWatch outputs with different static keys",
				[]obs.OutputSpec{createAccessKeySpec("output1", foo), createAccessKeySpec("output2", bar)},
				[]string{"is valid", "is valid"},
			),
			Entry("should accept CloudWatch outputs with one static key and one IAM role",
				[]obs.OutputSpec{createAccessKeySpec("output1", foo), createIAMRoleSpec("output2", foo)},
				[]string{"is valid", "is valid"},
			),
			Entry("should accept multiple CloudWatch outputs with same IAM role",
				[]obs.OutputSpec{createIAMRoleSpec("output1", foo), createIAMRoleSpec("output2", foo)},
				[]string{"is valid", "is valid"},
			),
			Entry("should accept multiple CloudWatch outputs with different IAM roles",
				[]obs.OutputSpec{createIAMRoleSpec("output1", foo), createIAMRoleSpec("output2", bar)},
				[]string{"is valid", "is valid"},
			),
			Entry("should accept multiple CloudWatch outputs with different IAM roles and static key",
				[]obs.OutputSpec{createIAMRoleSpec("output1", foo), createAccessKeySpec("output2", bar), createIAMRoleSpec("output3", bar)},
				[]string{"is valid", "is valid", "is valid"},
			),
		)
	})
	Context("when not referenced by any pipeline", func() {
		It("should generate a failure validation message", func() {
			outputName := "unreferenced"
			context := createContext([]obs.OutputSpec{
				{
					Name: outputName,
					Type: obs.OutputTypeHTTP,
					HTTP: &obs.HTTP{
						URLSpec: obs.URLSpec{
							URL: "http://nowhere",
						},
					},
				},
			})
			context.Forwarder.Spec.Pipelines[0].OutputRefs = []string{}
			Validate(context)
			Expect(context.Forwarder.Status.OutputConditions[0]).To(matchers.MatchCondition(outputName, false, obs.ReasonValidationFailure, ".*"))
		})
	})

	Context("with the otel collector implementation", func() {

		createContextWithCollector := func(collectorType obs.CollectorType, outputs []obs.OutputSpec) internalcontext.ForwarderContext {
			context := createContext(outputs)
			context.Forwarder.Spec.Collector = &obs.CollectorSpec{Type: collectorType}
			return context
		}

		It("should reject an output type the otelc generator cannot map", func() {
			outputName := "my-http"
			context := createContextWithCollector(obs.CollectorTypeOtel, []obs.OutputSpec{
				{
					Name: outputName,
					Type: obs.OutputTypeHTTP,
					HTTP: &obs.HTTP{
						URLSpec: obs.URLSpec{
							URL: "http://nowhere",
						},
					},
				},
			})
			Validate(context)
			Expect(context.Forwarder.Status.OutputConditions).To(HaveLen(1))
			Expect(context.Forwarder.Status.OutputConditions[0]).To(matchers.MatchCondition(outputName, false, obs.ReasonValidationFailure,
				fmt.Sprintf(`output %q of type %q is not supported by the otel collector implementation: supported output types are %s and %s`,
					outputName, obs.OutputTypeHTTP, obs.OutputTypeLokiStack, obs.OutputTypeOTLP)))
		})

		It("should accept the output types the otelc generator maps", func() {
			context := createContextWithCollector(obs.CollectorTypeOtel, []obs.OutputSpec{
				{
					Name: "my-lokistack",
					Type: obs.OutputTypeLokiStack,
					LokiStack: &obs.LokiStack{
						Target: obs.LokiStackTarget{
							Namespace: constants.OpenshiftNS,
							Name:      "my-loki",
						},
					},
				},
			})
			Validate(context)
			Expect(context.Forwarder.Status.OutputConditions).To(HaveLen(1))
			Expect(context.Forwarder.Status.OutputConditions[0]).To(matchers.MatchCondition("my-lokistack", true, obs.ReasonValidationSuccess, ".*"))
		})

		It("should reject configmap references whose mount directories collide", func() {
			// the OpenTelemetry operator's mount convention folds dots and
			// underscores to dashes: distinct configmap names, one directory
			caReference := func(configMapName string) *obs.ValueReference {
				return &obs.ValueReference{
					Key:           "ca-bundle.crt",
					ConfigMapName: configMapName,
				}
			}
			context := createContextWithCollector(obs.CollectorTypeOtel, []obs.OutputSpec{
				{
					Name: "first",
					Type: obs.OutputTypeOTLP,
					OTLP: &obs.OTLP{URL: "https://localhost:4318/v1/logs"},
					TLS: &obs.OutputTLSSpec{
						TLSSpec: obs.TLSSpec{CA: caReference("ca.one")},
					},
				},
				{
					Name: "second",
					Type: obs.OutputTypeOTLP,
					OTLP: &obs.OTLP{URL: "https://localhost:4318/v1/logs"},
					TLS: &obs.OutputTLSSpec{
						TLSSpec: obs.TLSSpec{CA: caReference("ca-one")},
					},
				},
				{
					Name: "third",
					Type: obs.OutputTypeOTLP,
					OTLP: &obs.OTLP{URL: "https://localhost:4318/v1/logs"},
					TLS: &obs.OutputTLSSpec{
						TLSSpec: obs.TLSSpec{CA: caReference("ca_one")},
					},
				},
			})
			Validate(context)

			// every output mounting the contested directory carries the
			// collision, and the message accounts for all conflicting
			// references, not only the most recently seen ones
			Expect(context.Forwarder.Status.OutputConditions).To(HaveLen(3))
			for _, condition := range context.Forwarder.Status.OutputConditions {
				Expect(condition).To(matchers.MatchCondition(
					strings.TrimPrefix(condition.Type, obs.ConditionTypeValidOutputPrefix), false,
					obs.ReasonValidationFailure,
					`.*the configmaps "ca.one" \(output "first"\), "ca-one" \(output "second"\), "ca_one" \(output "third"\) all mount to the directory "configmap-ca-one".*`))
			}
		})

		It("should not apply the otelc restriction to the vector collector", func() {
			context := createContextWithCollector(obs.CollectorTypeVector, []obs.OutputSpec{
				{
					Name: "my-http",
					Type: obs.OutputTypeHTTP,
					HTTP: &obs.HTTP{
						URLSpec: obs.URLSpec{
							URL: "http://nowhere",
						},
					},
				},
			})
			Validate(context)
			Expect(context.Forwarder.Status.OutputConditions).To(HaveLen(1))
			Expect(context.Forwarder.Status.OutputConditions[0]).To(matchers.MatchCondition("my-http", true, obs.ReasonValidationSuccess, ".*"))
		})
	})
})
