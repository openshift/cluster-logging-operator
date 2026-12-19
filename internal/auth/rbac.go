package auth

import (
	"context"
	"errors"
	"fmt"

	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	internalobs "github.com/openshift/cluster-logging-operator/internal/api/observability"
	"github.com/openshift/cluster-logging-operator/internal/constants"
	"github.com/openshift/cluster-logging-operator/internal/reconcile"
	"github.com/openshift/cluster-logging-operator/internal/runtime"
	"github.com/openshift/cluster-logging-operator/internal/utils"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/set"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	systemAuthDelegatorClusterRoleName = "system:auth-delegator"
	metadataReaderClusterRoleName      = "metadata-reader"
)

// ReconcileRBAC reconciles the RBAC specifically for the service account and SCC
func ReconcileRBAC(k8sClient client.Client, rbacName, saNamespace, saName string, owner metav1.OwnerReference) error {
	if err := ReconcileMetadataReaderRBAC(k8sClient, saNamespace, saName); err != nil {
		return err
	}
	return ReconcileSCCRBAC(k8sClient, rbacName, saNamespace, saName, owner)
}

// ReconcileForwarderRBAC reconciles all the RBAC a ClusterLogForwarder's collector needs in one
// call: the logging-scc grant (only when the collector runs as a DaemonSet — receiver-only
// Deployments use an emptyDir data dir and mount nothing from the node, so no other SCC is needed),
// the metadata-reader grant (only when the spec has container-source inputs, see
// specNeedsMetadataReader), and pruning any metadata-reader binding the service account no longer
// needs. Unlike ReconcileRBAC, both grants here are conditional, so it can't share that function:
// ReconcileRBAC also backs the LogFileMetricExporter, which always needs both and has no forwarder
// spec to make those decisions from.
func ReconcileForwarderRBAC(k8sClient client.Client, reader client.Reader, forwarder *obs.ClusterLogForwarder, owner metav1.OwnerReference) error {
	saName := forwarder.Spec.ServiceAccount.Name
	if !internalobs.DeployAsDeployment(*forwarder) { // receiver-only ⇒ Deployment, no logging-scc
		if err := ReconcileSCCRBAC(k8sClient, forwarder.Name, forwarder.Namespace, saName, owner); err != nil {
			return fmt.Errorf("reconcile SCC RBAC: %w", err)
		}
	}
	if specNeedsMetadataReader(forwarder.Spec) {
		if err := ReconcileMetadataReaderRBAC(k8sClient, forwarder.Namespace, saName); err != nil {
			return fmt.Errorf("reconcile metadata-reader RBAC: %w", err)
		}
	}
	if err := PruneMetadataReaderRBAC(k8sClient, reader, forwarder); err != nil {
		return fmt.Errorf("prune metadata-reader RBAC: %w", err)
	}
	return nil
}

// ReconcileMetadataReaderRBAC binds the cluster-wide metadata-reader ClusterRole to the service
// account so the collector can enrich logs it reads from the node.
func ReconcileMetadataReaderRBAC(k8sClient client.Client, saNamespace, saName string) error {
	desiredCRB := NewMetaDataReaderClusterRoleBinding(saNamespace, saName)
	return reconcile.ClusterRoleBinding(k8sClient, desiredCRB.Name, func() *rbacv1.ClusterRoleBinding { return desiredCRB })
}

// ReconcileSCCRBAC grants the service account use of logging-scc. DaemonSet collectors need it:
// the pod mounts a hostPath data dir (internal/collector/vector/visitors.go), which no other SCC
// permits. Receiver-only Deployments use an emptyDir data dir and run without this grant (the SCC
// role/rolebinding is skipped, never deleted — stale grants are a separate cleanup effort).
func ReconcileSCCRBAC(k8sClient client.Client, rbacName, saNamespace, saName string, owner metav1.OwnerReference) error {
	desiredSCCRole := NewServiceAccountSCCRole(saNamespace, rbacName, saName, owner)
	if err := reconcile.Role(k8sClient, desiredSCCRole); err != nil {
		return err
	}

	desiredSCCRoleBinding := NewServiceAccountSCCRoleBinding(saNamespace, rbacName, saName, owner)
	if err := reconcile.RoleBinding(k8sClient, desiredSCCRoleBinding); err != nil {
		return err
	}

	// Cleanup old resources with previous naming scheme
	oldRoleName := fmt.Sprintf("%s-scc", saName)

	// List all RoleBindings in the namespace to check if any reference the old role
	roleBindings := &rbacv1.RoleBindingList{}
	if err := k8sClient.List(context.TODO(), roleBindings, client.InNamespace(saNamespace)); err != nil {
		return err
	}

	// Check if any RoleBinding references the old role
	hasReferences := false
	for _, rb := range roleBindings.Items {
		if rb.RoleRef.Name == oldRoleName {
			hasReferences = true
			break
		}
	}

	// Only delete the old role if no RoleBindings reference it
	if !hasReferences {
		if err := reconcile.DeleteRole(k8sClient, saNamespace, oldRoleName); err != nil {
			return err
		}
	}

	return nil
}

// PruneMetadataReaderRBAC removes metadata-reader ClusterRoleBindings for service accounts in the
// namespace that no forwarder needs any more. Garbage collection cannot reclaim them because a
// namespaced owner cannot own a cluster-scoped object, so this covers every way a binding is
// orphaned: a forwarder losing its container-source inputs, a change to spec.serviceAccount.name,
// and forwarder deletion (CVE-2026-133354 / LOG-10804).
//
// Candidates are discovered by RoleRef rather than the common labels this package stamps on
// bindings it creates (see NewMetaDataReaderClusterRoleBinding): a binding from before those
// labels existed would otherwise never be found, since reconcile.ClusterRoleBinding's update path
// only syncs Subjects, not Labels, and a binding that no longer needs the grant is never
// reconciled again to pick the label up - exactly the bindings this function exists to clean up.
// Among RoleRef matches, bindings are matched by their subject rather than their name: the name
// metadata-reader-<namespace>-<sa> is ambiguous - namespace "foo" with account "bar-baz" and
// namespace "foo-bar" with account "baz" both produce metadata-reader-foo-bar-baz.
func PruneMetadataReaderRBAC(k8sClient client.Client, reader client.Reader, forwarder *obs.ClusterLogForwarder) error {
	namespace := forwarder.Namespace
	needed, err := serviceAccountsNeedingMetadataReader(k8sClient, namespace, forwarder.Name)
	if err != nil {
		return err
	}
	// Decide the reconciled forwarder's own contribution from the object we were handed. A cached
	// list may not show it yet, or may still show it without its deletion timestamp.
	if forwarder.DeletionTimestamp == nil && specNeedsMetadataReader(forwarder.Spec) {
		needed.Insert(forwarder.Spec.ServiceAccount.Name)
	}

	bindings := &rbacv1.ClusterRoleBindingList{}
	if err := reader.List(context.TODO(), bindings); err != nil {
		return err
	}
	var errs []error
	for _, binding := range bindings.Items {
		if binding.RoleRef.Kind != "ClusterRole" || binding.RoleRef.Name != metadataReaderClusterRoleName {
			continue
		}
		if !bindsPrunableServiceAccount(binding, namespace, needed) {
			continue
		}
		// Attempt every prunable binding rather than stopping at the first failure, so one
		// binding's deletion error does not leave unrelated orphaned bindings behind until the
		// next reconcile.
		if err := reconcile.DeleteClusterRoleBinding(k8sClient, binding.Name); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func bindsPrunableServiceAccount(binding rbacv1.ClusterRoleBinding, namespace string, needed set.Set[string]) bool {
	for _, subject := range binding.Subjects {
		if subject.Kind != "ServiceAccount" || subject.Namespace != namespace {
			continue
		}
		// The LogFileMetricExporter maintains its own binding through these same helpers and is
		// not driven by any ClusterLogForwarder, so it must never be pruned here. Its namespace
		// must also match: a tenant forwarder could otherwise use the same account name in its
		// own namespace to make its binding permanently unprunable.
		if (subject.Name == constants.LogfilesmetricexporterName && subject.Namespace == constants.OpenshiftNS) || needed.Has(subject.Name) {
			continue
		}
		return true
	}
	return false
}

// serviceAccountsNeedingMetadataReader returns the service accounts referenced by a forwarder in
// the namespace that reads container-source logs, ignoring the one named by exclude. Forwarders
// being deleted are skipped: without that, removing two at once leaves each seeing the other and
// neither releasing the binding they share.
func serviceAccountsNeedingMetadataReader(k8sClient client.Client, namespace, exclude string) (set.Set[string], error) {
	forwarders := &obs.ClusterLogForwarderList{}
	if err := k8sClient.List(context.TODO(), forwarders, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	names := set.New[string]()
	for _, forwarder := range forwarders.Items {
		if forwarder.Name == exclude || forwarder.DeletionTimestamp != nil {
			continue
		}
		if specNeedsMetadataReader(forwarder.Spec) {
			names.Insert(forwarder.Spec.ServiceAccount.Name)
		}
	}
	return names, nil
}

// specNeedsMetadataReader reports whether a spec has container-source inputs (application, or
// infrastructure with its default or explicit container source). Vector's kubernetes_logs source,
// used only for those inputs, is the sole consumer of the metadata-reader ClusterRole - journal
// and audit sources are plain host files with no live pod/namespace lookup.
//
// This is called on two kinds of spec: the forwarder being reconciled, whose spec has already been
// through initialize.MigrateInputs (clusterlogforwarder_controller.go's initialize(), called before
// ReconcileCollector/validateForwarder) and so has a materialized spec.inputs entry for any reserved
// input name a pipeline references; and sibling forwarders in serviceAccountsNeedingMetadataReader,
// read straight from the API via k8sClient.List and never migrated, where a pipeline may reference a
// reserved input name with no corresponding spec.inputs entry at all. The pipeline loop below exists
// for that second, unmigrated case - it's redundant but harmless for the first.
func specNeedsMetadataReader(spec obs.ClusterLogForwarderSpec) bool {
	if internalobs.Inputs(spec.Inputs).HasContainerSource() {
		return true
	}
	for _, pipeline := range spec.Pipelines {
		for _, ref := range pipeline.InputRefs {
			switch ref {
			// A pipeline may reference the reserved name "application" or "infrastructure"
			// directly with no corresponding spec.inputs entry at all - that's the normal,
			// minimal way to use them, and initialize.MigrateInputs only fills in the default
			// spec.inputs entry later. HasContainerSource above can't see that case, since it
			// only looks at spec.inputs as given; this catches it.
			//
			// For "infrastructure" specifically, every way a pipeline can reference it by this
			// reserved name ends up container-inclusive, so "true" is always correct here:
			//   - No matching spec.inputs entry: MigrateInputs fills in obs.InfrastructureSources,
			//     which is container+node.
			//   - A spec.inputs entry named "infrastructure" that explicitly restricts sources
			//     (e.g. node-only): MigrateInputs unconditionally overwrites it with the same
			//     container+node default anyway - a reserved name can never be customized this
			//     way (see init_inputs_test.go "should discard a node-only customization...").
			// A genuinely node-only infrastructure input is only possible under a different,
			// non-reserved name, which never reaches this switch - that case is already handled
			// by HasContainerSource returning false above.
			case obs.InputTypeApplication.String(), obs.InputTypeInfrastructure.String():
				return true
			}
		}
	}
	return false
}

// ReconcileMetricsAuthRBAC reconciles the ClusterRoleBinding that binds system:auth-delegator to the service account
func ReconcileMetricsAuthRBAC(k8sClient client.Client, name, saNamespace, saName string) error {
	desiredMetricsAuthRoleBinding := NewMetricsAuthClusterRoleBinding(name, saNamespace, saName)
	return reconcile.ClusterRoleBinding(k8sClient, desiredMetricsAuthRoleBinding.Name, func() *rbacv1.ClusterRoleBinding { return desiredMetricsAuthRoleBinding })
}

// DeleteMetricsAuthRBAC deletes the ClusterRoleBinding for metrics authentication
func DeleteMetricsAuthRBAC(k8sClient client.Client, name string) error {
	return reconcile.DeleteClusterRoleBinding(k8sClient, name)
}

// NewMetricsAuthClusterRoleBinding binds the system:auth-delegator ClusterRole to the given service account.
func NewMetricsAuthClusterRoleBinding(name, saNamespace, saName string) *rbacv1.ClusterRoleBinding {
	return runtime.NewClusterRoleBinding(
		name,
		rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "ClusterRole",
			Name:     systemAuthDelegatorClusterRoleName,
		},
		rbacv1.Subject{
			Kind:      "ServiceAccount",
			Name:      saName,
			Namespace: saNamespace,
		},
	)
}

// NewMetaDataReaderClusterRoleBinding stubs a clusterrolebinding to allow reading of pod metadata (i.e. labels)
func NewMetaDataReaderClusterRoleBinding(saNamespace, saName string) *rbacv1.ClusterRoleBinding {
	name := fmt.Sprintf("metadata-reader-%s-%s", saNamespace, saName)
	desired := runtime.NewClusterRoleBinding(
		name,
		rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "ClusterRole",
			Name:     metadataReaderClusterRoleName,
		},
		rbacv1.Subject{
			Kind:      "ServiceAccount",
			Name:      saName,
			Namespace: saNamespace,
		},
	)
	// name identifies what this binding is, same as every other object the collector owns; the
	// binding has no single owning forwarder (it's shared per namespace+serviceAccount), so saName
	// stands in as the "instance"; component is the collector, like the rest of its RBAC and
	// workload objects - this binding plays no different architectural role than those.
	runtime.SetCommonLabels(desired, metadataReaderClusterRoleName, saName, constants.CollectorName)

	return desired
}

func NewServiceAccountSCCRole(namespace, name, saName string, owner metav1.OwnerReference) *rbacv1.Role {
	roleName := fmt.Sprintf("%s-%s-scc", name, saName)
	sccRule := rbacv1.PolicyRule{
		APIGroups:     []string{"security.openshift.io"},
		ResourceNames: []string{sccName},
		Resources:     []string{"securitycontextconstraints"},
		Verbs:         []string{"use"},
	}

	desired := runtime.NewRole(namespace, roleName, sccRule)

	utils.AddOwnerRefToObject(desired, owner)
	return desired
}

func NewServiceAccountSCCRoleBinding(namespace, name, saName string, owner metav1.OwnerReference) *rbacv1.RoleBinding {
	roleName := fmt.Sprintf("%s-%s-scc", name, saName)
	roleRef := rbacv1.RoleRef{
		APIGroup: rbacv1.GroupName,
		Kind:     "Role",
		Name:     roleName,
	}

	subject := rbacv1.Subject{
		Kind:      "ServiceAccount",
		Name:      saName,
		Namespace: namespace,
	}

	roleBindingName := fmt.Sprintf("%s-scc", name)
	desired := runtime.NewRoleBinding(namespace, roleBindingName, roleRef, subject)

	utils.AddOwnerRefToObject(desired, owner)
	return desired
}
