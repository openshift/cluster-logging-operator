package observability_test

import (
	"context"
	"fmt"
	"time"

	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	"github.com/openshift/cluster-logging-operator/internal/auth"
	"github.com/openshift/cluster-logging-operator/internal/controller/observability"
	"github.com/openshift/cluster-logging-operator/internal/factory"
	"github.com/openshift/cluster-logging-operator/internal/runtime"
	obsruntime "github.com/openshift/cluster-logging-operator/internal/runtime/observability"
	. "github.com/openshift/cluster-logging-operator/test/matchers"

	"github.com/openshift/cluster-logging-operator/internal/collector/common"
	"github.com/openshift/cluster-logging-operator/internal/utils"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	configv1 "github.com/openshift/api/config/v1"
	securityv1 "github.com/openshift/api/security/v1"
	apicontext "github.com/openshift/cluster-logging-operator/internal/api/context"
	"github.com/openshift/cluster-logging-operator/internal/constants"
	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	cli "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// The intent of these tests is to verify the nuances of the round trip reconciliation process for outcomes such as:
// * ensuring the cluster-wide proxy certs are mounted into the container
// * the collector is deployed as a DaemonSet or Deployment based upon the available inputs
var _ = Describe("Reconciling the Collector", func() {
	defer GinkgoRecover()

	_ = monitoringv1.AddToScheme(scheme.Scheme)
	_ = securityv1.Install(scheme.Scheme)
	_ = configv1.Install(scheme.Scheme)

	const (
		namespaceName = "mylogging"
		secretName    = "mysecrets"
		clfName       = "mycollector"
		clusterID     = "12345"
		saName        = "my-sa"
	)
	var (
		serviceAccount  = runtime.NewServiceAccount(namespaceName, "my-sa")
		collectorSecret = &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      secretName,
				Namespace: namespaceName,
			},
		}

		// Adding ns and label to account for addSecurityLabelsToNamespace() added in LOG-2620
		namespace = &corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{
				Labels: map[string]string{"test": "true"},
				Name:   namespaceName,
			},
		}
		client    cli.Client
		forwarder = obsruntime.NewClusterLogForwarder(namespaceName, clfName, runtime.Initialize, func(clf *obs.ClusterLogForwarder) {
			clf.Spec.ServiceAccount = obs.ServiceAccount{
				Name: saName,
			}
		})
		receiverForwarder = obsruntime.NewClusterLogForwarder(namespaceName, clfName, runtime.Initialize, func(clf *obs.ClusterLogForwarder) {
			clf.Spec = obs.ClusterLogForwarderSpec{
				Inputs: []obs.InputSpec{
					{
						Name: "myreceiver",
						Type: obs.InputTypeReceiver,
						Receiver: &obs.ReceiverSpec{
							Type: obs.ReceiverTypeSyslog,
						},
					},
				},
				ServiceAccount: obs.ServiceAccount{
					Name: saName,
				},
			}
		})
	)

	Context("#ReconcileCollector", func() {
		var (
			customCABundle = `
                  -----BEGIN CERTIFICATE-----
                  <PEM_ENCODED_CERT1>
                  -----END CERTIFICATE-------
                  -----BEGIN CERTIFICATE-----
                  <PEM_ENCODED_CERT2>
                  -----END CERTIFICATE-------
                `
			customCABundlerHash, _ = utils.CalculateMD5Hash(customCABundle)
			resourceNames          *factory.ForwarderResourceNames
			trustedCABundleVolume  = corev1.Volume{
				Name: constants.VolumeNameTrustedCA,
				VolumeSource: corev1.VolumeSource{
					ConfigMap: &corev1.ConfigMapVolumeSource{
						LocalObjectReference: corev1.LocalObjectReference{
							Name: "changeme",
						},
						Items: []corev1.KeyToPath{
							{
								Key:  constants.TrustedCABundleKey,
								Path: constants.TrustedCABundleMountFile,
							},
						},
					},
				},
			}
			trustedCABundleVolumeMount = corev1.VolumeMount{
				Name:      constants.VolumeNameTrustedCA,
				ReadOnly:  true,
				MountPath: constants.TrustedCABundleMountDir,
			}
			collectorCABundle = &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "changeme",
					Namespace: namespaceName,
					Labels: map[string]string{
						constants.InjectTrustedCABundleLabel: "true",
					},
					OwnerReferences: []metav1.OwnerReference{
						{
							Kind:       "ClusterLogForwarder",
							Name:       clfName,
							APIVersion: "observability.openshift.io/v1",
							Controller: utils.GetPtr(true),
						},
					},
				},
				Data: map[string]string{
					constants.TrustedCABundleKey: "",
				},
			}

			beforeEach = func() {
				resourceNames = factory.ResourceNames(*forwarder)
				collectorCABundle.Name = resourceNames.CaTrustBundle
				trustedCABundleVolume.ConfigMap.Name = resourceNames.CaTrustBundle
				client = fake.NewFakeClient(
					collectorSecret,
					collectorCABundle,
					namespace,
					serviceAccount,
				)
			}
			reconcileCollector = func(clf *obs.ClusterLogForwarder) {

				context := apicontext.ForwarderContext{
					Client:    client,
					Reader:    client,
					Forwarder: clf,
					ClusterID: clusterID,
					Secrets:   map[string]*corev1.Secret{},
				}

				Expect(observability.ReconcileCollector(context, 1*time.Millisecond, 1*time.Millisecond)).Should(Succeed())
			}
			podTemplateSpecFromDeployment = func(obj cli.Object) corev1.PodTemplateSpec {
				d := obj.(*appsv1.Deployment)
				return d.Spec.Template
			}
			podTemplateFromDaemonSet = func(obj cli.Object) corev1.PodTemplateSpec {
				ds := obj.(*appsv1.DaemonSet)
				return ds.Spec.Template
			}
		)
		It("should deploy services for input receivers", func() {
			clf := obsruntime.NewClusterLogForwarder(namespaceName, clfName, runtime.Initialize, func(clf *obs.ClusterLogForwarder) {
				clf.Spec = obs.ClusterLogForwarderSpec{
					Inputs: []obs.InputSpec{
						{
							Name:        obs.InputTypeApplication.String(),
							Type:        obs.InputTypeApplication,
							Application: &obs.Application{},
						},
						{
							Name: "mysyslog",
							Type: obs.InputTypeReceiver,
							Receiver: &obs.ReceiverSpec{
								Port: 12345,
								Type: obs.ReceiverTypeSyslog,
							},
						},
						{
							Name: "myhttp",
							Type: obs.InputTypeReceiver,
							Receiver: &obs.ReceiverSpec{
								Port: 12345,
								Type: obs.ReceiverTypeHTTP,
								HTTP: &obs.HTTPReceiver{},
							},
						},
					},
					ServiceAccount: obs.ServiceAccount{
						Name: saName,
					},
				}
			})
			beforeEach()
			reconcileCollector(clf)

			for _, input := range clf.Spec.Inputs {
				if input.Type == obs.InputTypeReceiver {
					key := types.NamespacedName{Name: resourceNames.GenerateInputServiceName(input.Name), Namespace: namespaceName}
					service := &corev1.Service{}
					Expect(client.Get(context.TODO(), key, service)).Should(Succeed(), "Exp. to create a Service for input:", input.Name)
				}
			}
		})
		Context("RBAC grants follow the workload shape", func() {
			var (
				crbKey  = types.NamespacedName{Name: fmt.Sprintf("metadata-reader-%s-%s", namespaceName, saName)}
				roleKey = types.NamespacedName{Namespace: namespaceName, Name: fmt.Sprintf("%s-%s-scc", clfName, saName)}
				rbKey   = types.NamespacedName{Namespace: namespaceName, Name: fmt.Sprintf("%s-scc", clfName)}
			)
			bufferedReceiverForwarder := func() *obs.ClusterLogForwarder {
				clf := receiverForwarder.DeepCopy()
				clf.Spec.Outputs = []obs.OutputSpec{
					{
						Name: "myoutput",
						Type: obs.OutputTypeHTTP,
						HTTP: &obs.HTTP{
							URLSpec: obs.URLSpec{URL: "http://localhost:8080"},
							Tuning:  &obs.HTTPTuningSpec{BaseOutputTuningSpec: obs.BaseOutputTuningSpec{DeliveryMode: obs.DeliveryModeAtLeastOnce}},
						},
					},
				}
				clf.Spec.Pipelines = []obs.PipelineSpec{{Name: "mypipeline", InputRefs: []string{"myreceiver"}, OutputRefs: []string{"myoutput"}}}
				return clf
			}
			DescribeTable("should not grant metadata-reader or logging-scc to receiver-only collectors", func(clf *obs.ClusterLogForwarder) {
				beforeEach()
				reconcileCollector(clf)

				Expect(client.Get(context.TODO(), crbKey, &rbacv1.ClusterRoleBinding{})).ToNot(Succeed(), "Exp. no metadata-reader binding")
				Expect(client.Get(context.TODO(), roleKey, &rbacv1.Role{})).ToNot(Succeed(), "Exp. no SCC role")
				Expect(client.Get(context.TODO(), rbKey, &rbacv1.RoleBinding{})).ToNot(Succeed(), "Exp. no SCC rolebinding")

				key := types.NamespacedName{Name: clfName, Namespace: namespaceName}
				Expect(client.Get(context.TODO(), key, &appsv1.Deployment{})).To(Succeed(), "Exp. a Deployment")
				Expect(client.Get(context.TODO(), key, &appsv1.DaemonSet{})).ToNot(Succeed(), "Exp. no DaemonSet")
			},
				Entry("when unbuffered", receiverForwarder),
				Entry("when buffered", bufferedReceiverForwarder()),
			)
			It("should prune a stale metadata-reader binding for the service account of a receiver-only collector", func() {
				beforeEach()
				Expect(client.Create(context.TODO(), auth.NewMetaDataReaderClusterRoleBinding(namespaceName, saName))).To(Succeed())
				reconcileCollector(receiverForwarder.DeepCopy())

				Expect(client.Get(context.TODO(), crbKey, &rbacv1.ClusterRoleBinding{})).ToNot(Succeed(), "Exp. the stale binding to be pruned")
			})
			It("should not prune the binding when a sibling forwarder with the same service account still needs it", func() {
				beforeEach()
				Expect(client.Create(context.TODO(), auth.NewMetaDataReaderClusterRoleBinding(namespaceName, saName))).To(Succeed())
				sibling := forwarder.DeepCopy()
				sibling.Name = "sibling"
				sibling.Spec.Inputs = []obs.InputSpec{{Name: "myapps", Type: obs.InputTypeApplication, Application: &obs.Application{}}}
				Expect(client.Create(context.TODO(), sibling)).To(Succeed())
				reconcileCollector(receiverForwarder.DeepCopy())

				Expect(client.Get(context.TODO(), crbKey, &rbacv1.ClusterRoleBinding{})).To(Succeed(), "Exp. the binding to remain for the sibling")
			})
			It("should grant metadata-reader and logging-scc to a DaemonSet collector", func() {
				clf := forwarder.DeepCopy()
				clf.Spec.Inputs = []obs.InputSpec{{Name: "myapps", Type: obs.InputTypeApplication, Application: &obs.Application{}}}
				beforeEach()
				reconcileCollector(clf)

				Expect(client.Get(context.TODO(), crbKey, &rbacv1.ClusterRoleBinding{})).To(Succeed())
				Expect(client.Get(context.TODO(), roleKey, &rbacv1.Role{})).To(Succeed())
				Expect(client.Get(context.TODO(), rbKey, &rbacv1.RoleBinding{})).To(Succeed())
				key := types.NamespacedName{Name: clfName, Namespace: namespaceName}
				Expect(client.Get(context.TODO(), key, &appsv1.DaemonSet{})).To(Succeed(), "Exp. a DaemonSet")
				Expect(client.Get(context.TODO(), key, &appsv1.Deployment{})).ToNot(Succeed(), "Exp. no Deployment")
			})
		})
		DescribeTable("should deploy resources to support metrics collection", func(clf *obs.ClusterLogForwarder) {
			beforeEach()
			reconcileCollector(clf)

			key := types.NamespacedName{Name: clfName, Namespace: namespaceName}
			service := &corev1.Service{}
			Expect(client.Get(context.TODO(), key, service)).Should(Succeed(), "Exp. to create a Service for metrics")

			By("verifying the full profile ServiceMonitor")
			fullSM := &monitoringv1.ServiceMonitor{}
			Expect(client.Get(context.TODO(), key, fullSM)).Should(Succeed(), "Exp. to create a full profile ServiceMonitor")
			Expect(fullSM.Labels[constants.LabelMetricsCollectionProfile]).To(Equal(constants.MetricsCollectionProfileFull))
			Expect(fullSM.Spec.Endpoints).ToNot(BeEmpty())
			Expect(fullSM.Spec.Endpoints[0].MetricRelabelConfigs).To(HaveLen(1), "full profile should only have the rename rule")

			By("verifying the minimal profile ServiceMonitor")
			minimalKey := types.NamespacedName{Name: constants.MetricsCollectionProfileMinimal + "-" + clfName, Namespace: namespaceName}
			minimalSM := &monitoringv1.ServiceMonitor{}
			Expect(client.Get(context.TODO(), minimalKey, minimalSM)).Should(Succeed(), "Exp. to create a minimal profile ServiceMonitor")
			Expect(minimalSM.Labels[constants.LabelMetricsCollectionProfile]).To(Equal(constants.MetricsCollectionProfileMinimal))
			Expect(minimalSM.Spec.Endpoints).ToNot(BeEmpty())
			Expect(minimalSM.Spec.Endpoints[0].MetricRelabelConfigs).To(HaveLen(3), "minimal profile should have rename + keep + drop")
			Expect(string(minimalSM.Spec.Endpoints[0].MetricRelabelConfigs[1].Action)).To(Equal("keep"))
			Expect(string(minimalSM.Spec.Endpoints[0].MetricRelabelConfigs[2].Action)).To(Equal("drop"))

			By("verifying the telemetry profile ServiceMonitor")
			telemetryKey := types.NamespacedName{Name: constants.MetricsCollectionProfileTelemetry + "-" + clfName, Namespace: namespaceName}
			telemetrySM := &monitoringv1.ServiceMonitor{}
			Expect(client.Get(context.TODO(), telemetryKey, telemetrySM)).Should(Succeed(), "Exp. to create a telemetry profile ServiceMonitor")
			Expect(telemetrySM.Labels[constants.LabelMetricsCollectionProfile]).To(Equal(constants.MetricsCollectionProfileTelemetry))
			Expect(telemetrySM.Spec.Endpoints).ToNot(BeEmpty())
			Expect(telemetrySM.Spec.Endpoints[0].MetricRelabelConfigs).To(HaveLen(2), "telemetry profile should have rename + keep")
			Expect(string(telemetrySM.Spec.Endpoints[0].MetricRelabelConfigs[1].Action)).To(Equal("keep"))

			// Verify the metrics auth ClusterRoleBinding exists and references system:auth-delegator
			metricsAuthBinding := &rbacv1.ClusterRoleBinding{}
			metricsAuthKey := types.NamespacedName{Name: fmt.Sprintf("cluster-logging-%s-%s-metrics-auth", namespaceName, clfName)}
			Expect(client.Get(context.TODO(), metricsAuthKey, metricsAuthBinding)).Should(Succeed(), "Exp. to create a ClusterRoleBinding for metrics auth")
			Expect(metricsAuthBinding.RoleRef.Name).To(Equal("system:auth-delegator"))
			Expect(metricsAuthBinding.Subjects).To(HaveLen(1))
			Expect(metricsAuthBinding.Subjects[0].Name).To(Equal(saName))
			Expect(metricsAuthBinding.Subjects[0].Namespace).To(Equal(namespaceName))

		},
			Entry("when deployed as a DaemonSet", forwarder),
			Entry("when deployed as a Deployment", receiverForwarder),
		)

		It("should grant host-level RBAC (metadata-reader ClusterRoleBinding and SCC role) to the service account when the forwarder has host-reading inputs", func() {
			beforeEach()

			hostReadingForwarder := forwarder.DeepCopy()
			hostReadingForwarder.Spec.Inputs = []obs.InputSpec{
				{
					Name:        obs.InputTypeApplication.String(),
					Type:        obs.InputTypeApplication,
					Application: &obs.Application{},
				},
			}
			reconcileCollector(hostReadingForwarder)

			crbKey := types.NamespacedName{Name: auth.NewMetaDataReaderClusterRoleBinding(namespaceName, saName).Name}
			crb := &rbacv1.ClusterRoleBinding{}
			Expect(client.Get(context.TODO(), crbKey, crb)).Should(Succeed(), "Exp. metadata-reader ClusterRoleBinding to be created for a forwarder with host-reading inputs")

			sccRoleKey := types.NamespacedName{Name: auth.NewServiceAccountSCCRole(namespaceName, clfName, saName, metav1.OwnerReference{}).Name, Namespace: namespaceName}
			role := &rbacv1.Role{}
			Expect(client.Get(context.TODO(), sccRoleKey, role)).Should(Succeed(), "Exp. SCC role to be created for a forwarder with host-reading inputs")

			sccRoleBindingKey := types.NamespacedName{Name: auth.NewServiceAccountSCCRoleBinding(namespaceName, clfName, saName, metav1.OwnerReference{}).Name, Namespace: namespaceName}
			roleBinding := &rbacv1.RoleBinding{}
			Expect(client.Get(context.TODO(), sccRoleBindingKey, roleBinding)).Should(Succeed(), "Exp. SCC roleBinding to be created for a forwarder with host-reading inputs")
		})

		It("should not bind the cluster-wide metadata-reader ClusterRole for a forwarder with only journal and audit inputs", func() {
			beforeEach()

			// Vector's kubernetes_logs source, the only consumer of metadata-reader, is used
			// solely for container-source inputs; journal and audit read plain host files with
			// no live pod/namespace lookup, so neither should need this grant on its own.
			journalAndAuditForwarder := forwarder.DeepCopy()
			journalAndAuditForwarder.Spec.Inputs = []obs.InputSpec{
				{
					Name:           "infra-node",
					Type:           obs.InputTypeInfrastructure,
					Infrastructure: &obs.Infrastructure{Sources: []obs.InfrastructureSource{obs.InfrastructureSourceNode}},
				},
				{
					Name:  "audit",
					Type:  obs.InputTypeAudit,
					Audit: &obs.Audit{},
				},
			}
			reconcileCollector(journalAndAuditForwarder)

			crbKey := types.NamespacedName{Name: auth.NewMetaDataReaderClusterRoleBinding(namespaceName, saName).Name}
			Expect(apierrors.IsNotFound(client.Get(context.TODO(), crbKey, &rbacv1.ClusterRoleBinding{}))).To(BeTrue(),
				"Exp. no metadata-reader ClusterRoleBinding for a forwarder with no container-source inputs")

			sccRoleKey := types.NamespacedName{Name: auth.NewServiceAccountSCCRole(namespaceName, clfName, saName, metav1.OwnerReference{}).Name, Namespace: namespaceName}
			Expect(client.Get(context.TODO(), sccRoleKey, &rbacv1.Role{})).Should(Succeed(), "Exp. the SCC role to still be created, since journal and audit sources still mount host paths")
		})

		It("should keep the shared metadata-reader ClusterRoleBinding when another forwarder using the same service account still reads host logs", func() {
			beforeEach()

			hostReadingForwarder := forwarder.DeepCopy()
			hostReadingForwarder.Name = "host-reader"
			hostReadingForwarder.Spec.Inputs = []obs.InputSpec{
				{
					Name:        obs.InputTypeApplication.String(),
					Type:        obs.InputTypeApplication,
					Application: &obs.Application{},
				},
			}
			Expect(client.Create(context.TODO(), hostReadingForwarder.DeepCopy())).Should(Succeed())
			reconcileCollector(hostReadingForwarder)

			crbKey := types.NamespacedName{Name: auth.NewMetaDataReaderClusterRoleBinding(namespaceName, saName).Name}
			Expect(client.Get(context.TODO(), crbKey, &rbacv1.ClusterRoleBinding{})).Should(Succeed(), "Exp. the host-reading forwarder to create the shared ClusterRoleBinding")

			// Reconciling a receiver-only forwarder that shares the service account must not
			// revoke the binding the host-reading forwarder depends on.
			reconcileCollector(receiverForwarder)

			Expect(client.Get(context.TODO(), crbKey, &rbacv1.ClusterRoleBinding{})).Should(Succeed(), "Exp. the shared ClusterRoleBinding to survive, otherwise the two forwarders fight over it every reconcile")
		})

		DescribeTable("when the cluster proxy is present should use the injected custom CA bundle", func(clf *obs.ClusterLogForwarder, obj cli.Object, templateSpec func(obj cli.Object) corev1.PodTemplateSpec) {
			beforeEach()

			// Reconcile w/o custom CA bundle
			reconcileCollector(clf)

			// Inject custom CA bundle into collector config map
			injectedCABundle := collectorCABundle.DeepCopy()
			injectedCABundle.Data[constants.TrustedCABundleKey] = customCABundle
			Expect(client.Update(context.TODO(), injectedCABundle)).Should(Succeed())

			// Reconcile with injected custom CA bundle
			reconcileCollector(clf)

			key := types.NamespacedName{Name: clfName, Namespace: namespaceName}
			Expect(client.Get(context.TODO(), key, obj)).Should(Succeed(), "Exp. to create a deployed collector")
			podTemplateSpec := templateSpec(obj)
			Expect(podTemplateSpec.Spec.Containers[0].Env).To(IncludeEnvVar(corev1.EnvVar{Name: common.TrustedCABundleHashName, Value: customCABundlerHash}), "Exp. the trusted bundle CA hash to be added to the collector container")
			Expect(podTemplateSpec.Spec.Volumes).To(IncludeVolume(trustedCABundleVolume))
			Expect(podTemplateSpec.Spec.Containers[0].VolumeMounts).To(IncludeVolumeMount(trustedCABundleVolumeMount))
		},
			Entry("when deployed as a DaemonSet", forwarder, &appsv1.DaemonSet{}, podTemplateFromDaemonSet),
			Entry("when deployed as a Deployment", receiverForwarder, &appsv1.Deployment{}, podTemplateSpecFromDeployment),
		)
		DescribeTable("when the cluster proxy is not present should not error", func(clf *obs.ClusterLogForwarder, obj cli.Object, templateSpec func(obj cli.Object) corev1.PodTemplateSpec) {
			beforeEach()

			// Reconcile w/o custom CA bundle
			reconcileCollector(clf)

			key := types.NamespacedName{Name: clfName, Namespace: namespaceName}
			Expect(client.Get(context.TODO(), key, obj)).Should(Succeed(), "Exp. to create a deployed collector")
			podTemplateSpec := templateSpec(obj)
			Expect(podTemplateSpec.Spec.Containers[0].Env).To(Not(IncludeEnvVar(corev1.EnvVar{Name: common.TrustedCABundleHashName, Value: customCABundlerHash})), "Exp. the trusted bundle CA hash to not be added to the collector container")
			Expect(podTemplateSpec.Spec.Volumes).To(Not(IncludeVolume(trustedCABundleVolume)))
			Expect(podTemplateSpec.Spec.Containers[0].VolumeMounts).To(Not(IncludeVolumeMount(trustedCABundleVolumeMount)))
		},
			Entry("when deployed as a DaemonSet", forwarder, &appsv1.DaemonSet{}, podTemplateFromDaemonSet),
			Entry("when deployed as a Deployment", receiverForwarder, &appsv1.Deployment{}, podTemplateSpecFromDeployment),
		)
	})
})
