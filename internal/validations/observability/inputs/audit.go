package inputs

import (
	"fmt"
	"strings"

	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	internalobs "github.com/openshift/cluster-logging-operator/internal/api/observability"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func ValidateAudit(spec obs.InputSpec) []metav1.Condition {
	if spec.Type != obs.InputTypeAudit {
		return nil
	}

	if spec.Audit == nil {
		return []metav1.Condition{
			internalobs.NewConditionFromPrefix(obs.ConditionTypeValidInputPrefix, spec.Name, false, obs.ReasonMissingSpec, fmt.Sprintf("%s has nil audit spec", spec.Name)),
		}
	}

	var messages []string
	if spec.Audit.Tuning != nil {
		messages = append(messages, validateMaxMessageSize(spec.Audit.Tuning.MaxMessageSize)...)
	}
	if len(messages) > 0 {
		return []metav1.Condition{
			internalobs.NewConditionFromPrefix(obs.ConditionTypeValidInputPrefix, spec.Name, false, obs.ReasonValidationFailure, strings.Join(messages, ",")),
		}
	}
	return []metav1.Condition{
		internalobs.NewConditionFromPrefix(obs.ConditionTypeValidInputPrefix, spec.Name, true, obs.ReasonValidationSuccess, fmt.Sprintf("input %q is valid", spec.Name)),
	}
}
