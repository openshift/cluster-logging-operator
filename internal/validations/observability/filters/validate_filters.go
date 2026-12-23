package filters

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	internalobs "github.com/openshift/cluster-logging-operator/internal/api/observability"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	utilvalidation "k8s.io/apimachinery/pkg/util/validation"
	auditv1 "k8s.io/apiserver/pkg/apis/audit/v1"
	"k8s.io/utils/set"
)

var (
	// Matches dot delimited paths with alphanumeric & `_`. Any other characters added in a segment will require quotes.
	// Matches `.kubernetes.namespace_name` & `kubernetes."test-label/with slashes"` & `."@timestamp"`
	pathExpRegex = regexp.MustCompile(`^(\.[a-zA-Z0-9_]+|\."[^"]+")(\.[a-zA-Z0-9_]+|\."[^"]+")*$`)

	// Matches RFC3339 timestamps with optional fractional seconds and timezone offset.
	rfc3339Timestamp = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-](?:[01]\d|2[0-3]):[0-5]\d)$`)
)

const (
	// maxKubeAPIAuditErrors caps the number of kubeAPIAudit validation errors
	// reported in the condition message: the CRD limits a condition message to
	// 32768 characters, and a longer message makes the apiserver reject the
	// whole status update, leaving the previous status visible.
	maxKubeAPIAuditErrors = 20

	// maxValueLength bounds a user-provided value quoted in a condition
	// message, for the same reason.
	maxValueLength = 64
)

// reportValue truncates a user-provided value quoted in a validation message.
// It cuts on a rune boundary so the message stays valid UTF-8.
func reportValue(value string) string {
	if len(value) <= maxValueLength {
		return value
	}
	cut := maxValueLength
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut] + "..."
}

func ValidateFilter(spec obs.FilterSpec) (condition metav1.Condition) {

	var results []string
	switch spec.Type {
	case obs.FilterTypeDrop:
		results = append(results, validateDropFilter(spec)...)
	case obs.FilterTypePrune:
		results = append(results, validatePruneFilter(spec)...)
	case obs.FilterTypeKubeAPIAudit:
		results = append(results, validateKubeAPIAuditFilter(spec)...)
	}
	condition = internalobs.NewConditionFromPrefix(obs.ConditionTypeValidFilterPrefix, spec.Name, true, obs.ReasonValidationSuccess, fmt.Sprintf("filter %q is valid", spec.Name))
	if len(results) > 0 {
		condition.Status = metav1.ConditionFalse
		condition.Reason = obs.ReasonValidationFailure
		condition.Message = strings.Join(results, ",")
	}
	return condition
}

// validateDropFilter validates each test and their associated conditions in a drop filter.
// It sets the filter status for the specific drop test index to better diagnose problems
func validateDropFilter(filterSpec obs.FilterSpec) (results []string) {
	if len(filterSpec.DropTestsSpec) == 0 {
		results = append(results, fmt.Sprintf("%q drop filter must have at least one test spec'd", filterSpec.Name))
	}

	// Validate each test
	for i, dropTest := range filterSpec.DropTestsSpec {
		testErrors := []string{}
		if len(dropTest.DropConditions) == 0 {
			testErrors = append(testErrors, "a drop test must have at least one condition")
		}
		// For each test, validate conditions
		for _, testCondition := range dropTest.DropConditions {
			testErrors = append(testErrors, validateDropCondition(testCondition)...)
		}
		if len(testErrors) != 0 {
			results = append(results, fmt.Sprintf("%s: test[%d] %v", filterSpec.Name, i, testErrors))
		}
	}
	return results
}

func validateDropCondition(condition obs.DropCondition) (results []string) {
	// If OlderThan is used, only validate it
	if condition.OlderThan != "" {
		if err := validateOlderThan(condition.OlderThan); err != "" {
			return append(results, err)
		}
		return results
	}

	// No OlderThan, validate Field and regex
	if err := validateFieldPath(condition.Field); err != "" {
		results = append(results, err)
	}

	// This should already be validated by the schema, but keeping here for backwards compatibility
	if condition.Matches != "" && condition.NotMatches != "" {
		results = append(results, "only one of matches or notMatches can be defined at once")
	}

	if strings.ContainsAny(condition.Matches, "'\n\r") || strings.ContainsAny(condition.NotMatches, "'\n\r") {
		results = append(results, "matches/notMatches must not contain single quotes, newlines, or carriage returns")
	}

	regexToCompile := condition.Matches
	if condition.NotMatches != "" {
		regexToCompile = condition.NotMatches
	}

	if _, err := regexp.Compile(regexToCompile); err != nil {
		results = append(results, "matches/notMatches must be a valid regular expression")
	}

	return results
}

func validateOlderThan(value string) string {
	if _, err := time.Parse(time.DateOnly, value); err == nil {
		return ""
	}
	if rfc3339Timestamp.MatchString(value) {
		if _, err := time.Parse(time.RFC3339, value); err == nil {
			return ""
		}
	}
	return fmt.Sprintf("invalid olderThan %q: must be a valid YYYY-MM-DD or RFC3339 timestamp with an explicit offset", value)
}

func validatePruneFilter(filterSpec obs.FilterSpec) (results []string) {
	if filterSpec.PruneFilterSpec == nil {
		results = append(results, fmt.Sprintf("%s prune filter must have one or both of `in`, `notIn`", filterSpec.Name))
		return results
	}
	errList := []string{}
	// Validate `in` paths
	if filterSpec.PruneFilterSpec.In != nil {
		for _, fieldPath := range filterSpec.PruneFilterSpec.In {
			if err := validateFieldPath(fieldPath); err != "" {
				errList = append(errList, err)
			}
		}
		// Ensure required fields are not in this list
		if valMsg := validateRequiredFields(filterSpec.PruneFilterSpec.In, "in"); valMsg != "" {
			errList = append(errList, valMsg)
		}
	}

	// Validate `notIn` paths
	if filterSpec.PruneFilterSpec.NotIn != nil {
		for _, fieldPath := range filterSpec.PruneFilterSpec.NotIn {
			if err := validateFieldPath(fieldPath); err != "" {
				errList = append(errList, err)
			}
		}
		// Ensure required fields are in this list
		if valMsg := validateRequiredFields(filterSpec.PruneFilterSpec.NotIn, "notIn"); valMsg != "" {
			errList = append(errList, valMsg)
		}
	}
	if len(errList) != 0 {
		results = append(results, fmt.Sprintf("%s: %v", filterSpec.Name, errList))
	}
	return results
}

// validateFieldPath validates a field path for correctness
func validateFieldPath(fieldPath obs.FieldPath) string {
	path := string(fieldPath)
	// Validate field starts with a '.'
	if !strings.HasPrefix(path, ".") {
		return fmt.Sprintf("%q must start with a '.'", fieldPath)
		// Validate field path
	} else if !pathExpRegex.MatchString(path) {
		return fmt.Sprintf("%q must be a valid dot delimited path expression (.kubernetes.container_name or .kubernetes.\"test-foo\")", fieldPath)
	}
	return ""
}

func validateRequiredFields(fieldList []obs.FieldPath, pruneType string) string {
	requiredFields := set.New[obs.FieldPath](".log_type", ".log_source", ".message")

	if pruneType == "in" {
		var foundInList []obs.FieldPath
		for _, field := range fieldList {
			if requiredFields.Has(field) {
				foundInList = append(foundInList, field)
			}
		}
		if len(foundInList) != 0 {
			return fmt.Sprintf("%q is/are required fields and must be removed from the `in` list.", foundInList)
		}
	} else {
		for _, field := range fieldList {
			if requiredFields.Has(field) {
				requiredFields.Delete(field)
			}
		}
		if requiredFields.Len() != 0 {
			return fmt.Sprintf("%q is/are required fields and must be included in the `notIn` list.", requiredFields.SortedList())
		}
	}

	return ""
}

// validateKubeAPIAuditFilter rejects kubeAPIAudit rule values that are semantically
// invalid: a level outside the audit Level enum silently misbehaves (the rule sets
// the level verbatim, so the None/Request/RequestResponse post-processing never
// matches), and a malformed API group name can never match a real group. The
// generator additionally escapes every value it renders into VRL, so this validation
// is defense in depth with an early, actionable error rather than the load-bearing
// injection guard.
func validateKubeAPIAuditFilter(filterSpec obs.FilterSpec) (results []string) {
	if filterSpec.KubeAPIAudit == nil {
		return results
	}
	for i, rule := range filterSpec.KubeAPIAudit.Rules {
		switch rule.Level {
		case auditv1.LevelNone, auditv1.LevelMetadata, auditv1.LevelRequest, auditv1.LevelRequestResponse:
		default:
			results = append(results, fmt.Sprintf("%s: rules[%d].level %q must be one of None, Metadata, Request, RequestResponse", filterSpec.Name, i, reportValue(string(rule.Level))))
		}
		for j, gr := range rule.Resources {
			// The empty group (the core API group) is allowed; anything else
			// must be a DNS subdomain like the audit policy validation in
			// Kubernetes itself enforces, or the generated filter can never
			// match a real group and the rule is silently skipped.
			if gr.Group != "" {
				if errs := utilvalidation.IsDNS1123Subdomain(gr.Group); len(errs) > 0 {
					results = append(results, fmt.Sprintf("%s: rules[%d].resources[%d].group %q must be a valid API group name (a DNS subdomain)", filterSpec.Name, i, j, reportValue(gr.Group)))
				}
			}
		}
	}
	if len(results) > maxKubeAPIAuditErrors {
		results = append(results[:maxKubeAPIAuditErrors], fmt.Sprintf("... and %d more errors", len(results)-maxKubeAPIAuditErrors))
	}
	return results
}
