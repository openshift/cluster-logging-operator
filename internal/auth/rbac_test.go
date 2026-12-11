package auth_test

import (
	"context"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	auth "github.com/openshift/cluster-logging-operator/internal/auth"
	"github.com/openshift/cluster-logging-operator/internal/constants"
	"github.com/openshift/cluster-logging-operator/test"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

var _ = Describe("NewMetaDataReaderClusterRoleBinding", func() {
	It("should stub a well-formed clusterrolebinding", func() {
		Expect(test.YAMLString(auth.NewMetaDataReaderClusterRoleBinding(constants.OpenshiftNS, "logcollector"))).To(MatchYAML(
			`apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: metadata-reader-openshift-logging-logcollector
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: metadata-reader
subjects:
- kind: ServiceAccount
  name: logcollector
  namespace: openshift-logging
`))
	})

	It("should not have owner references", func() {
		crb := auth.NewMetaDataReaderClusterRoleBinding(constants.OpenshiftNS, "logcollector")
		Expect(crb.OwnerReferences).To(BeEmpty())
	})
})

var _ = Describe("PruneMetadataReaderRBAC", func() {
	const (
		namespace = "tenant-ns"
		sa        = "my-sa"
	)
	var (
		k8sClient client.Client
		receiver  *obs.ClusterLogForwarder

		newForwarder = func(name string, spec obs.ClusterLogForwarderSpec) *obs.ClusterLogForwarder {
			spec.ServiceAccount = obs.ServiceAccount{Name: sa}
			return &obs.ClusterLogForwarder{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
				Spec:       spec,
			}
		}
		crbKey = types.NamespacedName{Name: fmt.Sprintf("metadata-reader-%s-%s", namespace, sa)}
	)

	BeforeEach(func() {
		receiver = newForwarder("receiver-only", obs.ClusterLogForwarderSpec{
			Inputs: []obs.InputSpec{
				{Name: "r", Type: obs.InputTypeReceiver, Receiver: &obs.ReceiverSpec{Type: obs.ReceiverTypeSyslog}},
			},
		})
	})

	It("should remove the metadata-reader binding but leave the SCC role and roleBinding, which every collector needs", func() {
		k8sClient = fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(
			auth.NewMetaDataReaderClusterRoleBinding(namespace, sa),
			auth.NewServiceAccountSCCRole(namespace, receiver.Name, sa, metav1.OwnerReference{}),
			auth.NewServiceAccountSCCRoleBinding(namespace, receiver.Name, sa, metav1.OwnerReference{}),
			receiver,
		).Build()

		Expect(auth.PruneMetadataReaderRBAC(k8sClient, k8sClient, receiver)).To(Succeed())

		Expect(apierrors.IsNotFound(k8sClient.Get(context.TODO(), crbKey, &rbacv1.ClusterRoleBinding{}))).To(BeTrue())

		// The collector always mounts a hostPath data dir, so revoking logging-scc would stop
		// the pod being admitted.
		roleKey := types.NamespacedName{Name: fmt.Sprintf("%s-%s-scc", receiver.Name, sa), Namespace: namespace}
		Expect(k8sClient.Get(context.TODO(), roleKey, &rbacv1.Role{})).To(Succeed())
		bindingKey := types.NamespacedName{Name: fmt.Sprintf("%s-scc", receiver.Name), Namespace: namespace}
		Expect(k8sClient.Get(context.TODO(), bindingKey, &rbacv1.RoleBinding{})).To(Succeed())
	})

	It("should be a no-op when nothing was granted", func() {
		k8sClient = fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(receiver).Build()
		Expect(auth.PruneMetadataReaderRBAC(k8sClient, k8sClient, receiver)).To(Succeed())
	})

	DescribeTable("should keep the shared metadata-reader binding when a forwarder sharing the service account still needs host access",
		func(sibling *obs.ClusterLogForwarder) {
			k8sClient = fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(
				auth.NewMetaDataReaderClusterRoleBinding(namespace, sa),
				receiver,
				sibling,
			).Build()

			Expect(auth.PruneMetadataReaderRBAC(k8sClient, k8sClient, receiver)).To(Succeed())

			Expect(k8sClient.Get(context.TODO(), crbKey, &rbacv1.ClusterRoleBinding{})).To(Succeed(),
				"Exp. the binding the sibling forwarder depends on to survive")
		},
		Entry("when the sibling declares a host-reading input", newForwarder("host-reader", obs.ClusterLogForwarderSpec{
			Inputs: []obs.InputSpec{{Name: "app", Type: obs.InputTypeApplication, Application: &obs.Application{}}},
		})),
		// Reserved input names are only materialized into spec.inputs by initialize.MigrateInputs,
		// so a sibling read straight from the API may reference them only from a pipeline.
		Entry("when the sibling references a reserved input name only from a pipeline", newForwarder("host-reader", obs.ClusterLogForwarderSpec{
			Pipelines: []obs.PipelineSpec{{Name: "p", InputRefs: []string{string(obs.InputTypeApplication)}}},
		})),
	)

	It("should remove the shared binding when the only other forwarder needing it is itself being deleted", func() {
		deleting := newForwarder("host-reader", obs.ClusterLogForwarderSpec{
			Inputs: []obs.InputSpec{{Name: "app", Type: obs.InputTypeApplication, Application: &obs.Application{}}},
		})
		deleting.DeletionTimestamp = &metav1.Time{Time: time.Now()}
		deleting.Finalizers = []string{"logging.openshift.io/test"}
		k8sClient = fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(
			auth.NewMetaDataReaderClusterRoleBinding(namespace, sa),
			receiver,
			deleting,
		).Build()

		Expect(auth.PruneMetadataReaderRBAC(k8sClient, k8sClient, receiver)).To(Succeed())

		Expect(apierrors.IsNotFound(k8sClient.Get(context.TODO(), crbKey, &rbacv1.ClusterRoleBinding{}))).To(BeTrue(),
			"Exp. the binding to be removed, otherwise deleting forwarders together orphans it")
	})

	It("should remove the binding orphaned by a change to spec.serviceAccount.name", func() {
		renamed := newForwarder("host-reader", obs.ClusterLogForwarderSpec{
			Inputs: []obs.InputSpec{{Name: "app", Type: obs.InputTypeApplication, Application: &obs.Application{}}},
		})
		renamed.Spec.ServiceAccount = obs.ServiceAccount{Name: "sa-b"}
		k8sClient = fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(
			// left behind by the previous spec.serviceAccount.name
			auth.NewMetaDataReaderClusterRoleBinding(namespace, "sa-a"),
			auth.NewMetaDataReaderClusterRoleBinding(namespace, "sa-b"),
			renamed,
		).Build()

		Expect(auth.PruneMetadataReaderRBAC(k8sClient, k8sClient, renamed)).To(Succeed())

		staleKey := types.NamespacedName{Name: fmt.Sprintf("metadata-reader-%s-%s", namespace, "sa-a")}
		Expect(apierrors.IsNotFound(k8sClient.Get(context.TODO(), staleKey, &rbacv1.ClusterRoleBinding{}))).To(BeTrue(),
			"Exp. the binding for the previous service account to be pruned")

		currentKey := types.NamespacedName{Name: fmt.Sprintf("metadata-reader-%s-%s", namespace, "sa-b")}
		Expect(k8sClient.Get(context.TODO(), currentKey, &rbacv1.ClusterRoleBinding{})).To(Succeed(),
			"Exp. the binding for the current service account to survive")
	})

	It("should not prune bindings for service accounts in another namespace", func() {
		// metadata-reader-<ns>-<sa> is ambiguous: namespace "tenant" + account "ns-my-sa" and
		// namespace "tenant-ns" + account "my-sa" collide, so pruning must match on the subject.
		other := auth.NewMetaDataReaderClusterRoleBinding("tenant", "ns-my-sa")
		k8sClient = fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(other, receiver).Build()

		Expect(auth.PruneMetadataReaderRBAC(k8sClient, k8sClient, receiver)).To(Succeed())

		Expect(k8sClient.Get(context.TODO(), types.NamespacedName{Name: other.Name}, &rbacv1.ClusterRoleBinding{})).To(Succeed(),
			"Exp. a binding whose subject is in another namespace to be left alone")
	})

	It("should not prune the LogFileMetricExporter binding, which no forwarder drives", func() {
		lfme := auth.NewMetaDataReaderClusterRoleBinding(namespace, constants.LogfilesmetricexporterName)
		k8sClient = fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(lfme, receiver).Build()

		Expect(auth.PruneMetadataReaderRBAC(k8sClient, k8sClient, receiver)).To(Succeed())

		Expect(k8sClient.Get(context.TODO(), types.NamespacedName{Name: lfme.Name}, &rbacv1.ClusterRoleBinding{})).To(Succeed())
	})

	It("should remove the shared binding when the other forwarder uses a different service account", func() {
		other := newForwarder("host-reader", obs.ClusterLogForwarderSpec{
			Inputs: []obs.InputSpec{{Name: "app", Type: obs.InputTypeApplication, Application: &obs.Application{}}},
		})
		other.Spec.ServiceAccount = obs.ServiceAccount{Name: "other-sa"}
		k8sClient = fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(
			auth.NewMetaDataReaderClusterRoleBinding(namespace, sa),
			receiver,
			other,
		).Build()

		Expect(auth.PruneMetadataReaderRBAC(k8sClient, k8sClient, receiver)).To(Succeed())

		Expect(apierrors.IsNotFound(k8sClient.Get(context.TODO(), crbKey, &rbacv1.ClusterRoleBinding{}))).To(BeTrue())
	})
})

var _ = Describe("ServiceAccount SCC Role & RoleBinding", func() {
	It("should stub a well-formed role", func() {
		Expect(test.YAMLString(auth.NewServiceAccountSCCRole(constants.OpenshiftNS, "my-clf", "my-sa", metav1.OwnerReference{}))).To(MatchYAML(
			`apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: my-clf-my-sa-scc
  namespace: openshift-logging
rules:
- apiGroups:
    - security.openshift.io
  resourceNames:
    - logging-scc
  resources:
    - securitycontextconstraints
  verbs:
    - use
`))
	})

	It("should stub a well-formed roleBinding", func() {
		Expect(test.YAMLString(auth.NewServiceAccountSCCRoleBinding(constants.OpenshiftNS, "my-clf", "my-sa", metav1.OwnerReference{}))).To(MatchYAML(
			`apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: my-clf-scc
  namespace: openshift-logging
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: my-clf-my-sa-scc
subjects:
  - kind: ServiceAccount
    name: my-sa
    namespace: openshift-logging
`))
	})

})
