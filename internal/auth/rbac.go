package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"github.com/openshift/cluster-logging-operator/internal/reconcile"
	"github.com/openshift/cluster-logging-operator/internal/runtime"
	"github.com/openshift/cluster-logging-operator/internal/utils"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const systemAuthDelegatorClusterRoleName = "system:auth-delegator"

// ReconcileRBAC reconciles the RBAC specifically for the service account and SCC
func ReconcileRBAC(k8sClient client.Client, rbacName, saNamespace, saName string, owner metav1.OwnerReference) error {
	desiredCRB := NewMetaDataReaderClusterRoleBinding(saNamespace, saName)
	if err := reconcile.ClusterRoleBinding(k8sClient, desiredCRB.Name, func() *rbacv1.ClusterRoleBinding { return desiredCRB }); err != nil {
		return err
	}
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
	desired := runtime.NewClusterRoleBinding(MetaDataReaderClusterRoleBindingName(saNamespace, saName),
		rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "ClusterRole",
			Name:     "metadata-reader",
		},
		rbacv1.Subject{
			Kind:      "ServiceAccount",
			Name:      saName,
			Namespace: saNamespace,
		},
	)

	return desired
}

// MetaDataReaderClusterRoleBindingName returns a deterministic, collision-free name for the
// metadata-reader ClusterRoleBinding of a service account. A hash of the full identity is
// appended so that neither a dash in a name (namespace "foo" with account "bar-baz" and
// namespace "foo-bar" with account "baz" both read as metadata-reader-foo-bar-baz) nor
// truncation to respect the 253-character DNS subdomain limit for object names can make two
// different service accounts share one binding name.
func MetaDataReaderClusterRoleBindingName(saNamespace, saName string) string {
	const (
		prefix  = "metadata-reader-"
		maxName = 253 // RFC 1123 DNS subdomain limit for object names
	)
	sum := sha256.Sum256([]byte(saNamespace + "/" + saName))
	suffix := "-" + hex.EncodeToString(sum[:])[:12]
	readable := saNamespace + "-" + saName
	if budget := maxName - len(prefix) - len(suffix); len(readable) > budget {
		readable = readable[:budget]
	}
	return prefix + readable + suffix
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
