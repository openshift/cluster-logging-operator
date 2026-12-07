package inputs

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	"github.com/openshift/cluster-logging-operator/internal/utils"
	. "github.com/openshift/cluster-logging-operator/test/matchers"
	"k8s.io/apimachinery/pkg/api/resource"
)

var _ = Describe("#ValidateInfrastructure", func() {

	var (
		input              obs.InputSpec
		expConditionTypeRE = obs.ConditionTypeValidInputPrefix + "-.*"
	)
	BeforeEach(func() {
		input = obs.InputSpec{
			Name: "myapp",
			Type: obs.InputTypeInfrastructure,
			Infrastructure: &obs.Infrastructure{
				Sources: []obs.InfrastructureSource{obs.InfrastructureSourceContainer},
			},
		}
	})
	It("should skip the validation when not an infrastructure type", func() {
		input.Type = obs.InputTypeApplication
		conds := ValidateInfrastructure(input)
		Expect(conds).To(BeEmpty())
	})
	It("should fail when an infrastructure type but has no infrastructure input", func() {
		input.Infrastructure = nil
		conds := ValidateInfrastructure(input)
		Expect(conds).To(HaveCondition(expConditionTypeRE, false, obs.ReasonMissingSpec, "myapp has nil infrastructure spec"))
	})
	It("should pass for a valid infrastructure input", func() {
		conds := ValidateInfrastructure(input)
		Expect(conds).To(HaveCondition(expConditionTypeRE, true, obs.ReasonValidationSuccess, `input.*is valid`))

	})
	It("should pass when sources is empty", func() {
		input.Infrastructure.Sources = []obs.InfrastructureSource{}
		Expect(ValidateInfrastructure(input)).To(HaveCondition(expConditionTypeRE, true, obs.ReasonValidationSuccess, `input.*is valid`))
	})
	It("should pass when sources is nil", func() {
		input.Infrastructure.Sources = nil
		Expect(ValidateInfrastructure(input)).To(HaveCondition(expConditionTypeRE, true, obs.ReasonValidationSuccess, `input.*is valid`))
	})
	It("should pass with empty sources and container tuning", func() {
		input.Infrastructure = &obs.Infrastructure{
			Sources: []obs.InfrastructureSource{},
			Tuning: &obs.InfrastructureInputTuningSpec{
				Container: &obs.ContainerInputTuningSpec{
					MaxMessageSize: utils.GetPtr(resource.MustParse("1Mi")),
				},
			},
		}
		Expect(ValidateInfrastructure(input)).To(HaveCondition(expConditionTypeRE, true, obs.ReasonValidationSuccess, `input.*is valid`))
	})
	It("should pass for valid infrastructure input with container source and MaxMessageSize", func() {
		input.Infrastructure = &obs.Infrastructure{
			Sources: []obs.InfrastructureSource{obs.InfrastructureSourceContainer},
			Tuning: &obs.InfrastructureInputTuningSpec{
				Container: &obs.ContainerInputTuningSpec{
					MaxMessageSize: utils.GetPtr(resource.MustParse("1Mi")),
				},
			},
		}
		Expect(ValidateInfrastructure(input)).To(HaveCondition(expConditionTypeRE, true, obs.ReasonValidationSuccess, `input.*is valid`))
	})
	It("should fail for valid infrastructure input with node source and MaxMessageSize", func() {
		input.Infrastructure = &obs.Infrastructure{
			Sources: []obs.InfrastructureSource{obs.InfrastructureSourceNode},
			Tuning: &obs.InfrastructureInputTuningSpec{
				Container: &obs.ContainerInputTuningSpec{
					MaxMessageSize: utils.GetPtr(resource.MustParse("1Mi")),
				},
			},
		}
		Expect(ValidateInfrastructure(input)).To(HaveCondition(expConditionTypeRE, false, obs.ReasonValidationFailure, "tuning section available only for \"container\" source type, but found node"))
	})

	Context("of tuning.maxMessageSize", func() {
		It("should pass when within the maximum allowed limit", func() {
			input.Infrastructure.Tuning = &obs.InfrastructureInputTuningSpec{
				Container: &obs.ContainerInputTuningSpec{
					MaxMessageSize: utils.GetPtr(resource.MustParse("126Mi")),
				},
			}
			Expect(ValidateInfrastructure(input)).To(HaveCondition(expConditionTypeRE, true, obs.ReasonValidationSuccess, `input.*is valid`))
		})
		It("should fail when it exceeds the maximum allowed limit", func() {
			input.Infrastructure.Tuning = &obs.InfrastructureInputTuningSpec{
				Container: &obs.ContainerInputTuningSpec{
					MaxMessageSize: utils.GetPtr(resource.MustParse("127Mi")),
				},
			}
			Expect(ValidateInfrastructure(input)).To(HaveCondition(expConditionTypeRE, false, obs.ReasonValidationFailure, `maxMessageSize must not exceed`))
		})
	})
})
