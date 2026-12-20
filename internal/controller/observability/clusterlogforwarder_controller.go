package observability

import (
	"context"
	"encoding/json"
	"k8s.io/apimachinery/pkg/types"
	"time"

	v1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	appsv1 "k8s.io/api/apps/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	log "github.com/ViaQ/logerr/v2/log/static"
	obsv1 "github.com/openshift/cluster-logging-operator/api/observability/v1"
	internalcontext "github.com/openshift/cluster-logging-operator/internal/api/context"
	"github.com/openshift/cluster-logging-operator/internal/api/initialize"
	internalobs "github.com/openshift/cluster-logging-operator/internal/api/observability"
	"github.com/openshift/cluster-logging-operator/internal/auth"
	"github.com/openshift/cluster-logging-operator/internal/collector"
	"github.com/openshift/cluster-logging-operator/internal/utils"
	validations "github.com/openshift/cluster-logging-operator/internal/validations/observability"
	"github.com/openshift/cluster-logging-operator/version"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/set"

	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const (
	loggerName = "controller.observability"

	// clusterScopedResourcesFinalizer keeps a ClusterLogForwarder around until
	// cleanupClusterScopedResources has removed the cluster-scoped resources it owns (the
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
	internalcontext.ForwarderContext
	Scheme *runtime.Scheme
}

func (r *ClusterLogForwarderReconciler) Reconcile(ctx context.Context, req ctrl.Request) (result ctrl.Result, err error) {
	log := log.WithName(loggerName)
	log.V(3).Info("reconcile", "namespace", req.NamespacedName.Namespace, "name", req.NamespacedName.Name)

	if r.Forwarder, err = FetchClusterLogForwarder(r.Client, req.NamespacedName.Namespace, req.NamespacedName.Name); err != nil {
		if !errors.IsNotFound(err) {
			// Other error, so requeue the request
			return defaultRequeue, err
		}
		// Stop reconciliation because resource is not present anymore
		return defaultRequeue, nil
	}

	if r.Forwarder.DeletionTimestamp != nil {
		// The finalizer keeps the forwarder around until cleanup succeeds, so a failure here must
		// not remove it - the forwarder stays and this runs again on the next reconcile.
		if controllerutil.ContainsFinalizer(r.Forwarder, clusterScopedResourcesFinalizer) {
			if err := cleanupClusterScopedResources(r.ForwarderContext); err != nil {
				log.V(3).Error(err, "Failed to cleanup cluster-scoped resources")
				return defaultRequeue, err
			}
			patch := client.MergeFrom(r.Forwarder.DeepCopy())
			controllerutil.RemoveFinalizer(r.Forwarder, clusterScopedResourcesFinalizer)
			// Removing the last finalizer lets Kubernetes complete the deletion as part of this
			// same call, so a NotFound here means it already did - not a failure to retry.
			if err := r.Client.Patch(context.TODO(), r.Forwarder, patch); client.IgnoreNotFound(err) != nil {
				return defaultRequeue, err
			}
		}
		return defaultRequeue, nil
	}

	patch := client.MergeFrom(r.Forwarder.DeepCopy())
	if controllerutil.AddFinalizer(r.Forwarder, clusterScopedResourcesFinalizer) {
		if err := r.Client.Patch(context.TODO(), r.Forwarder, patch); err != nil {
			return defaultRequeue, err
		}
	}

	removeStaleStatuses(r.Forwarder)

	readyCond := internalobs.NewCondition(obsv1.ConditionTypeReady, obsv1.ConditionUnknown, obsv1.ReasonUnknownState, "")
	defer func() {
		updateStatus(r.Client, r.Forwarder, readyCond)
	}()

	if r.Forwarder.Spec.ManagementState == obsv1.ManagementStateUnmanaged {
		readyCond.Reason = obsv1.ReasonManagementStateUnmanaged
		readyCond.Message = "Updates are ignored when the managementState is Unmanaged"
		return defaultRequeue, nil
	}

	readyCond.Status = obsv1.ConditionFalse
	if err = r.Initialize(); err != nil {
		readyCond.Reason = obsv1.ReasonInitializationFailed
		readyCond.Message = err.Error()
		return defaultRequeue, nil
	}

	if !validateForwarder(r.ForwarderContext) {
		readyCond.Reason = obsv1.ReasonValidationFailure
		readyCond.Message = "collector not ready"
		if validations.MustUndeployCollector(r.Forwarder.Status.Conditions) {
			if deleteErr := collector.Remove(r.Client, r.Forwarder.Namespace, r.Forwarder.Name); deleteErr != nil {
				log.V(0).Error(deleteErr, "Unable to remove collector deployment")
			}
		}
		return defaultRequeue, err
	}

	if err = RemoveStaleWorkload(r.Client, r.Forwarder); err != nil {
		readyCond.Reason = obsv1.ReasonFailureToRemoveStaleWorkload
		readyCond.Message = err.Error()
		return defaultRequeue, err
	}

	reconcileErr := ReconcileCollector(r.ForwarderContext, collector.DefaultPollInterval, collector.DefaultTimeOut)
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
// from a daemonSet to a deployment or vise versa
func RemoveStaleWorkload(k8Client client.Client, forwarder *obsv1.ClusterLogForwarder) error {
	remove := collector.RemoveDeployment
	if internalobs.DeployAsDeployment(*forwarder) {
		remove = collector.Remove
	}
	return remove(k8Client, forwarder.Namespace, forwarder.Name)
}

// cleanupClusterScopedResources removes cluster-scoped resources a forwarder's service account no
// longer needs. A namespaced owner can't own the cluster-scoped metadata-reader binding, so garbage
// collection never reclaims it; this guarantees it's released deterministically on delete rather
// than waiting on another forwarder in the namespace to reconcile (LOG-10804).
func cleanupClusterScopedResources(forwarderContext internalcontext.ForwarderContext) error {
	return auth.PruneMetadataReaderRBAC(forwarderContext.Client, forwarderContext.Reader, forwarderContext.Forwarder)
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

// Initialize evaluates the spec and initializes any values that can not be enforced with annotations or are implied
// in their usage (i.e. reserved input names)
func (r *ClusterLogForwarderReconciler) Initialize() (err error) {
	log.V(4).Info("Initialize")
	r.AdditionalContext = utils.Options{}
	migrated := initialize.ClusterLogForwarder(*r.Forwarder, r.AdditionalContext)
	r.Forwarder = &migrated

	if r.Secrets, err = MapSecrets(r.Client, r.Forwarder.Namespace, r.Forwarder.Spec.Inputs, r.Forwarder.Spec.Outputs); err != nil {
		return err
	}

	if generatedSecrets, found := utils.GetOption[[]*corev1.Secret](r.AdditionalContext, initialize.GeneratedSecrets, []*corev1.Secret{}); found {
		for _, secret := range generatedSecrets {
			r.Secrets[secret.Name] = secret
		}
	}

	if r.ConfigMaps, err = MapConfigMaps(r.Client, r.Forwarder.Namespace, r.Forwarder.Spec.Inputs, r.Forwarder.Spec.Outputs); err != nil {
		return err
	}

	// Determine if on HCP and use the appropriate cluster Version/id
	clusterVersion, clusterID := version.HostedClusterVersion(context.TODO(), r.Reader, r.Forwarder.Namespace)
	if clusterVersion != "" && clusterID != "" {
		r.ClusterVersion = clusterVersion
		r.ClusterID = clusterID
	}

	return nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *ClusterLogForwarderReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&obsv1.ClusterLogForwarder{}).
		Owns(&corev1.ConfigMap{}).
		Owns(&appsv1.DaemonSet{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Owns(&appsv1.Deployment{}).
		Owns(&rbacv1.Role{}).
		Owns(&rbacv1.RoleBinding{}).
		Owns(&corev1.Secret{}).
		Owns(&corev1.Service{}).
		Owns(&v1.ServiceMonitor{}).
		Complete(r)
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
