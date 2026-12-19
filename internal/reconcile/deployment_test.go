package reconcile_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/openshift/cluster-logging-operator/internal/reconcile"
	"github.com/openshift/cluster-logging-operator/internal/runtime"
	"github.com/openshift/cluster-logging-operator/internal/utils"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

var _ = Describe("reconciling a Deployment", func() {
	const (
		namespace = "openshift-logging"
		name      = "collector"
	)

	owner := metav1.OwnerReference{
		APIVersion: "observability.openshift.io/v1",
		Kind:       "ClusterLogForwarder",
		Name:       name,
		UID:        "clf-uid",
		Controller: utils.GetPtr(true),
	}

	newClient := func(objs ...client.Object) client.Client {
		globalScheme := k8sruntime.NewScheme()
		Expect(scheme.AddToScheme(globalScheme)).To(Succeed())
		Expect(appsv1.AddToScheme(globalScheme)).To(Succeed())
		return fake.NewClientBuilder().WithScheme(globalScheme).WithObjects(objs...).Build()
	}

	desiredWithReplicas := func(replicas int32) *appsv1.Deployment {
		dpl := runtime.NewDeployment(namespace, name)
		dpl.OwnerReferences = []metav1.OwnerReference{owner}
		dpl.Spec.Replicas = utils.GetPtr(replicas)
		return dpl
	}

	fetch := func(c client.Client) *appsv1.Deployment {
		dpl := &appsv1.Deployment{}
		Expect(c.Get(context.TODO(), client.ObjectKey{Namespace: namespace, Name: name}, dpl)).To(Succeed())
		return dpl
	}

	It("should apply the desired replica count on creation", func() {
		c := newClient()
		Expect(reconcile.Deployment(c, desiredWithReplicas(2))).To(Succeed())
		Expect(*fetch(c).Spec.Replicas).To(Equal(int32(2)))
	})

	It("should not revert a replica count the user adjusted directly", func() {
		c := newClient()
		Expect(reconcile.Deployment(c, desiredWithReplicas(2))).To(Succeed())

		scaled := fetch(c)
		scaled.Spec.Replicas = utils.GetPtr(int32(4))
		Expect(c.Update(context.TODO(), scaled)).To(Succeed())

		Expect(reconcile.Deployment(c, desiredWithReplicas(2))).To(Succeed())
		Expect(*fetch(c).Spec.Replicas).To(Equal(int32(4)))
	})

	It("should preserve a scale-to-zero", func() {
		c := newClient()
		Expect(reconcile.Deployment(c, desiredWithReplicas(2))).To(Succeed())

		scaled := fetch(c)
		scaled.Spec.Replicas = utils.GetPtr(int32(0))
		Expect(c.Update(context.TODO(), scaled)).To(Succeed())

		Expect(reconcile.Deployment(c, desiredWithReplicas(2))).To(Succeed())
		Expect(*fetch(c).Spec.Replicas).To(Equal(int32(0)))
	})

	It("should re-apply the desired default after the Deployment is deleted", func() {
		c := newClient()
		Expect(reconcile.Deployment(c, desiredWithReplicas(2))).To(Succeed())
		Expect(c.Delete(context.TODO(), fetch(c))).To(Succeed())

		Expect(reconcile.Deployment(c, desiredWithReplicas(2))).To(Succeed())
		Expect(*fetch(c).Spec.Replicas).To(Equal(int32(2)))
	})
})
