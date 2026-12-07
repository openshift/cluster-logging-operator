package inputs

import (
	"fmt"
	"regexp"
	"strings"

	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	internalobs "github.com/openshift/cluster-logging-operator/internal/api/observability"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var (
	globRE = regexp.MustCompile(`^[a-zA-Z0-9\*\-]*$`)
)

func ValidateApplication(spec obs.InputSpec) (conditions []metav1.Condition) {
	if spec.Type != obs.InputTypeApplication {
		return nil
	}

	if spec.Application == nil {
		return []metav1.Condition{
			internalobs.NewConditionFromPrefix(obs.ConditionTypeValidInputPrefix, spec.Name, false, obs.ReasonMissingSpec, fmt.Sprintf("%s has nil application spec", spec.Name)),
		}
	}
	var globFields []string
	if spec.Application.Excludes != nil {
		for i, ex := range spec.Application.Excludes {
			if !globRE.MatchString(ex.Namespace) {
				globFields = append(globFields, fmt.Sprintf("excludes[%d].namespace", i))
			}
			if !globRE.MatchString(ex.Container) {
				globFields = append(globFields, fmt.Sprintf("excludes[%d].container", i))
			}
		}
	}
	if spec.Application.Includes != nil {
		for i, in := range spec.Application.Includes {
			if !globRE.MatchString(in.Namespace) {
				globFields = append(globFields, fmt.Sprintf("includes[%d].namespace", i))
			}
			if !globRE.MatchString(in.Container) {
				globFields = append(globFields, fmt.Sprintf("includes[%d].container", i))
			}
		}
	}

	var messages []string
	if len(globFields) > 0 {
		messages = append(messages, fmt.Sprintf("globs must match %q for: %s", globRE, strings.Join(globFields, ",")))
	}
	if spec.Application.Tuning != nil {
		messages = append(messages, validateMaxMessageSize(spec.Application.Tuning.MaxMessageSize)...)
	}

	if len(messages) > 0 {
		conditions = append(conditions, internalobs.NewConditionFromPrefix(obs.ConditionTypeValidInputPrefix, spec.Name, false, obs.ReasonValidationFailure, strings.Join(messages, ",")))
	} else {
		conditions = append(conditions, internalobs.NewConditionFromPrefix(obs.ConditionTypeValidInputPrefix, spec.Name, true, obs.ReasonValidationSuccess, fmt.Sprintf("input %q is valid", spec.Name)))
	}

	return conditions
}
