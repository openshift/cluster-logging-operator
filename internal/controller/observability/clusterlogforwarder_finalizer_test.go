package observability

import (
	"context"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	obscontext "github.com/openshift/cluster-logging-operator/internal/api/context"
	"github.com/openshift/cluster-logging-operator/internal/auth"
	v1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

var _ = Describe("#Reconcile cluster-scoped resources finalizer", func() {
	const (
		ns     = "finalizer-ns"
		name   = "instance"
		saName = "collector"
	)

	newForwarder := func(visitors ...func(clf *obs.ClusterLogForwarder)) *obs.ClusterLogForwarder {
		clf := &obs.ClusterLogForwarder{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
			Spec: obs.ClusterLogForwarderSpec{
				ServiceAccount: obs.ServiceAccount{Name: saName},
				Inputs: []obs.InputSpec{
					{Name: "app", Type: obs.InputTypeApplication, Application: &obs.Application{}},
				},
			},
		}
		for _, visit := range visitors {
			visit(clf)
		}
		return clf
	}

	reconcile := func(fakeClient client.Client, clf *obs.ClusterLogForwarder) (ctrl.Result, error) {
		r := ClusterLogForwarderReconciler{
			ForwarderContext: obscontext.ForwarderContext{
				Client:    fakeClient,
				Reader:    fakeClient,
				Forwarder: clf,
			},
		}
		return r.Reconcile(context.TODO(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: clf.Namespace, Name: clf.Name}})
	}

	It("should add the finalizer to a forwarder that doesn't have it yet", func() {
		clf := newForwarder()
		fakeClient := fake.NewClientBuilder().WithRuntimeObjects(clf).Build()

		_, _ = reconcile(fakeClient, clf)

		persisted := &obs.ClusterLogForwarder{}
		Expect(fakeClient.Get(context.TODO(), types.NamespacedName{Namespace: ns, Name: name}, persisted)).To(Succeed())
		Expect(persisted.Finalizers).To(ContainElement(clusterScopedResourcesFinalizer))
	})

	It("should prune the metadata-reader binding and let deletion complete when a forwarder with no sibling forwarders is deleted", func() {
		clf := newForwarder(func(clf *obs.ClusterLogForwarder) {
			clf.Finalizers = []string{clusterScopedResourcesFinalizer}
		})
		crb := auth.NewMetaDataReaderClusterRoleBinding(ns, saName, metav1.OwnerReference{})
		fakeClient := fake.NewClientBuilder().WithRuntimeObjects(clf, crb).Build()

		Expect(fakeClient.Delete(context.TODO(), clf)).To(Succeed())

		_, err := reconcile(fakeClient, clf)
		Expect(err).To(Succeed())

		Expect(apierrors.IsNotFound(fakeClient.Get(context.TODO(), types.NamespacedName{Name: crb.Name}, &v1.ClusterRoleBinding{}))).To(BeTrue(),
			"Exp. the metadata-reader binding to be pruned on delete, not left for another forwarder's reconcile to notice")
		Expect(apierrors.IsNotFound(fakeClient.Get(context.TODO(), types.NamespacedName{Namespace: ns, Name: name}, &obs.ClusterLogForwarder{}))).To(BeTrue(),
			"Exp. the forwarder to finish deleting once the finalizer is removed")
	})
})
