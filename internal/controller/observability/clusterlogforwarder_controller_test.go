package observability

import (
	"context"
	"errors"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	obscontext "github.com/openshift/cluster-logging-operator/internal/api/context"
	"github.com/openshift/cluster-logging-operator/internal/auth"
	"github.com/openshift/cluster-logging-operator/internal/runtime"
	"github.com/openshift/cluster-logging-operator/internal/utils/json"
	"github.com/openshift/cluster-logging-operator/test"
	. "github.com/openshift/cluster-logging-operator/test/matchers"
	apps "k8s.io/api/apps/v1"
	authv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	v1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

var _ = Describe("#Reconcile", func() {
	Context("LOG-6758", func() {
		It("should pass validation when the spec is valid", func() {
			clfYaml := `
apiVersion: observability.openshift.io/v1
kind: ClusterLogForwarder
metadata:
  name: collector
  namespace: openshift-logging
spec:
  managementState: Managed
  outputs:
    - lokiStack:
        authentication:
          token:
            from: serviceAccount
        target:
          name: logging-loki
          namespace: openshift-logging
      name: default-lokistack
      tls:
        ca:
          configMapName: openshift-service-ca.crt
          key: service-ca.crt
      type: lokiStack
  pipelines:
    - inputRefs:
        - audit
      name: syslog
      outputRefs:
        - default-lokistack
    - inputRefs:
        - infrastructure
        - application
      name: logging-loki
      outputRefs:
        - default-lokistack
    - inputRefs:
        - application
      name: container-logs
      outputRefs:
        - default-lokistack
  serviceAccount:
    name: collector
`
			clf := obs.ClusterLogForwarder{}
			test.MustUnmarshal(clfYaml, &clf)
			sub := v1.Subject{Kind: "ServiceAccount", Name: clf.Spec.ServiceAccount.Name, Namespace: clf.Namespace}
			cm := runtime.NewConfigMap(clf.Namespace, "openshift-service-ca.crt", map[string]string{
				"service-ca.crt": "--service-ca--",
			})
			updateStatus := func(obj client.Object) error {
				aCLF, ok := obj.(*obs.ClusterLogForwarder)
				if !ok {
					return nil
				}
				clf.Status = aCLF.Status
				return nil
			}
			fakeClient := fake.NewClientBuilder().WithRuntimeObjects(
				&clf,
				runtime.NewClusterRoleBinding("collect-app-logs", v1.RoleRef{Name: "collect-application-logs"}, sub),
				runtime.NewClusterRoleBinding("collect-infra-logs", v1.RoleRef{Name: "collect-infrastructure-logs"}, sub),
				runtime.NewClusterRoleBinding("collect-audit-logs", v1.RoleRef{Name: "collect-audit-logs"}, sub),
				runtime.NewServiceAccount(clf.Namespace, clf.Spec.ServiceAccount.Name),
				auth.NewSCC(),
				cm,
			).
				WithInterceptorFuncs(interceptor.Funcs{
					Create: func(ctx context.Context, client client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
						sar, ok := obj.(*authv1.SubjectAccessReview)
						if !ok {
							return nil
						}
						sar.Status.Allowed = true
						return nil
					},
					SubResourceUpdate: func(ctx context.Context, client client.Client, subResourceName string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
						return updateStatus(obj)
					},
					SubResourcePatch: func(ctx context.Context, client client.Client, subResourceName string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
						return updateStatus(obj)
					},
				}).
				Build()
			fContext := obscontext.ForwarderContext{
				Client:    fakeClient,
				Reader:    fakeClient,
				Forwarder: &clf,
				ConfigMaps: map[string]*corev1.ConfigMap{
					cm.Name: cm,
				},
			}
			r := ClusterLogForwarderReconciler{
				PollInterval: 500 * time.Millisecond,
				TimeOut:      1 * time.Second,
				NewForwarderContext: func() obscontext.ForwarderContext {
					return fContext
				},
			}

			_, err := r.Reconcile(context.TODO(), ctrl.Request{
				NamespacedName: types.NamespacedName{Namespace: clf.Namespace, Name: clf.Name},
			})
			Expect(err).To(Succeed())
			Expect(fContext.Forwarder.Status.Conditions).To(HaveCondition(obs.ConditionTypeReady, true, "", ""), json.MustMarshal(fContext.Forwarder.Status.Conditions))
		})
	})

	Context("cluster-scoped resource cleanup finalizer", func() {
		newReconciler := func(fakeClient client.Client, forwarder *obs.ClusterLogForwarder) ClusterLogForwarderReconciler {
			return ClusterLogForwarderReconciler{
				PollInterval: 500 * time.Millisecond,
				TimeOut:      1 * time.Second,
				NewForwarderContext: func() obscontext.ForwarderContext {
					return obscontext.ForwarderContext{Client: fakeClient, Reader: fakeClient, Forwarder: forwarder}
				},
			}
		}

		It("should add the finalizer to a new forwarder so deletion cleanup is guaranteed to run", func() {
			clf := &obs.ClusterLogForwarder{
				ObjectMeta: metav1.ObjectMeta{Name: "collector", Namespace: "app-ns"},
				Spec:       obs.ClusterLogForwarderSpec{ManagementState: obs.ManagementStateUnmanaged},
			}
			fakeClient := fake.NewClientBuilder().WithRuntimeObjects(clf).Build()
			r := newReconciler(fakeClient, clf)

			_, err := r.Reconcile(context.TODO(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: clf.Namespace, Name: clf.Name}})
			Expect(err).To(Succeed())

			persisted := &obs.ClusterLogForwarder{}
			Expect(fakeClient.Get(context.TODO(), types.NamespacedName{Namespace: clf.Namespace, Name: clf.Name}, persisted)).To(Succeed())
			Expect(controllerutil.ContainsFinalizer(persisted, clusterScopedResourcesFinalizer)).To(BeTrue(),
				"Exp. the finalizer to be persisted so the forwarder cannot be removed before cleanup runs")
		})

		It("should remove the finalizer only after cleanup succeeds", func() {
			now := metav1.Now()
			clf := &obs.ClusterLogForwarder{
				ObjectMeta: metav1.ObjectMeta{
					Name: "collector", Namespace: "app-ns",
					Finalizers:        []string{clusterScopedResourcesFinalizer},
					DeletionTimestamp: &now,
				},
				Spec: obs.ClusterLogForwarderSpec{ServiceAccount: obs.ServiceAccount{Name: "collector"}},
			}
			fakeClient := fake.NewClientBuilder().WithRuntimeObjects(clf).Build()
			r := newReconciler(fakeClient, clf)

			_, err := r.Reconcile(context.TODO(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: clf.Namespace, Name: clf.Name}})
			Expect(err).To(Succeed())

			// Removing the last finalizer lets Kubernetes complete the deletion, so the forwarder
			// is fully gone now - there is no finalizer left to inspect on it.
			getErr := fakeClient.Get(context.TODO(), types.NamespacedName{Namespace: clf.Namespace, Name: clf.Name}, &obs.ClusterLogForwarder{})
			Expect(apierrors.IsNotFound(getErr)).To(BeTrue(), "Exp. the forwarder to be fully deleted once cleanup released its finalizer")
		})

		It("should keep the finalizer and retry when cleanup fails", func() {
			now := metav1.Now()
			clf := &obs.ClusterLogForwarder{
				ObjectMeta: metav1.ObjectMeta{
					Name: "collector", Namespace: "app-ns",
					Finalizers:        []string{clusterScopedResourcesFinalizer},
					DeletionTimestamp: &now,
				},
				Spec: obs.ClusterLogForwarderSpec{ServiceAccount: obs.ServiceAccount{Name: "collector"}},
			}
			boom := errors.New("boom")
			fakeClient := fake.NewClientBuilder().WithRuntimeObjects(clf).WithInterceptorFuncs(interceptor.Funcs{
				Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
					if _, ok := obj.(*v1.ClusterRoleBinding); ok {
						return boom
					}
					return c.Delete(ctx, obj, opts...)
				},
			}).Build()
			r := newReconciler(fakeClient, clf)

			_, err := r.Reconcile(context.TODO(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: clf.Namespace, Name: clf.Name}})
			Expect(err).To(MatchError(boom))

			persisted := &obs.ClusterLogForwarder{}
			Expect(fakeClient.Get(context.TODO(), types.NamespacedName{Namespace: clf.Namespace, Name: clf.Name}, persisted)).To(Succeed(),
				"Exp. the forwarder to still exist, held by its finalizer")
			Expect(controllerutil.ContainsFinalizer(persisted, clusterScopedResourcesFinalizer)).To(BeTrue(),
				"Exp. the finalizer to remain so cleanup is retried on the next reconcile")
		})
	})

	Context("LOG-10804 receiver-only workloads", func() {
		const receiverCLF = `
apiVersion: observability.openshift.io/v1
kind: ClusterLogForwarder
metadata:
  name: receiver
  namespace: openshift-logging
spec:
  managementState: Managed
  serviceAccount:
    name: receiver
  inputs:
    - name: http-in
      type: receiver
      receiver:
        type: http
        port: 8443
        http:
          format: kubeAPIAudit
  outputs:
    - name: http-out
      type: http
      http:
        url: http://localhost:9999
  pipelines:
    - name: pipeline
      inputRefs:
        - http-in
      outputRefs:
        - http-out
`
		var (
			clf        obs.ClusterLogForwarder
			fakeClient client.Client
		)

		// reconcile runs Reconcile for a receiver-only CLF with a pre-existing stale DaemonSet
		reconcile := func(allowed bool) {
			clf = obs.ClusterLogForwarder{}
			test.MustUnmarshal(receiverCLF, &clf)
			staleDS := runtime.NewDaemonSet(clf.Namespace, clf.Name)
			updateStatus := func(obj client.Object) error {
				if aCLF, ok := obj.(*obs.ClusterLogForwarder); ok {
					clf.Status = aCLF.Status
				}
				return nil
			}
			fakeClient = fake.NewClientBuilder().WithRuntimeObjects(
				&clf,
				staleDS,
				auth.NewMetaDataReaderClusterRoleBinding(clf.Namespace, clf.Spec.ServiceAccount.Name),
				runtime.NewServiceAccount(clf.Namespace, clf.Spec.ServiceAccount.Name),
				auth.NewSCC(),
			).
				WithInterceptorFuncs(interceptor.Funcs{
					Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
						if sar, ok := obj.(*authv1.SubjectAccessReview); ok {
							sar.Status.Allowed = allowed
							return nil
						}
						return c.Create(ctx, obj, opts...)
					},
					SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
						return updateStatus(obj)
					},
					SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
						return updateStatus(obj)
					},
				}).
				Build()
			fContext := obscontext.ForwarderContext{
				Client:    fakeClient,
				Reader:    fakeClient,
				Forwarder: &clf,
			}
			r := ClusterLogForwarderReconciler{
				PollInterval: 100 * time.Millisecond,
				TimeOut:      500 * time.Millisecond,
				NewForwarderContext: func() obscontext.ForwarderContext {
					return fContext
				},
			}
			_, _ = r.Reconcile(context.TODO(), ctrl.Request{
				NamespacedName: types.NamespacedName{Namespace: clf.Namespace, Name: clf.Name},
			})
		}

		It("should remove a pre-existing DaemonSet when validation fails and the collector must be undeployed", func() {
			reconcile(false)
			Expect(clf.Status.Conditions).To(HaveCondition(obs.ConditionTypeAuthorized, false, obs.ReasonClusterRoleMissing, ""), json.MustMarshal(clf.Status.Conditions))
			err := fakeClient.Get(context.TODO(), types.NamespacedName{Namespace: clf.Namespace, Name: clf.Name}, &apps.DaemonSet{})
			Expect(apierrors.IsNotFound(err)).To(BeTrue(), "expected the stale DaemonSet to be removed")
			crbName := auth.NewMetaDataReaderClusterRoleBinding(clf.Namespace, clf.Spec.ServiceAccount.Name).Name
			err = fakeClient.Get(context.TODO(), types.NamespacedName{Name: crbName}, &v1.ClusterRoleBinding{})
			Expect(apierrors.IsNotFound(err)).To(BeTrue(), "expected the stale metadata-reader binding to be pruned")
		})

		It("should replace a pre-existing DaemonSet with a Deployment when validation passes", func() {
			reconcile(true)
			err := fakeClient.Get(context.TODO(), types.NamespacedName{Namespace: clf.Namespace, Name: clf.Name}, &apps.DaemonSet{})
			Expect(apierrors.IsNotFound(err)).To(BeTrue(), "expected the stale DaemonSet to be removed")
			Expect(fakeClient.Get(context.TODO(), types.NamespacedName{Namespace: clf.Namespace, Name: clf.Name}, &apps.Deployment{})).To(Succeed())
		})
	})

})
