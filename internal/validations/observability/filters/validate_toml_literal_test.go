package filters

import (
	"strings"
	"unicode/utf8"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	auditv1 "k8s.io/apiserver/pkg/apis/audit/v1"
)

// The collector config is serialized as YAML (quoted/escaped or block scalar),
// so filter values containing the former TOML literal multiline terminator or
// newlines can no longer break out of the generated collector config document.
// Values rendered into VRL are additionally escaped by the generator (JSON string
// escaping with VRL-safe unicode and interpolation handling), so they cannot break
// out of the VRL either. Admission only rejects semantically invalid kubeAPIAudit
// values (rule level outside the audit enum, malformed API group names); arbitrary
// otherwise-shaped values are safe by construction. See LOG-10361.
var _ = Describe("Filter values that formerly tripped the TOML literal guards (LOG-10361)", func() {

	Context("#validateFieldPath", func() {
		It("should accept a valid quoted segment", func() {
			Expect(validateFieldPath(`.kubernetes."test-foo"`)).To(BeEmpty())
		})
		It("should accept a quoted segment containing the former TOML literal terminator", func() {
			Expect(validateFieldPath(`.kubernetes."x'''y"`)).To(BeEmpty())
		})
	})

	Context("#KubeAPIAudit", func() {
		newSpec := func(rules ...auditv1.PolicyRule) obs.FilterSpec {
			return obs.FilterSpec{
				Name:         "my-audit",
				Type:         obs.FilterTypeKubeAPIAudit,
				KubeAPIAudit: &obs.KubeAPIAudit{Rules: rules},
			}
		}
		It("should accept benign rules", func() {
			spec := newSpec(auditv1.PolicyRule{Level: "Metadata", Namespaces: []string{"openshift-*"}, Verbs: []string{"get"}})
			Expect(ValidateFilter(spec).Status).To(Equal(metav1.ConditionTrue))
		})
		It("should accept a rule value containing the former terminator and a newline", func() {
			// Non-level/group values are escaped by the generator, so arbitrary
			// content is safe by construction. See policy.vrl.tmpl and its tests.
			spec := newSpec(auditv1.PolicyRule{Level: "Metadata", Namespaces: []string{"x'''y\nz"}})
			Expect(ValidateFilter(spec).Status).To(Equal(metav1.ConditionTrue))
		})
		It("should reject a rule level outside the audit enum", func() {
			// A non-enum level renders verbatim, so the None/Request/RequestResponse
			// post-processing silently never matches; reject it early instead.
			spec := newSpec(auditv1.PolicyRule{Level: `Meta"data'''x
injected`})
			condition := ValidateFilter(spec)
			Expect(condition.Status).To(Equal(metav1.ConditionFalse))
			Expect(condition.Message).To(ContainSubstring(`must be one of None, Metadata, Request, RequestResponse`))
		})
		It("should reject a malformed resource group name", func() {
			spec := newSpec(auditv1.PolicyRule{
				Level:     "Metadata",
				Resources: []auditv1.GroupResources{{Group: `apps" || true #`, Resources: []string{"deployments"}}},
			})
			condition := ValidateFilter(spec)
			Expect(condition.Status).To(Equal(metav1.ConditionFalse))
			Expect(condition.Message).To(ContainSubstring("must be a valid API group name"))
		})
		It("should reject group names Kubernetes audit policy does not allow", func() {
			// Names that are not DNS subdomains (uppercase, underscore,
			// overlong) can never match a real API group, so the rule would
			// be silently skipped; reject them early instead.
			for _, group := range []string{"Apps", "my_group", strings.Repeat("g", 254)} {
				spec := newSpec(auditv1.PolicyRule{
					Level:     "Metadata",
					Resources: []auditv1.GroupResources{{Group: group, Resources: []string{"deployments"}}},
				})
				condition := ValidateFilter(spec)
				Expect(condition.Status).To(Equal(metav1.ConditionFalse), "group %q", group)
				Expect(condition.Message).To(ContainSubstring("must be a valid API group name"))
			}
		})
		It("should accept a valid resource group name and the empty core group", func() {
			spec := newSpec(auditv1.PolicyRule{
				Level: "Metadata",
				Resources: []auditv1.GroupResources{
					{Group: "apps", Resources: []string{"deployments"}},
					{Resources: []string{"pods"}},
				},
			})
			Expect(ValidateFilter(spec).Status).To(Equal(metav1.ConditionTrue))
		})
		It("should cap the reported errors so the condition message stays within the CRD limit", func() {
			rules := make([]auditv1.PolicyRule, 0, maxKubeAPIAuditErrors+10)
			for i := 0; i < maxKubeAPIAuditErrors+10; i++ {
				rules = append(rules, auditv1.PolicyRule{Level: "Bogus"})
			}
			condition := ValidateFilter(newSpec(rules...))
			Expect(condition.Status).To(Equal(metav1.ConditionFalse))
			Expect(condition.Message).To(ContainSubstring("... and 10 more errors"))
			Expect(len(condition.Message)).To(BeNumerically("<", 32768))
		})
		It("should truncate long values quoted in the condition message", func() {
			spec := newSpec(auditv1.PolicyRule{Level: auditv1.Level(strings.Repeat("x", 200))})
			condition := ValidateFilter(spec)
			Expect(condition.Status).To(Equal(metav1.ConditionFalse))
			Expect(condition.Message).To(ContainSubstring("xxx..."))
			Expect(len(condition.Message)).To(BeNumerically("<", 200))
		})
		It("should truncate on a rune boundary so the message stays valid UTF-8", func() {
			// 100 three-byte runes: a cut at exactly 64 bytes lands inside the
			// 22nd rune, so truncation without the boundary walk-back would
			// produce invalid UTF-8. 21 whole runes (63 bytes) fit.
			value := strings.Repeat("日", 100)
			condition := ValidateFilter(newSpec(auditv1.PolicyRule{Level: auditv1.Level(value)}))
			Expect(condition.Status).To(Equal(metav1.ConditionFalse))
			Expect(condition.Message).To(ContainSubstring(strings.Repeat("日", 21) + "..."))
			Expect(utf8.ValidString(condition.Message)).To(BeTrue())
		})
	})

	Context("#OpenshiftLabels", func() {
		newSpec := func(labels map[string]string) obs.FilterSpec {
			return obs.FilterSpec{
				Name:            "my-labels",
				Type:            obs.FilterTypeOpenshiftLabels,
				OpenshiftLabels: labels,
			}
		}
		It("should accept benign labels", func() {
			spec := newSpec(map[string]string{"environment": "production"})
			Expect(ValidateFilter(spec).Status).To(Equal(metav1.ConditionTrue))
		})
		It("should accept a label key and value containing the former terminator", func() {
			spec := newSpec(map[string]string{"x'''y": "v'''w"})
			Expect(ValidateFilter(spec).Status).To(Equal(metav1.ConditionTrue))
		})
	})
})
