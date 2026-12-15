package deployment

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/openshift/cluster-logging-operator/internal/runtime"
	obsruntime "github.com/openshift/cluster-logging-operator/internal/runtime/observability"
	corev1 "k8s.io/api/core/v1"

	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	"github.com/openshift/cluster-logging-operator/internal/constants"
	framework "github.com/openshift/cluster-logging-operator/test/framework/e2e"
	apps "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Test collector deployment type", func() {
	const (
		receiverPort = 8080
		receiverName = "http-audit"
	)
	var (
		err              error
		forwarder        *obs.ClusterLogForwarder
		forwarderName    = "my-forwarder"
		fluentDeployment *apps.Deployment
		deployNS         string
		e2e              = framework.NewE2ETestFramework()
		serviceAccount   *corev1.ServiceAccount
	)

	Describe("with vector collector", func() {
		BeforeEach(func() {
			deployNS = e2e.CreateTestNamespace()
			fluentDeployment, err = e2e.DeployFluentdReceiverWithConf(deployNS, true, framework.FluentConfHTTPWithTLS)
			Expect(err).To(BeNil())
			logStore := e2e.LogStores[fluentDeployment.GetName()]

			if serviceAccount, err = e2e.BuildAuthorizationFor(deployNS, forwarderName).
				AllowClusterRole(framework.ClusterRoleCollectAuditLogs).Create(); err != nil {
				Fail(err.Error())
			}

			httpReceiverServiceName := fmt.Sprintf("%s-%s", forwarderName, receiverName)
			httpReceiverEndpoint := fmt.Sprintf("https://%s.%s.svc.cluster.local:%d", httpReceiverServiceName, deployNS, receiverPort)

			if err = e2e.DeployCURLLogGeneratorWithNamespaceAndEndpoint(deployNS, httpReceiverEndpoint); err != nil {
				Fail(fmt.Sprintf("unable to deploy log generator %v.", err))
			}

			forwarder = obsruntime.NewClusterLogForwarder(deployNS, forwarderName, runtime.Initialize, func(clf *obs.ClusterLogForwarder) {
				clf.Spec.ServiceAccount.Name = serviceAccount.Name
				clf.Spec.Inputs = []obs.InputSpec{
					{
						Name: receiverName,
						Type: obs.InputTypeReceiver,
						Receiver: &obs.ReceiverSpec{
							Type: obs.ReceiverTypeHTTP,
							Port: receiverPort,
							HTTP: &obs.HTTPReceiver{
								Format: obs.HTTPReceiverFormatKubeAPIAudit,
							},
						},
					},
				}
				clf.Spec.Outputs = []obs.OutputSpec{
					{
						Name: "httpout-audit",
						Type: obs.OutputTypeHTTP,
						HTTP: &obs.HTTP{
							URLSpec: obs.URLSpec{
								URL: fmt.Sprintf("%s/logs/audit", logStore.ClusterLocalEndpoint()),
							},
							Method: "POST",
						},
						TLS: &obs.OutputTLSSpec{
							InsecureSkipVerify: true,
							TLSSpec: obs.TLSSpec{
								CA: &obs.ValueReference{
									Key:        constants.TrustedCABundleKey,
									SecretName: framework.FluentdSecretName,
								},
							},
						},
					},
				}
				clf.Spec.Pipelines = []obs.PipelineSpec{
					{
						Name:       "input-receiver-logs",
						OutputRefs: []string{"httpout-audit"},
						InputRefs:  []string{"http-audit"},
					},
				}
			})
		})

		// verifyReceiverOnlyDeployment asserts the collector runs as a Deployment, holds no
		// metadata-reader or SCC RBAC, and that logs are forwarded end-to-end
		verifyReceiverOnlyDeployment := func() {
			Expect(e2e.CreateObservabilityClusterLogForwarder(forwarder)).To(Succeed(), "Exp. to create instance of ClusterLogForwarder")
			Expect(e2e.WaitForDeployment(forwarder.Namespace, forwarder.Name, 5*time.Second, 3*time.Minute)).To(Succeed(), "Exp. the collector to deploy as a deployment")

			ctx := context.TODO()
			_, err := e2e.KubeClient.AppsV1().DaemonSets(forwarder.Namespace).Get(ctx, forwarder.Name, metav1.GetOptions{})
			Expect(apierrors.IsNotFound(err)).To(BeTrue(), "Exp. no DaemonSet for a receiver-only collector")

			crbName := fmt.Sprintf("metadata-reader-%s-%s", deployNS, serviceAccount.Name)
			_, err = e2e.KubeClient.RbacV1().ClusterRoleBindings().Get(ctx, crbName, metav1.GetOptions{})
			Expect(apierrors.IsNotFound(err)).To(BeTrue(), "Exp. no metadata-reader ClusterRoleBinding")

			sccRoleName := fmt.Sprintf("%s-%s-scc", forwarderName, serviceAccount.Name)
			_, err = e2e.KubeClient.RbacV1().Roles(deployNS).Get(ctx, sccRoleName, metav1.GetOptions{})
			Expect(apierrors.IsNotFound(err)).To(BeTrue(), "Exp. no SCC Role")
			_, err = e2e.KubeClient.RbacV1().RoleBindings(deployNS).Get(ctx, fmt.Sprintf("%s-scc", forwarderName), metav1.GetOptions{})
			Expect(apierrors.IsNotFound(err)).To(BeTrue(), "Exp. no SCC RoleBinding")

			logStore := e2e.LogStores[fluentDeployment.GetName()]
			Expect(logStore.HasAuditLogs(framework.DefaultWaitForLogsTimeout)).To(BeTrue(), "exp. to find some audit logs")

			collectedLogs, err := logStore.RetrieveLogs()
			Expect(err).To(BeNil())
			auditLogsStr, ok := collectedLogs["audit"]
			Expect(ok).To(BeTrue())
			auditLogs := map[string]interface{}{}
			err = json.Unmarshal([]byte(auditLogsStr), &auditLogs)
			Expect(err).To(BeNil(), auditLogsStr)

			message, ok := auditLogs["log_message"]
			Expect(ok).To(BeTrue())
			Expect(message).To(Not(BeEmpty()))
		}

		It("should be a deployment when http receiver is the only input", func() {
			verifyReceiverOnlyDeployment()
		})

		When("an output is tuned for AtLeastOnce delivery", func() {
			It("should still be a deployment without metadata-reader or SCC RBAC", func() {
				forwarder.Spec.Outputs[0].HTTP.Tuning = &obs.HTTPTuningSpec{BaseOutputTuningSpec: obs.BaseOutputTuningSpec{DeliveryMode: obs.DeliveryModeAtLeastOnce}}
				verifyReceiverOnlyDeployment()
			})
		})

		AfterEach(func() {
			e2e.Cleanup()
		})
	})

})
