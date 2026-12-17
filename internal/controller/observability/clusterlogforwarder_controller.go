package observability

import (
	"context"
	"encoding/json"
	"time"

	v1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	appsv1 "k8s.io/api/apps/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	log "github.com/ViaQ/logerr/v2/log/static"
	configv1 "github.com/openshift/api/config/v1"
	obsv1 "github.com/openshift/cluster-logging-operator/api/observability/v1"
	internalcontext "github.com/openshift/cluster-logging-operator/internal/api/context"
	internalinit "github.com/openshift/cluster-logging-operator/internal/api/initialize"
	internalobs "github.com/openshift/cluster-logging-operator/internal/api/observability"
	"github.com/openshift/cluster-logging-operator/internal/auth"
	"github.com/openshift/cluster-logging-operator/internal/collector"
	"github.com/openshift/cluster-logging-operator/internal/factory"
	"github.com/openshift/cluster-logging-operator/internal/tls"
	"github.com/openshift/cluster-logging-operator/internal/utils"
	validations "github.com/openshift/cluster-logging-operator/internal/validations/observability"
	"github.com/openshift/cluster-logging-operator/version"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/set"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const (
	loggerName = "controller.observability"

	// clusterScopedResourcesFinalizer keeps a ClusterLogForwarder around until
	// cleanupClusterScopedResources has removed the cluster-scoped resources it owns (e.g. the
	// metadata-reader ClusterRoleBinding), which normal garbage collection cannot reclaim.
	clusterScopedResourcesFinalizer = "observability.openshift.io/cluster-scoped-resources"
)

var (
	// periodicRequeue to ensure CLF collection permissions are still valid.  We can not watch
	// ClusterRoleBindings since there is no effective way to associate known CLF with a given binding to
	// avoid needing to reconcile all CRB events
	periodicRequeue = ctrl.Result{
		RequeueAfter: time.Minute * 5,
	}

	defaultRequeue = ctrl.Result{}
)

// ClusterLogForwarderReconciler reconciles a ClusterLogForwarder object
type ClusterLogForwarderReconciler struct {
	Scheme *runtime.Scheme

	NewForwarderContext func() internalcontext.ForwarderContext

	PollInterval time.Duration

	TimeOut time.Duration
}

func (r *ClusterLogForwarderReconciler) Reconcile(_ context.Context, req ctrl.Request) (result ctrl.Result, err error) {
	log := log.WithName(loggerName)
	log.V(3).Info("reconcile", "namespace", req.Namespace, "name", req.Name)

	cxt := r.NewForwarderContext()
	if cxt.Forwarder, err = FetchClusterLogForwarder(cxt.Client, req.Namespace, req.Name); err != nil {
		if !errors.IsNotFound(err) {
			// Other error, so requeue the request
			return defaultRequeue, err
		}
		// Stop reconciliation because resource is not present anymore
		return defaultRequeue, nil
	}

	if cxt.Forwarder.DeletionTimestamp != nil {
		// The finalizer keeps the forwarder around until cleanup succeeds, so a failure here
		// must not remove it - the forwarder stays and this runs again on the next reconcile.
		if controllerutil.ContainsFinalizer(cxt.Forwarder, clusterScopedResourcesFinalizer) {
			if err := cleanupClusterScopedResources(cxt); err != nil {
				log.V(3).Error(err, "Failed to cleanup cluster-scoped resources")
				return defaultRequeue, err
			}
			patch := client.MergeFrom(cxt.Forwarder.DeepCopy())
			controllerutil.RemoveFinalizer(cxt.Forwarder, clusterScopedResourcesFinalizer)
			// Removing the last finalizer lets Kubernetes complete the deletion as part of this
			// same call, so a NotFound here means it already did - not a failure to retry.
			if err := cxt.Client.Patch(context.TODO(), cxt.Forwarder, patch); client.IgnoreNotFound(err) != nil {
				return defaultRequeue, err
			}
		}
		return defaultRequeue, nil
	}

	patch := client.MergeFrom(cxt.Forwarder.DeepCopy())
	if controllerutil.AddFinalizer(cxt.Forwarder, clusterScopedResourcesFinalizer) {
		if err := cxt.Client.Patch(context.TODO(), cxt.Forwarder, patch); err != nil {
			return defaultRequeue, err
		}
	}

	removeStaleStatuses(cxt.Forwarder)

	readyCond := internalobs.NewCondition(obsv1.ConditionTypeReady, obsv1.ConditionUnknown, obsv1.ReasonUnknownState, "")
	defer func() {
		updateStatus(cxt.Client, cxt.Forwarder, readyCond)
	}()

	if cxt.Forwarder.Spec.ManagementState == obsv1.ManagementStateUnmanaged {
		readyCond.Reason = obsv1.ReasonManagementStateUnmanaged
		readyCond.Message = "Updates are ignored when the managementState is Unmanaged"
		return defaultRequeue, nil
	}

	readyCond.Status = obsv1.ConditionFalse
	if cxt, err = initialize(cxt); err != nil {
		readyCond.Reason = obsv1.ReasonInitializationFailed
		readyCond.Message = err.Error()
		return defaultRequeue, nil
	}

	if !validateForwarder(cxt) {
		readyCond.Reason = obsv1.ReasonValidationFailure
		readyCond.Message = "collector not ready"
		if validations.MustUndeployCollector(cxt.Forwarder.Status.Conditions) {
			// Remove both workload kinds: the workload shape may have changed (e.g. a
			// receiver-only forwarder formerly deployed as a privileged DaemonSet), so the
			// stale workload must not survive a failed validation.
			for _, removeFunc := range []func(client.Client, string, string) error{collector.RemoveDaemonset, collector.RemoveDeployment} {
				if deleteErr := removeFunc(cxt.Client, cxt.Forwarder.Namespace, cxt.Forwarder.Name); deleteErr != nil {
					log.V(0).Error(deleteErr, "Unable to remove collector workload")
				}
			}
			// ReconcileCollector (and with it ReconcileForwarderRBAC) never runs on this
			// path, so a forwarder whose spec no longer justifies the metadata-reader grant
			// would otherwise keep a stale binding until validation passes again.
			if internalobs.DeployAsDeployment(*cxt.Forwarder) {
				if pruneErr := auth.PruneMetadataReaderRBAC(cxt.Client, cxt.Reader, cxt.Forwarder); pruneErr != nil {
					log.V(0).Error(pruneErr, "Unable to prune metadata-reader RBAC")
				}
			}
		}
		return defaultRequeue, err
	}

	if err = RemoveStaleWorkload(cxt.Client, cxt.Forwarder); err != nil {
		readyCond.Reason = obsv1.ReasonFailureToRemoveStaleWorkload
		readyCond.Message = err.Error()
		return defaultRequeue, err
	}

	reconcileErr := ReconcileCollector(cxt, r.PollInterval, r.TimeOut)
	if reconcileErr != nil {
		log.V(2).Error(reconcileErr, "reconcile error")
		readyCond.Reason = obsv1.ReasonDeploymentError
		readyCond.Message = reconcileErr.Error()
		return defaultRequeue, reconcileErr
	}
	readyCond.Reason = obsv1.ReasonReconciliationComplete
	readyCond.Status = obsv1.ConditionTrue

	return periodicRequeue, nil
}

// RemoveStaleWorkload removes existing workload if the ClusterLogForwarder was modified such that the deployment will change
// from a daemonSet to a deployment or vice versa
func RemoveStaleWorkload(k8Client client.Client, forwarder *obsv1.ClusterLogForwarder) error {
	remove := collector.RemoveDeployment
	if internalobs.DeployAsDeployment(*forwarder) {
		remove = collector.RemoveDaemonset
	}
	return remove(k8Client, forwarder.Namespace, forwarder.Name)
}

// cleanupClusterScopedResources removes cluster-scoped resources that cannot be garbage collected
func cleanupClusterScopedResources(context internalcontext.ForwarderContext) error {
	resourceNames := factory.ResourceNames(*context.Forwarder)
	// Delete the metrics auth ClusterRoleBinding (NotFound errors are ignored by DeleteMetricsAuthRBAC)
	if err := auth.DeleteMetricsAuthRBAC(context.Client, resourceNames.MetricsAuthClusterRoleBinding); err != nil {
		return err
	}
	// A namespaced owner cannot own the cluster-scoped metadata-reader binding, so garbage
	// collection never reclaims it and the cluster-wide grant would outlive the forwarder.
	return auth.PruneMetadataReaderRBAC(context.Client, context.Reader, context.Forwarder)
}

func MapSecrets(k8Client client.Client, namespace string, inputs internalobs.Inputs, outputs internalobs.Outputs) (secretMap map[string]*corev1.Secret, err error) {
	names := set.New(inputs.SecretNames()...)
	names.Insert(outputs.SecretNames()...)
	log.WithName(loggerName).V(4).Info("MapSecrets", "names", names.SortedList())
	secretMap = map[string]*corev1.Secret{}
	var secrets []*corev1.Secret
	if secrets, err = FetchSecrets(k8Client, namespace, names.UnsortedList()...); err != nil {
		return nil, err
	}
	for _, s := range secrets {
		log.WithName(loggerName).V(4).Info("fetched", "name", s.Name)
		secretMap[s.Name] = s
	}
	return secretMap, nil
}

func MapConfigMaps(k8Client client.Client, namespace string, inputs internalobs.Inputs, outputs internalobs.Outputs) (configMaps map[string]*corev1.ConfigMap, err error) {
	names := set.New(inputs.ConfigmapNames()...)
	names.Insert(outputs.ConfigmapNames()...)
	log.WithName(loggerName).V(4).Info("MapConfigMaps", "names", names.SortedList())
	configMaps = map[string]*corev1.ConfigMap{}
	var configs []*corev1.ConfigMap
	if configs, err = FetchConfigMaps(k8Client, namespace, names.UnsortedList()...); err != nil {
		return nil, err
	}
	for _, cm := range configs {
		log.WithName(loggerName).V(4).Info("fetched", "name", cm.Name)
		configMaps[cm.Name] = cm
	}
	return configMaps, nil
}

// initialize evaluates the spec and initializes any values that can not be enforced with annotations or are implied
// in their usage (i.e. reserved input names)
func initialize(cxt internalcontext.ForwarderContext) (internalcontext.ForwarderContext, error) {
	log.V(4).Info("Initialize")
	var err error
	cxt.AdditionalContext = utils.Options{}
	migrated := internalinit.ClusterLogForwarder(*cxt.Forwarder, cxt.AdditionalContext)
	cxt.Forwarder = &migrated

	if cxt.Secrets, err = MapSecrets(cxt.Client, cxt.Forwarder.Namespace, cxt.Forwarder.Spec.Inputs, cxt.Forwarder.Spec.Outputs); err != nil {
		return cxt, err
	}

	if generatedSecrets, found := utils.GetOption[[]*corev1.Secret](cxt.AdditionalContext, internalinit.GeneratedSecrets, []*corev1.Secret{}); found {
		for _, secret := range generatedSecrets {
			cxt.Secrets[secret.Name] = secret
		}
	}

	if cxt.ConfigMaps, err = MapConfigMaps(cxt.Client, cxt.Forwarder.Namespace, cxt.Forwarder.Spec.Inputs, cxt.Forwarder.Spec.Outputs); err != nil {
		return cxt, err
	}

	// Determine if on HCP and use the appropriate cluster Version/id
	clusterVersion, clusterID := version.HostedClusterVersion(context.TODO(), cxt.Reader, cxt.Forwarder.Namespace)
	if clusterVersion != "" && clusterID != "" {
		cxt.ClusterVersion = clusterVersion
		cxt.ClusterID = clusterID
	}
	return cxt, nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *ClusterLogForwarderReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&obsv1.ClusterLogForwarder{}).
		Owns(&corev1.ConfigMap{}).
		Owns(&appsv1.DaemonSet{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Owns(&appsv1.Deployment{}).
		Owns(&networkingv1.NetworkPolicy{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Owns(&rbacv1.Role{}).
		Owns(&rbacv1.RoleBinding{}).
		Owns(&corev1.Secret{}).
		Owns(&corev1.Service{}).
		Owns(&v1.ServiceMonitor{}).
		Watches(
			&configv1.APIServer{},
			handler.EnqueueRequestsFromMapFunc(r.mapAPIServerToClusterLogForwarders),
			builder.WithPredicates(tls.APIServerTLSProfileChangedPredicate(true)),
		).
		Complete(r)
}

// mapAPIServerToClusterLogForwarders maps APIServer changes to all ClusterLogForwarders
func (r *ClusterLogForwarderReconciler) mapAPIServerToClusterLogForwarders(ctx context.Context, obj client.Object) []ctrl.Request {
	if !tls.IsClusterAPIServer(obj) {
		return nil
	}

	// List all ClusterLogForwarders across all namespaces
	clfList := &obsv1.ClusterLogForwarderList{}
	if err := r.NewForwarderContext().Client.List(ctx, clfList); err != nil {
		log.Error(err, "Failed to list ClusterLogForwarders")
		return nil
	}

	requests := make([]ctrl.Request, 0, len(clfList.Items))
	for _, clf := range clfList.Items {
		requests = append(requests, ctrl.Request{
			NamespacedName: types.NamespacedName{
				Name:      clf.Name,
				Namespace: clf.Namespace,
			},
		})
	}
	log.V(2).Info("APIServer TLS profile changed, enqueuing ClusterLogForwarders", "count", len(requests))
	return requests
}

func validateForwarder(forwarderContext internalcontext.ForwarderContext) (valid bool) {
	validations.ValidateClusterLogForwarder(forwarderContext)

	validCond := internalobs.NewCondition(obsv1.ConditionTypeValid, obsv1.ConditionTrue, obsv1.ReasonValidationSuccess, "")
	if valid = internalobs.IsValidSpec(*forwarderContext.Forwarder); !valid {
		validCond.Status = obsv1.ConditionFalse
		validCond.Reason = obsv1.ReasonValidationFailure
		validCond.Message = "one or more conditions [inputs, outputs, pipelines, filters] have failed validation"
	}
	internalobs.SetCondition(&forwarderContext.Forwarder.Status.Conditions, validCond)
	return valid
}

func updateStatus(k8Client client.Client, instance *obsv1.ClusterLogForwarder, ready metav1.Condition) {
	internalobs.SetCondition(&instance.Status.Conditions, ready)
	jsonPatch, _ := json.Marshal(map[string]interface{}{
		"status": instance.Status,
	})
	if err := k8Client.Status().Patch(context.TODO(), instance, client.RawPatch(types.MergePatchType, jsonPatch)); err != nil {
		log.Error(err, "Error updating status", "status", instance.Status)
	}
}

func removeStaleStatuses(forwarder *obsv1.ClusterLogForwarder) {
	inputs := internalobs.Inputs(forwarder.Spec.Inputs)
	outputs := internalobs.Outputs(forwarder.Spec.Outputs)
	filters := internalobs.Filters(forwarder.Spec.Filters)
	pipelines := internalobs.Pipelines(forwarder.Spec.Pipelines)
	internalobs.PruneConditions(&forwarder.Status.InputConditions, inputs, obsv1.ConditionTypeValidInputPrefix)
	internalobs.PruneConditions(&forwarder.Status.OutputConditions, outputs, obsv1.ConditionTypeValidOutputPrefix)
	internalobs.PruneConditions(&forwarder.Status.FilterConditions, filters, obsv1.ConditionTypeValidFilterPrefix)
	internalobs.PruneConditions(&forwarder.Status.PipelineConditions, pipelines, obsv1.ConditionTypeValidPipelinePrefix)
}
