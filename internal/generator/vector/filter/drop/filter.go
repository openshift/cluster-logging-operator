package drop

import (
	"fmt"
	"strings"
	"time"

	log "github.com/ViaQ/logerr/v2/log/static"

	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	"github.com/openshift/cluster-logging-operator/internal/generator/vector/api/transforms"
	"github.com/openshift/cluster-logging-operator/internal/generator/vector/api/types"
)

type Filter struct {
	tests []obs.DropTest
}

// NewFilter returns a drop filter
func NewFilter(dropTestsSpec []obs.DropTest) *Filter {
	return &Filter{dropTestsSpec}
}

func New(spec []obs.DropTest, inputs ...string) types.Transform {
	pf := NewFilter(spec)
	vrl, err := pf.VRL()
	if err != nil {
		log.Error(err, "bad filter", "dropSpec", spec)
		return nil
	}
	return transforms.NewFilter(vrl, inputs...)
}

func buildMatchCondition(field, pattern string, negate bool) (string, error) {
	if strings.ContainsAny(pattern, "'\n\r") {
		return "", fmt.Errorf("match pattern must not contain single quotes, newlines, or carriage returns: %q", pattern)
	}
	if negate {
		// Require the field to exist before evaluating notMatches. Otherwise a missing
		// field becomes "" via to_string(...) ?? "", !match("", pattern) is true, and
		// the drop filter incorrectly drops records that never had the field.
		return fmt.Sprintf(`(exists(%s) && !match(to_string(%s) ?? "", r'%s'))`, field, field, pattern), nil
	}
	return fmt.Sprintf(`match(to_string(%s) ?? "", r'%s')`, field, pattern), nil
}

func normalizeOlderThan(value string) (string, error) {
	if date, err := time.Parse(time.DateOnly, value); err == nil {
		return date.UTC().Format(time.RFC3339Nano), nil
	}
	timestamp, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return "", fmt.Errorf("invalid olderThan %q: %w", value, err)
	}
	return timestamp.UTC().Format(time.RFC3339Nano), nil
}

func buildOlderThanCondition(olderThan string) (string, error) {
	cutoff, err := normalizeOlderThan(olderThan)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`((parse_timestamp(to_string(.timestamp) ?? "", "%%+") < t'%s') ?? false)`, cutoff), nil
}

func (f *Filter) VRL() (string, error) {
	vrlTests := []string{}
	for _, test := range f.tests {
		condList := []string{}
		for _, cond := range test.DropConditions {
			var matchExpr string
			var err error
			if cond.OlderThan != "" {
				matchExpr, err = buildOlderThanCondition(cond.OlderThan)
			} else {
				field := fmt.Sprintf("._internal%s", cond.Field)
				if cond.Matches != "" {
					matchExpr, err = buildMatchCondition(field, cond.Matches, false)
				} else {
					matchExpr, err = buildMatchCondition(field, cond.NotMatches, true)
				}
			}
			if err != nil {
				return "", err
			}
			condList = append(condList, matchExpr)
		}
		// Concatenate the conditions with ANDs and add Vector's error coalescing.
		// If any errors arise from the match such as, `cond.Field` not being a string or a field
		// is not present in the record, then it will automatically evaluate to false for the condition and specific test.
		vrlCondition := "(" + strings.Join(condList, " && ") + ")"
		vrlTests = append(vrlTests, vrlCondition)
	}

	// Vector's transform.Filter keeps logs that match the condition
	// Need `!()` to negate the whole expression if any condition evaluates to TRUE to drop logs
	return "!(" + strings.Join(vrlTests, " || ") + ")", nil
}
