package auth_test

import (
	"context"
	"errors"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	auth "github.com/openshift/cluster-logging-operator/internal/auth"
	"github.com/openshift/cluster-logging-operator/internal/constants"
	internalruntime "github.com/openshift/cluster-logging-operator/internal/runtime"
	"github.com/openshift/cluster-logging-operator/test"
	"github.com/openshift/cluster-logging-operator/version"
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
		Expect(test.YAMLString(auth.NewMetaDataReaderClusterRoleBinding(constants.OpenshiftNS, "logcollector"))).To(MatchYAML(
			`apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: metadata-reader-openshift-logging-logcollector
  labels:
    app.kubernetes.io/name: metadata-reader
    app.kubernetes.io/instance: logcollector
    app.kubernetes.io/component: collector
    app.kubernetes.io/part-of: cluster-logging
    app.kubernetes.io/managed-by: cluster-logging-operator
    app.kubernetes.io/version: ` + version.Version + `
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
		crbKeyFor = func(ns, saName string) types.NamespacedName {
			return types.NamespacedName{Name: auth.NewMetaDataReaderClusterRoleBinding(ns, saName).Name}
		}
		crbKey = crbKeyFor(namespace, sa)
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
		roleKey := types.NamespacedName{Name: auth.NewServiceAccountSCCRole(namespace, receiver.Name, sa, metav1.OwnerReference{}).Name, Namespace: namespace}
		Expect(k8sClient.Get(context.TODO(), roleKey, &rbacv1.Role{})).To(Succeed())
		bindingKey := types.NamespacedName{Name: auth.NewServiceAccountSCCRoleBinding(namespace, receiver.Name, sa, metav1.OwnerReference{}).Name, Namespace: namespace}
		Expect(k8sClient.Get(context.TODO(), bindingKey, &rbacv1.RoleBinding{})).To(Succeed())
	})

	It("should prune a legacy binding created before this package labeled its bindings", func() {
		// Pre-upgrade bindings have no app.kubernetes.io/* labels: reconcile.ClusterRoleBinding's
		// update path only ever syncs Subjects, never Labels, and a binding that no longer needs
		// the grant is never reconciled again to pick the label up. Discovery must not depend on
		// the label being present, or every over-privileged binding from before this fix existed
		// would survive upgrade forever - exactly what this fix exists to clean up.
		legacyUnlabeled := internalruntime.NewClusterRoleBinding(
			auth.NewMetaDataReaderClusterRoleBinding(namespace, sa).Name,
			rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "metadata-reader"},
			[]rbacv1.Subject{{Kind: "ServiceAccount", Name: sa, Namespace: namespace}},
		)
		Expect(legacyUnlabeled.Labels).To(BeEmpty(), "Exp. this binding to simulate one with no labels at all")

		k8sClient = fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(legacyUnlabeled, receiver).Build()

		Expect(auth.PruneMetadataReaderRBAC(k8sClient, k8sClient, receiver)).To(Succeed())

		Expect(apierrors.IsNotFound(k8sClient.Get(context.TODO(), crbKey, &rbacv1.ClusterRoleBinding{}))).To(BeTrue(),
			"Exp. an unlabeled legacy binding to still be discovered and pruned")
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
			Pipelines: []obs.PipelineSpec{{Name: "p", InputRefs: []string{obs.InputTypeApplication.String()}}},
		})),
		// A node-only (journal) source alone would not need metadata-reader. But
		// initialize.MigrateInputs unconditionally overwrites any spec.inputs entry named
		// "infrastructure" with the full container+node default whenever a pipeline references that
		// reserved name - the explicit node-only customization here is never actually honored, so
		// the sibling does need metadata-reader despite what its stored spec appears to say.
		Entry("when the sibling's reserved-name infrastructure input is customized to node-only", newForwarder("host-reader", obs.ClusterLogForwarderSpec{
			Inputs: []obs.InputSpec{{
				Name:           obs.InputTypeInfrastructure.String(),
				Type:           obs.InputTypeInfrastructure,
				Infrastructure: &obs.Infrastructure{Sources: []obs.InfrastructureSource{obs.InfrastructureSourceNode}},
			}},
			Pipelines: []obs.PipelineSpec{{Name: "p", InputRefs: []string{obs.InputTypeInfrastructure.String()}}},
		})),
	)

	It("should remove the shared binding when the only other forwarder's infrastructure input is node-only under a non-reserved name", func() {
		journalOnly := newForwarder("journal-only", obs.ClusterLogForwarderSpec{
			Inputs: []obs.InputSpec{{
				Name:           "my-infra-journal",
				Type:           obs.InputTypeInfrastructure,
				Infrastructure: &obs.Infrastructure{Sources: []obs.InfrastructureSource{obs.InfrastructureSourceNode}},
			}},
			Pipelines: []obs.PipelineSpec{{Name: "p", InputRefs: []string{"my-infra-journal"}}},
		})
		k8sClient = fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(
			auth.NewMetaDataReaderClusterRoleBinding(namespace, sa),
			receiver,
			journalOnly,
		).Build()

		Expect(auth.PruneMetadataReaderRBAC(k8sClient, k8sClient, receiver)).To(Succeed())

		Expect(apierrors.IsNotFound(k8sClient.Get(context.TODO(), crbKey, &rbacv1.ClusterRoleBinding{}))).To(BeTrue(),
			"Exp. a node-only infrastructure input under a non-reserved name to never need metadata-reader")
	})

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

		staleKey := crbKeyFor(namespace, "sa-a")
		Expect(apierrors.IsNotFound(k8sClient.Get(context.TODO(), staleKey, &rbacv1.ClusterRoleBinding{}))).To(BeTrue(),
			"Exp. the binding for the previous service account to be pruned")

		currentKey := crbKeyFor(namespace, "sa-b")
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
		lfme := auth.NewMetaDataReaderClusterRoleBinding(constants.OpenshiftNS, constants.LogfilesmetricexporterName)
		// A forwarder actually in openshift-logging is required: pruning only ever considers
		// bindings whose subject is in the forwarder's own namespace.
		operatorNSForwarder := newForwarder("receiver-only", obs.ClusterLogForwarderSpec{
			Inputs: []obs.InputSpec{
				{Name: "r", Type: obs.InputTypeReceiver, Receiver: &obs.ReceiverSpec{Type: obs.ReceiverTypeSyslog}},
			},
		})
		operatorNSForwarder.Namespace = constants.OpenshiftNS
		k8sClient = fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(lfme, operatorNSForwarder).Build()

		Expect(auth.PruneMetadataReaderRBAC(k8sClient, k8sClient, operatorNSForwarder)).To(Succeed())

		Expect(k8sClient.Get(context.TODO(), types.NamespacedName{Name: lfme.Name}, &rbacv1.ClusterRoleBinding{})).To(Succeed())
	})

	It("should prune a tenant forwarder's binding even when its service account is also named logfilesmetricexporter", func() {
		// The LFME exemption must check namespace, not just name - otherwise a tenant could pick
		// this exact, publicly known account name in their own namespace to make the binding
		// permanently unprunable.
		tenantLFMELookalike := newForwarder("receiver-only", obs.ClusterLogForwarderSpec{
			Inputs: []obs.InputSpec{
				{Name: "r", Type: obs.InputTypeReceiver, Receiver: &obs.ReceiverSpec{Type: obs.ReceiverTypeSyslog}},
			},
		})
		tenantLFMELookalike.Spec.ServiceAccount = obs.ServiceAccount{Name: constants.LogfilesmetricexporterName}
		k8sClient = fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(
			auth.NewMetaDataReaderClusterRoleBinding(namespace, constants.LogfilesmetricexporterName),
			tenantLFMELookalike,
		).Build()

		Expect(auth.PruneMetadataReaderRBAC(k8sClient, k8sClient, tenantLFMELookalike)).To(Succeed())

		tenantKey := crbKeyFor(namespace, constants.LogfilesmetricexporterName)
		Expect(apierrors.IsNotFound(k8sClient.Get(context.TODO(), tenantKey, &rbacv1.ClusterRoleBinding{}))).To(BeTrue(),
			"Exp. the tenant namespace binding to be pruned despite sharing the LFME account name")
	})

	It("should attempt every prunable binding even when one deletion fails", func() {
		otherSAForwarder := newForwarder("other-sa-forwarder", obs.ClusterLogForwarderSpec{
			Inputs: []obs.InputSpec{
				{Name: "r", Type: obs.InputTypeReceiver, Receiver: &obs.ReceiverSpec{Type: obs.ReceiverTypeSyslog}},
			},
		})
		otherSAForwarder.Spec.ServiceAccount = obs.ServiceAccount{Name: "other-sa"}
		failingBinding := auth.NewMetaDataReaderClusterRoleBinding(namespace, "other-sa")
		prunable := auth.NewMetaDataReaderClusterRoleBinding(namespace, sa)
		base := fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(receiver, otherSAForwarder, failingBinding, prunable).Build()

		boom := errors.New("boom")
		failingClient := interceptor.NewClient(base, interceptor.Funcs{
			Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				if obj.GetName() == failingBinding.Name {
					return boom
				}
				return c.Delete(ctx, obj, opts...)
			},
		})

		err := auth.PruneMetadataReaderRBAC(failingClient, failingClient, receiver)
		Expect(err).To(MatchError(boom))

		Expect(apierrors.IsNotFound(failingClient.Get(context.TODO(), types.NamespacedName{Name: prunable.Name}, &rbacv1.ClusterRoleBinding{}))).To(BeTrue(),
			"Exp. the unrelated prunable binding to still be removed despite the other deletion failing")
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
