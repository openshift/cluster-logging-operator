package admission

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var _ = Describe("CLF ServiceAccount authorization VAP manifests", func() {
	It("decodes the policy with the expected match constraints and failure policy", func() {
		Expect(clfSAAuthzPolicy.Name).To(Equal("clo-clf-serviceaccount-authz"))
		Expect(*clfSAAuthzPolicy.Spec.FailurePolicy).To(Equal(admissionregistrationv1.Fail))
		rules := clfSAAuthzPolicy.Spec.MatchConstraints.ResourceRules
		Expect(rules).To(HaveLen(1))
		Expect(rules[0].APIGroups).To(ConsistOf("observability.openshift.io"))
		Expect(rules[0].Resources).To(ConsistOf("clusterlogforwarders"))
		Expect(rules[0].Operations).To(ConsistOf(admissionregistrationv1.OperationType("CREATE"), admissionregistrationv1.OperationType("UPDATE")))
	})

	It("guards the authorizer check against an empty/unset ServiceAccount name", func() {
		Expect(clfSAAuthzPolicy.Spec.Variables).To(HaveLen(1))
		Expect(clfSAAuthzPolicy.Spec.Variables[0].Name).To(Equal("saName"))
		Expect(clfSAAuthzPolicy.Spec.Variables[0].Expression).To(ContainSubstring("has(object.spec.serviceAccount)"))

		Expect(clfSAAuthzPolicy.Spec.Validations).To(HaveLen(1))
		validation := clfSAAuthzPolicy.Spec.Validations[0]
		Expect(validation.Expression).To(ContainSubstring("variables.saName == ''"))
		Expect(validation.Expression).To(ContainSubstring(
			"authorizer.group('').resource('serviceaccounts').namespace(request.namespace).name(variables.saName).check('use').allowed()"))
		Expect(*validation.Reason).To(Equal(metav1.StatusReasonForbidden))
		Expect(validation.MessageExpression).To(ContainSubstring("request.userInfo.username"))
		Expect(validation.MessageExpression).To(ContainSubstring("request.namespace"))
		Expect(validation.MessageExpression).To(ContainSubstring("variables.saName"))
	})

	It("decodes the binding pointing at the policy with Deny action and no paramRef", func() {
		Expect(clfSAAuthzBinding.Name).To(Equal("clo-clf-serviceaccount-authz-binding"))
		Expect(clfSAAuthzBinding.Spec.PolicyName).To(Equal("clo-clf-serviceaccount-authz"))
		Expect(clfSAAuthzBinding.Spec.ValidationActions).To(ConsistOf(admissionregistrationv1.Deny))
		Expect(clfSAAuthzBinding.Spec.ParamRef).To(BeNil())
	})
})
