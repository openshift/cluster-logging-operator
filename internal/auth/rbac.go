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

const metadataReaderClusterRoleName = "metadata-reader"

// ReconcileRBAC grants the metadata-reader and SCC RBAC unconditionally. Used by the
// LogFileMetricExporter, which always needs metadata-reader and has no forwarder spec to gate it on.
func ReconcileRBAC(k8sClient client.Client, rbacName, saNamespace, saName string, owner metav1.OwnerReference) error {
	if err := ReconcileMetadataReaderRBAC(k8sClient, saNamespace, saName, owner); err != nil {
		return err
	}
	return ReconcileSCCRBAC(k8sClient, rbacName, saNamespace, saName, owner)
}

// ReconcileForwarderRBAC reconciles RBAC for a ClusterLogForwarder's collector, gating the
// metadata-reader grant on specNeedsMetadataReader and pruning bindings no longer needed.
func ReconcileForwarderRBAC(k8sClient client.Client, reader client.Reader, forwarder *obs.ClusterLogForwarder, owner metav1.OwnerReference) error {
	saName := forwarder.Spec.ServiceAccount.Name
	if err := ReconcileSCCRBAC(k8sClient, forwarder.Name, forwarder.Namespace, saName, owner); err != nil {
		return err
	}
	if specNeedsMetadataReader(forwarder.Spec) {
		if err := ReconcileMetadataReaderRBAC(k8sClient, forwarder.Namespace, saName, owner); err != nil {
			return err
		}
	}
	return PruneMetadataReaderRBAC(k8sClient, reader, forwarder)
}

// ReconcileMetadataReaderRBAC binds the cluster-wide metadata-reader ClusterRole to the service account.
func ReconcileMetadataReaderRBAC(k8sClient client.Client, saNamespace, saName string, owner metav1.OwnerReference) error {
	desiredCRB := NewMetaDataReaderClusterRoleBinding(saNamespace, saName, owner)
	return reconcile.ClusterRoleBinding(k8sClient, desiredCRB.Name, func() *rbacv1.ClusterRoleBinding { return desiredCRB })
}

// ReconcileSCCRBAC grants the service account use of logging-scc, needed by every collector
// regardless of inputs since every pod mounts a hostPath data dir.
func ReconcileSCCRBAC(k8sClient client.Client, rbacName, saNamespace, saName string, owner metav1.OwnerReference) error {
	desiredSCCRole := NewServiceAccountSCCRole(saNamespace, saName, owner)
	if err := reconcile.Role(k8sClient, desiredSCCRole); err != nil {
		return err
	}

	desiredSCCRoleBinding := NewServiceAccountSCCRoleBinding(saNamespace, rbacName, desiredSCCRole.Name, saName, owner)
	return reconcile.RoleBinding(k8sClient, desiredSCCRoleBinding)
}

// PruneMetadataReaderRBAC removes metadata-reader bindings no forwarder in the namespace needs any
// more (lost container-source inputs, or spec.serviceAccount.name changed) - garbage collection
// can't reclaim them since a namespaced owner can't own a cluster-scoped object. Matches by
// subject, not name: metadata-reader-<namespace>-<sa> is ambiguous (ns "foo"+sa "bar-baz" collides
// with ns "foo-bar"+sa "baz").
func PruneMetadataReaderRBAC(k8sClient client.Client, reader client.Reader, forwarder *obs.ClusterLogForwarder) error {
	namespace := forwarder.Namespace
	needed, err := serviceAccountsNeedingMetadataReader(k8sClient, namespace, forwarder.Name)
	if err != nil {
		return err
	}
	// Use the forwarder we were handed, not the list above - a cached list may not show it yet.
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
		// Keep going on error so one failure doesn't block pruning the rest.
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
		// Exempt the LFME's own binding (checked by namespace too, so a tenant can't reuse its name
		// to make their own binding unprunable); it's not driven by any ClusterLogForwarder.
		if (subject.Name == constants.LogfilesmetricexporterName && subject.Namespace == constants.OpenshiftNS) || needed.Has(subject.Name) {
			continue
		}
		return true
	}
	return false
}

// serviceAccountsNeedingMetadataReader returns service accounts of forwarders in the namespace that
// need metadata-reader, excluding the forwarder named exclude and any forwarder being deleted
// (otherwise deleting two sharing a binding at once leaves neither releasing it).
func serviceAccountsNeedingMetadataReader(k8sClient client.Client, namespace, exclude string) (set.Set[string], error) {
	// Listed cluster-wide and filtered in memory, rather than client.InNamespace(namespace): when
	// WATCH_NAMESPACE="" (the standard all-namespaces install), controller-runtime v0.17.1's
	// multi-namespace cache only recognizes its configured namespace key (""), and errors on a
	// List scoped to any other specific namespace.
	forwarders := &obs.ClusterLogForwarderList{}
	if err := k8sClient.List(context.TODO(), forwarders); err != nil {
		return nil, err
	}
	names := set.New[string]()
	for _, forwarder := range forwarders.Items {
		if forwarder.Namespace != namespace || forwarder.Name == exclude || forwarder.DeletionTimestamp != nil {
			continue
		}
		if specNeedsMetadataReader(forwarder.Spec) {
			names.Insert(forwarder.Spec.ServiceAccount.Name)
		}
	}
	return names, nil
}

// specNeedsMetadataReader reports whether a spec has container-source inputs (application, or
// infrastructure with a container source) - the only inputs Vector's kubernetes_logs source serves.
// Also matches a pipeline referencing a reserved input name with no spec.inputs entry, since that
// entry is only materialized later by initialize.MigrateInputs.
func specNeedsMetadataReader(spec obs.ClusterLogForwarderSpec) bool {
	if internalobs.Inputs(spec.Inputs).HasContainerSource() {
		return true
	}
	for _, pipeline := range spec.Pipelines {
		for _, ref := range pipeline.InputRefs {
			switch ref {
			case string(obs.InputTypeApplication), string(obs.InputTypeInfrastructure):
				return true
			}
		}
	}
	return false
}

// NewMetaDataReaderClusterRoleBinding stubs a clusterrolebinding to allow reading of pod metadata (i.e. labels)
func NewMetaDataReaderClusterRoleBinding(saNamespace, saName string, owner metav1.OwnerReference) *rbacv1.ClusterRoleBinding {
	name := fmt.Sprintf("metadata-reader-%s-%s", saNamespace, saName)
	desired := runtime.NewClusterRoleBinding(name,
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

	utils.AddOwnerRefToObject(desired, owner)
	return desired
}

func NewServiceAccountSCCRole(namespace, name string, owner metav1.OwnerReference) *rbacv1.Role {
	name = fmt.Sprintf("%s-scc", name)
	sccRule := rbacv1.PolicyRule{
		APIGroups:     []string{"security.openshift.io"},
		ResourceNames: []string{sccName},
		Resources:     []string{"securitycontextconstraints"},
		Verbs:         []string{"use"},
	}

	desired := runtime.NewRole(namespace, name, sccRule)

	utils.AddOwnerRefToObject(desired, owner)
	return desired
}

func NewServiceAccountSCCRoleBinding(namespace, name, roleName, saName string, owner metav1.OwnerReference) *rbacv1.RoleBinding {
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

	name = fmt.Sprintf("%s-scc", name)
	desired := runtime.NewRoleBinding(namespace, name, roleRef, subject)

	utils.AddOwnerRefToObject(desired, owner)
	return desired
}
