package inputs

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	"github.com/openshift/cluster-logging-operator/internal/utils"
	. "github.com/openshift/cluster-logging-operator/test/matchers"
	"k8s.io/apimachinery/pkg/api/resource"
)

var _ = Describe("#ValidateAudit", func() {

	var (
		input              obs.InputSpec
		expConditionTypeRE = obs.ConditionTypeValidInputPrefix + "-.*"
	)
	BeforeEach(func() {
		input = obs.InputSpec{
			Name: "myapp",
			Type: obs.InputTypeAudit,
			Audit: &obs.Audit{
				Sources: []obs.AuditSource{obs.AuditSourceKube},
			},
		}
	})
	It("should skip the validation when not an audit type", func() {
		input.Type = obs.InputTypeApplication
		conds := ValidateAudit(input)
		Expect(conds).To(BeEmpty())
	})
	It("should fail when an audit type but has no audit input", func() {
		input.Audit = nil
		conds := ValidateAudit(input)
		Expect(conds).To(HaveCondition(expConditionTypeRE, false, obs.ReasonMissingSpec, "myapp has nil audit spec"))
	})
	It("should pass for a valid audit input", func() {
		conds := ValidateAudit(input)
		Expect(conds).To(HaveCondition(expConditionTypeRE, true, obs.ReasonValidationSuccess, `input.*is valid`))
	})
	It("should pass when sources is empty", func() {
		input.Audit.Sources = []obs.AuditSource{}
		Expect(ValidateAudit(input)).To(HaveCondition(expConditionTypeRE, true, obs.ReasonValidationSuccess, `input.*is valid`))
	})
	It("should pass when sources is nil", func() {
		input.Audit.Sources = nil
		Expect(ValidateAudit(input)).To(HaveCondition(expConditionTypeRE, true, obs.ReasonValidationSuccess, `input.*is valid`))
	})

	Context("of tuning.maxMessageSize", func() {
		It("should pass when within the maximum allowed limit", func() {
			input.Audit.Tuning = &obs.AuditInputTuningSpec{
				MaxMessageSize: utils.GetPtr(resource.MustParse("126Mi")),
			}
			Expect(ValidateAudit(input)).To(HaveCondition(expConditionTypeRE, true, obs.ReasonValidationSuccess, `input.*is valid`))
		})
		It("should fail when it exceeds the maximum allowed limit", func() {
			input.Audit.Tuning = &obs.AuditInputTuningSpec{
				MaxMessageSize: utils.GetPtr(resource.MustParse("127Mi")),
			}
			Expect(ValidateAudit(input)).To(HaveCondition(expConditionTypeRE, false, obs.ReasonValidationFailure, `maxMessageSize must not exceed`))
		})
	})
})
