package auth_test

import (
	"context"
	"fmt"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/ginkgo/extensions/table"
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
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

var _ = Describe("NewMetaDataReaderClusterRoleBinding", func() {
	It("should stub a well-formed clusterrolebinding", func() {
		Expect(test.YAMLString(auth.NewMetaDataReaderClusterRoleBinding(constants.OpenshiftNS, "logcollector", metav1.OwnerReference{}))).To(MatchYAML(
			`apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  creationTimestamp: null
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
})

var _ = Describe("ServiceAccount SCC Role & RoleBinding", func() {
	It("should stub a well-formed role", func() {
		Expect(test.YAMLString(auth.NewServiceAccountSCCRole(constants.OpenshiftNS, "my-sa", metav1.OwnerReference{}))).To(MatchYAML(
			`apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  creationTimestamp: null
  name: my-sa-scc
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
		Expect(test.YAMLString(auth.NewServiceAccountSCCRoleBinding(constants.OpenshiftNS, "my-sa", "customSA-scc", "customSA", metav1.OwnerReference{}))).To(MatchYAML(
			`apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  creationTimestamp: null
  name: my-sa-scc
  namespace: openshift-logging
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: customSA-scc
subjects:
  - kind: ServiceAccount
    name: customSA
    namespace: openshift-logging
`))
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

		newForwarder = func(namespace, name string, spec obs.ClusterLogForwarderSpec) *obs.ClusterLogForwarder {
			if spec.ServiceAccount.Name == "" {
				spec.ServiceAccount = obs.ServiceAccount{Name: sa}
			}
			return &obs.ClusterLogForwarder{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
				Spec:       spec,
			}
		}
		crbKeyFor = func(ns, saName string) types.NamespacedName {
			return types.NamespacedName{Name: auth.NewMetaDataReaderClusterRoleBinding(ns, saName, metav1.OwnerReference{}).Name}
		}
		crbKey = crbKeyFor(namespace, sa)
	)

	BeforeEach(func() {
		receiver = newForwarder(namespace, "receiver-only", obs.ClusterLogForwarderSpec{
			Inputs: []obs.InputSpec{
				{Name: "r", Type: obs.InputTypeReceiver, Receiver: &obs.ReceiverSpec{Type: obs.ReceiverTypeSyslog}},
			},
		})
	})

	It("should remove the metadata-reader binding but leave the SCC role and roleBinding, which every collector needs", func() {
		k8sClient = fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(
			auth.NewMetaDataReaderClusterRoleBinding(namespace, sa, metav1.OwnerReference{}),
			auth.NewServiceAccountSCCRole(namespace, sa, metav1.OwnerReference{}),
			auth.NewServiceAccountSCCRoleBinding(namespace, receiver.Name, sa+"-scc", sa, metav1.OwnerReference{}),
			receiver,
		).Build()

		Expect(auth.PruneMetadataReaderRBAC(k8sClient, k8sClient, receiver)).To(Succeed())

		Expect(apierrors.IsNotFound(k8sClient.Get(context.TODO(), crbKey, &rbacv1.ClusterRoleBinding{}))).To(BeTrue())

		// Every collector needs logging-scc regardless of inputs.
		roleKey := types.NamespacedName{Name: auth.NewServiceAccountSCCRole(namespace, sa, metav1.OwnerReference{}).Name, Namespace: namespace}
		Expect(k8sClient.Get(context.TODO(), roleKey, &rbacv1.Role{})).To(Succeed())
		bindingKey := types.NamespacedName{Name: auth.NewServiceAccountSCCRoleBinding(namespace, receiver.Name, sa+"-scc", sa, metav1.OwnerReference{}).Name, Namespace: namespace}
		Expect(k8sClient.Get(context.TODO(), bindingKey, &rbacv1.RoleBinding{})).To(Succeed())
	})

	It("should be a no-op when nothing was granted", func() {
		k8sClient = fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(receiver).Build()
		Expect(auth.PruneMetadataReaderRBAC(k8sClient, k8sClient, receiver)).To(Succeed())
	})

	It("should not list ClusterLogForwarders scoped to a specific namespace", func() {
		// controller-runtime v0.17.1's multi-namespace cache only recognizes its configured
		// namespace key, which is "" under WATCH_NAMESPACE="" (the standard all-namespaces
		// install) - any List scoped to a specific namespace on that cache errors out.
		base := fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(receiver).Build()
		noNamespacedListClient := interceptor.NewClient(base, interceptor.Funcs{
			List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				listOpts := client.ListOptions{}
				listOpts.ApplyOptions(opts)
				if listOpts.Namespace != "" {
					return fmt.Errorf("unable to list: %v because of unknown namespace for the cache", listOpts.Namespace)
				}
				return c.List(ctx, list, opts...)
			},
		})

		Expect(auth.PruneMetadataReaderRBAC(noNamespacedListClient, noNamespacedListClient, receiver)).To(Succeed())
	})

	DescribeTable("should keep the shared metadata-reader binding when a forwarder sharing the service account still needs host access",
		func(sibling *obs.ClusterLogForwarder) {
			k8sClient = fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(
				auth.NewMetaDataReaderClusterRoleBinding(namespace, sa, metav1.OwnerReference{}),
				receiver,
				sibling,
			).Build()

			Expect(auth.PruneMetadataReaderRBAC(k8sClient, k8sClient, receiver)).To(Succeed())

			Expect(k8sClient.Get(context.TODO(), crbKey, &rbacv1.ClusterRoleBinding{})).To(Succeed(),
				"Exp. the binding the sibling forwarder depends on to survive")
		},
		Entry("when the sibling declares a host-reading input", newForwarder(namespace, "host-reader", obs.ClusterLogForwarderSpec{
			Inputs: []obs.InputSpec{{Name: "app", Type: obs.InputTypeApplication, Application: &obs.Application{}}},
		})),
		// A sibling read straight from the API may reference a reserved input name only from a pipeline.
		Entry("when the sibling references a reserved input name only from a pipeline", newForwarder(namespace, "host-reader", obs.ClusterLogForwarderSpec{
			Pipelines: []obs.PipelineSpec{{Name: "p", InputRefs: []string{string(obs.InputTypeApplication)}}},
		})),
	)

	It("should remove the shared binding when the only other forwarder's infrastructure input is node-only under a non-reserved name", func() {
		journalOnly := newForwarder(namespace, "journal-only", obs.ClusterLogForwarderSpec{
			Inputs: []obs.InputSpec{{
				Name:           "my-infra-journal",
				Type:           obs.InputTypeInfrastructure,
				Infrastructure: &obs.Infrastructure{Sources: []obs.InfrastructureSource{obs.InfrastructureSourceNode}},
			}},
			Pipelines: []obs.PipelineSpec{{Name: "p", InputRefs: []string{"my-infra-journal"}}},
		})
		k8sClient = fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(
			auth.NewMetaDataReaderClusterRoleBinding(namespace, sa, metav1.OwnerReference{}),
			receiver,
			journalOnly,
		).Build()

		Expect(auth.PruneMetadataReaderRBAC(k8sClient, k8sClient, receiver)).To(Succeed())

		Expect(apierrors.IsNotFound(k8sClient.Get(context.TODO(), crbKey, &rbacv1.ClusterRoleBinding{}))).To(BeTrue(),
			"Exp. a node-only infrastructure input under a non-reserved name to never need metadata-reader")
	})

	It("should remove the binding orphaned by a change to spec.serviceAccount.name", func() {
		renamed := newForwarder(namespace, "host-reader", obs.ClusterLogForwarderSpec{
			Inputs: []obs.InputSpec{{Name: "app", Type: obs.InputTypeApplication, Application: &obs.Application{}}},
		})
		renamed.Spec.ServiceAccount = obs.ServiceAccount{Name: "sa-b"}
		k8sClient = fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(
			// sa-a: left behind by the previous spec.serviceAccount.name
			auth.NewMetaDataReaderClusterRoleBinding(namespace, "sa-a", metav1.OwnerReference{}),
			auth.NewMetaDataReaderClusterRoleBinding(namespace, "sa-b", metav1.OwnerReference{}),
			renamed,
		).Build()

		Expect(auth.PruneMetadataReaderRBAC(k8sClient, k8sClient, renamed)).To(Succeed())

		staleKey := crbKeyFor(namespace, "sa-a")
		Expect(apierrors.IsNotFound(k8sClient.Get(context.TODO(), staleKey, &rbacv1.ClusterRoleBinding{}))).To(BeTrue(),
			"Exp. the binding for the previous service account to be pruned")

		currentKey := crbKeyFor(namespace, "sa-b")
		Expect(k8sClient.Get(context.TODO(), currentKey, &rbacv1.ClusterRoleBinding{})).To(Succeed(),
			"Exp. the binding for the current service account to survive")
	})

	It("should not prune bindings for service accounts in another namespace", func() {
		other := auth.NewMetaDataReaderClusterRoleBinding("other-ns", "other-sa", metav1.OwnerReference{})
		k8sClient = fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(other, receiver).Build()

		Expect(auth.PruneMetadataReaderRBAC(k8sClient, k8sClient, receiver)).To(Succeed())

		Expect(k8sClient.Get(context.TODO(), types.NamespacedName{Name: other.Name}, &rbacv1.ClusterRoleBinding{})).To(Succeed(),
			"Exp. a binding whose subject is in another namespace to be left alone")
	})

	It("should not prune the LogFileMetricExporter binding, which no forwarder drives", func() {
		lfme := auth.NewMetaDataReaderClusterRoleBinding(constants.OpenshiftNS, constants.LogfilesmetricexporterName, metav1.OwnerReference{})
		// Pruning only considers bindings whose subject is in the forwarder's own namespace.
		operatorNSForwarder := newForwarder(constants.OpenshiftNS, "receiver-only", obs.ClusterLogForwarderSpec{
			Inputs: []obs.InputSpec{
				{Name: "r", Type: obs.InputTypeReceiver, Receiver: &obs.ReceiverSpec{Type: obs.ReceiverTypeSyslog}},
			},
		})
		k8sClient = fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(lfme, operatorNSForwarder).Build()

		Expect(auth.PruneMetadataReaderRBAC(k8sClient, k8sClient, operatorNSForwarder)).To(Succeed())

		Expect(k8sClient.Get(context.TODO(), types.NamespacedName{Name: lfme.Name}, &rbacv1.ClusterRoleBinding{})).To(Succeed())
	})

	It("should prune a tenant forwarder's binding even when its service account is also named logfilesmetricexporter", func() {
		// The LFME exemption must check namespace too, not just name.
		tenantLFMELookalike := newForwarder(namespace, "receiver-only", obs.ClusterLogForwarderSpec{
			Inputs: []obs.InputSpec{
				{Name: "r", Type: obs.InputTypeReceiver, Receiver: &obs.ReceiverSpec{Type: obs.ReceiverTypeSyslog}},
			},
		})
		tenantLFMELookalike.Spec.ServiceAccount = obs.ServiceAccount{Name: constants.LogfilesmetricexporterName}
		k8sClient = fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(
			auth.NewMetaDataReaderClusterRoleBinding(namespace, constants.LogfilesmetricexporterName, metav1.OwnerReference{}),
			tenantLFMELookalike,
		).Build()

		Expect(auth.PruneMetadataReaderRBAC(k8sClient, k8sClient, tenantLFMELookalike)).To(Succeed())

		tenantKey := crbKeyFor(namespace, constants.LogfilesmetricexporterName)
		Expect(apierrors.IsNotFound(k8sClient.Get(context.TODO(), tenantKey, &rbacv1.ClusterRoleBinding{}))).To(BeTrue(),
			"Exp. the tenant namespace binding to be pruned despite sharing the LFME account name")
	})

	It("should remove the shared binding when the other forwarder uses a different service account", func() {
		other := newForwarder(namespace, "host-reader", obs.ClusterLogForwarderSpec{
			Inputs: []obs.InputSpec{{Name: "app", Type: obs.InputTypeApplication, Application: &obs.Application{}}},
		})
		other.Spec.ServiceAccount = obs.ServiceAccount{Name: "other-sa"}
		k8sClient = fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(
			auth.NewMetaDataReaderClusterRoleBinding(namespace, sa, metav1.OwnerReference{}),
			receiver,
			other,
		).Build()

		Expect(auth.PruneMetadataReaderRBAC(k8sClient, k8sClient, receiver)).To(Succeed())

		Expect(apierrors.IsNotFound(k8sClient.Get(context.TODO(), crbKey, &rbacv1.ClusterRoleBinding{}))).To(BeTrue())
	})
})
