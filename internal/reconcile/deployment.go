package reconcile

import (
	"context"
	"fmt"

	log "github.com/ViaQ/logerr/v2/log/static"
	"github.com/openshift/cluster-logging-operator/internal/runtime"
	"github.com/openshift/cluster-logging-operator/internal/utils"
	apps "k8s.io/api/apps/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

// Deployment reconciles a Deployment to the desired spec returning an error
// if there is an issue creating or updating to the desired state.
//
// The replica count is never reverted: whatever is already running is preserved
// across reconciles so users can adjust it directly on the Deployment (e.g.
// `kubectl scale`). The desired spec's replicas only apply on creation, when
// there is no live count to preserve.
func Deployment(k8Client client.Client, desired *apps.Deployment) error {
	dpl := runtime.NewDeployment(desired.Namespace, desired.Name)
	op, err := controllerutil.CreateOrUpdate(context.TODO(), k8Client, dpl, func() error {
		if err := utils.EnsureCanUpdateOwnedResource(dpl, desired.OwnerReferences...); err != nil {
			return err
		}
		dpl.Labels = desired.Labels
		// Preserve a user-adjusted replica count across reconciles; dpl.Spec.Replicas is
		// nil only for a Deployment that does not exist yet.
		liveReplicas := dpl.Spec.Replicas
		dpl.Spec = desired.Spec
		if liveReplicas != nil {
			dpl.Spec.Replicas = liveReplicas
		}
		dpl.OwnerReferences = desired.OwnerReferences
		return nil
	})

	if err == nil {
		log.V(3).Info(fmt.Sprintf("reconciled deployment - operation: %s", op))
	}
	return err
}
