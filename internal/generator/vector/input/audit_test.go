package input

import (
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	"github.com/openshift/cluster-logging-operator/internal/generator/vector/adapters"
	"github.com/openshift/cluster-logging-operator/internal/utils"
	"k8s.io/apimachinery/pkg/api/resource"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("auditMaxLineBytes", func() {
	newInput := func(maxMessageSize *resource.Quantity) *adapters.Input {
		return adapters.NewInput(obs.InputSpec{
			Name: "myaudit",
			Type: obs.InputTypeAudit,
			Audit: &obs.Audit{
				Sources: []obs.AuditSource{obs.AuditSourceAuditd},
				Tuning: &obs.AuditInputTuningSpec{
					MaxMessageSize: maxMessageSize,
				},
			},
		})
	}

	It("resolves a fractional binary quantity to the same byte limit as its equivalent whole-unit quantity", func() {
		fractional := auditMaxLineBytes(newInput(utils.GetPtr(resource.MustParse("1.5Mi"))))
		wholeUnit := auditMaxLineBytes(newInput(utils.GetPtr(resource.MustParse("1536Ki"))))

		Expect(fractional).To(Equal(wholeUnit))
		Expect(fractional).To(BeEquivalentTo(1572864))
	})

	It("falls back to the default when no tuning is configured", func() {
		Expect(auditMaxLineBytes(adapters.NewInput(obs.InputSpec{
			Type:  obs.InputTypeAudit,
			Audit: &obs.Audit{Sources: []obs.AuditSource{obs.AuditSourceAuditd}},
		}))).To(Equal(int64(MaxLineBytes)))
	})

	It("falls back to the default for a non-positive quantity", func() {
		Expect(auditMaxLineBytes(newInput(utils.GetPtr(resource.MustParse("0"))))).To(Equal(int64(MaxLineBytes)))
	})

	It("falls back to the default for a quantity that overflows int64 instead of wrapping to a small limit", func() {
		// 2^64 + 2048: wraps around to 2048 if converted via a plain int64 cast.
		overflowing := utils.GetPtr(resource.MustParse("18446744073709553664"))
		Expect(auditMaxLineBytes(newInput(overflowing))).To(Equal(int64(MaxLineBytes)))
	})
})
