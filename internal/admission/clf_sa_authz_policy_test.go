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
		Expect(clfSAAuthzPolicy.Spec.ParamKind).To(BeNil())
		rules := clfSAAuthzPolicy.Spec.MatchConstraints.ResourceRules
		Expect(rules).To(HaveLen(1))
		Expect(rules[0].APIGroups).To(ConsistOf("observability.openshift.io"))
		Expect(rules[0].Resources).To(ConsistOf("clusterlogforwarders"))
		Expect(rules[0].Operations).To(ConsistOf(admissionregistrationv1.OperationType("CREATE"), admissionregistrationv1.OperationType("UPDATE")))
	})

	It("guards the authorizer check against an empty/unset ServiceAccount name, exempting the operator and the garbage collector", func() {
		Expect(clfSAAuthzPolicy.Spec.Variables).To(HaveLen(2))
		Expect(clfSAAuthzPolicy.Spec.Variables[0].Name).To(Equal("saName"))
		Expect(clfSAAuthzPolicy.Spec.Variables[0].Expression).To(ContainSubstring("has(object.spec.serviceAccount)"))
		Expect(clfSAAuthzPolicy.Spec.Variables[1].Name).To(Equal("operatorUser"))

		Expect(clfSAAuthzPolicy.Spec.Validations).To(HaveLen(1))
		validation := clfSAAuthzPolicy.Spec.Validations[0]
		Expect(validation.Expression).To(ContainSubstring("variables.saName == ''"))
		Expect(validation.Expression).To(ContainSubstring("request.userInfo.username == variables.operatorUser"))
		Expect(validation.Expression).To(ContainSubstring(
			"request.userInfo.username == 'system:serviceaccount:kube-system:generic-garbage-collector'"))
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

	It("bakes the operator's identity into the exemption variable as a CEL literal, not a param lookup", func() {
		const operatorNS = "some-operator-ns"
		policy := clfSAAuthzPolicyFor(operatorNS)

		var operatorVar *admissionregistrationv1.Variable
		for i := range policy.Spec.Variables {
			if policy.Spec.Variables[i].Name == "operatorUser" {
				operatorVar = &policy.Spec.Variables[i]
			}
		}
		Expect(operatorVar).ToNot(BeNil())
		Expect(operatorVar.Expression).To(Equal(`"system:serviceaccount:some-operator-ns:cluster-logging-operator"`))
		Expect(operatorVar.Expression).ToNot(ContainSubstring("params"))

		// The shared package-level policy (used for decode/shape tests) must
		// not be mutated by this call.
		for _, v := range clfSAAuthzPolicy.Spec.Variables {
			if v.Name == "operatorUser" {
				Expect(v.Expression).To(Equal("''"))
			}
		}
	})
})
