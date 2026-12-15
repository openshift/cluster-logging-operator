package observability

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	internalcontext "github.com/openshift/cluster-logging-operator/internal/api/context"
	internalobs "github.com/openshift/cluster-logging-operator/internal/api/observability"
	"github.com/openshift/cluster-logging-operator/internal/utils"
	utilsjson "github.com/openshift/cluster-logging-operator/internal/utils/json"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	log "github.com/ViaQ/logerr/v2/log/static"
	"github.com/openshift/cluster-logging-operator/internal/runtime"
	"github.com/openshift/cluster-logging-operator/internal/utils/sets"
	"github.com/openshift/cluster-logging-operator/internal/validations/errors"
	authorizationapi "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	//allNamespaces is used for determining cluster scoped bindings
	allNamespaces = ""
)

var infraNamespaces = regexp.MustCompile(`^default$|^openshift.*$|^kube.*$`)

// ValidatePermissions validates the serviceAccount for the CLF has the needed permissions to collect the desired inputs
func ValidatePermissions(context internalcontext.ForwarderContext) {
	clf := context.Forwarder
	k8sClient := context.Client

	var err error
	var serviceAccount *corev1.ServiceAccount
	if serviceAccount, err = getServiceAccount(clf.Spec.ServiceAccount.Name, clf.Namespace, k8sClient); err != nil {
		if apierrors.IsNotFound(err) {
			internalobs.SetCondition(&clf.Status.Conditions,
				internalobs.NewCondition(obs.ConditionTypeAuthorized, obs.ConditionFalse, obs.ReasonServiceAccountDoesNotExist, err.Error()))
			return
		}
		internalobs.SetCondition(&clf.Status.Conditions,
			internalobs.NewCondition(obs.ConditionTypeAuthorized, obs.ConditionFalse, obs.ReasonServiceAccountCheckFailure, err.Error()))
		return
	}
	// If SA present, validate permissions based off spec'd CLF inputs
	clfInputTypes := gatherPipelineInputs(*clf)
	if err = validateServiceAccountPermissions(k8sClient, clfInputTypes, *serviceAccount, clf.Namespace, clf.Name); err != nil {
		internalobs.SetCondition(&clf.Status.Conditions,
			internalobs.NewCondition(obs.ConditionTypeAuthorized, obs.ConditionFalse, obs.ReasonClusterRoleMissing, err.Error()))
		return
	}
	internalobs.SetCondition(&clf.Status.Conditions,
		internalobs.NewCondition(obs.ConditionTypeAuthorized, obs.ConditionTrue, obs.ReasonClusterRolesExist,
			fmt.Sprintf("permitted to collect log types: %v", clfInputTypes.List())))
}

func getServiceAccount(name, namespace string, k8sClient client.Client) (*corev1.ServiceAccount, error) {
	key := types.NamespacedName{Name: name, Namespace: namespace}
	proto := runtime.NewServiceAccount(namespace, name)
	// Check if service account specified exists
	if err := k8sClient.Get(context.TODO(), key, proto); err != nil {
		return nil, err
	}
	return proto, nil
}

// ValidateServiceAccountPermissions validates a service account for permissions to collect
// inputs specified by the CLF.
// i.e. collect-application-logs, collect-audit-logs, collect-infrastructure-logs
func validateServiceAccountPermissions(k8sClient client.Client, inputTypes sets.String, serviceAccount corev1.ServiceAccount, clfNamespace, name string) error {
	if inputTypes.Len() == 0 {
		err := errors.NewValidationError("There is an error in the input permission validation; no inputs were found to evaluate")
		log.Error(err, "Error while evaluating ClusterLogForwarder permissions", "namespace", clfNamespace, "name", name)
		return err
	}
	var err error
	username := utils.ServiceAccountUsername(serviceAccount.Namespace, serviceAccount.Name)

	// Perform subject access reviews for each spec'd input
	var failedInputs []string
	for _, input := range inputTypes.List() {
		log.V(3).Info("[ValidateServiceAccountPermissions]", "input", input, "username", username)
		sar := createSubjectAccessReview(username, allNamespaces, "collect", "logs", input, obs.GroupName)
		log.V(3).Info("SubjectAccessReview", "obj", utilsjson.MustMarshal(sar))
		if err = k8sClient.Create(context.TODO(), sar); err != nil {
			return err
		}
		// If input is spec'd but SA isn't authorized to collect it, fail validation
		log.V(3).Info("[ValidateServiceAccountPermissions]", "allowed", sar.Status.Allowed, "input", input)
		if !sar.Status.Allowed {
			failedInputs = append(failedInputs, input)
		}
	}

	if len(failedInputs) > 0 {
		return errors.NewValidationError("insufficient permissions on service account, not authorized to collect %q logs", failedInputs)
	}

	return nil
}

// gatherPipelineInputs returns the log types the forwarder requires permission to collect.
// It evaluates all declared inputs, including ones not referenced by a pipeline (they generate
// collector sources, so they are always collected); initializers run before validation and
// materialize reserved input names referenced by pipelines. HTTP receivers require audit and
// syslog receivers require infrastructure, given these are the expected log types from those
// receivers.
func gatherPipelineInputs(clf obs.ClusterLogForwarder) sets.String {
	inputTypes := sets.NewString()
	for _, input := range clf.Spec.Inputs {
		switch input.Type {
		case obs.InputTypeApplication:
			inputTypes.Insert(string(obs.InputTypeApplication))
			// Check if infra namespaces are spec'd
			if input.Application != nil {
				for _, in := range input.Application.Includes {
					if infraNamespaces.MatchString(in.Namespace) {
						inputTypes.Insert(string(obs.InputTypeInfrastructure))
					}
				}
			}
		case obs.InputTypeInfrastructure:
			inputTypes.Insert(string(obs.InputTypeInfrastructure))
		case obs.InputTypeAudit:
			inputTypes.Insert(string(obs.InputTypeAudit))
		case obs.InputTypeReceiver:
			if input.Receiver == nil {
				continue
			}
			switch input.Receiver.Type {
			case obs.ReceiverTypeHTTP:
				inputTypes.Insert(string(obs.InputTypeAudit))
			case obs.ReceiverTypeSyslog:
				inputTypes.Insert(string(obs.InputTypeInfrastructure))
			}
		}
	}

	return *inputTypes
}

func createSubjectAccessReview(user, namespace, verb, resource, name, resourceAPIGroup string) *authorizationapi.SubjectAccessReview {
	sar := &authorizationapi.SubjectAccessReview{
		Spec: authorizationapi.SubjectAccessReviewSpec{
			User: user,
		},
	}
	if strings.HasPrefix(resource, "/") {
		sar.Spec.NonResourceAttributes = &authorizationapi.NonResourceAttributes{
			Path: resource,
			Verb: verb,
		}
	} else {
		sar.Spec.ResourceAttributes = &authorizationapi.ResourceAttributes{
			Resource:  resource,
			Namespace: namespace,
			Group:     resourceAPIGroup,
			Verb:      verb,
			Name:      name,
		}
	}
	return sar
}
