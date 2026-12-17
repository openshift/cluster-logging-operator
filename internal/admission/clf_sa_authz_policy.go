package admission

import (
	_ "embed"
	"strconv"

	"github.com/openshift/cluster-logging-operator/internal/constants"
	internalruntime "github.com/openshift/cluster-logging-operator/internal/runtime"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
)

const (
	ClfSAAuthzPolicyName  = "clo-clf-serviceaccount-authz"
	ClfSAAuthzBindingName = "clo-clf-serviceaccount-authz-binding"

	// clfSAAuthzOperatorUserVariable is the name of the policy's CEL variable
	// that clfSAAuthzPolicyFor overwrites with a literal, so the operator
	// exemption never depends on a ConfigMap param being present.
	clfSAAuthzOperatorUserVariable = "operatorUser"
)

var (
	//go:embed clf-serviceaccount-authz.yaml
	clfSAAuthzPolicyYAML string
	//go:embed clf-serviceaccount-authz-binding.yaml
	clfSAAuthzBindingYAML string

	clfSAAuthzPolicy  *admissionregistrationv1.ValidatingAdmissionPolicy
	clfSAAuthzBinding *admissionregistrationv1.ValidatingAdmissionPolicyBinding
)

func init() {
	clfSAAuthzPolicy = internalruntime.Decode(clfSAAuthzPolicyYAML).(*admissionregistrationv1.ValidatingAdmissionPolicy)
	clfSAAuthzBinding = internalruntime.Decode(clfSAAuthzBindingYAML).(*admissionregistrationv1.ValidatingAdmissionPolicyBinding)

	for _, obj := range []internalruntime.Object{clfSAAuthzPolicy, clfSAAuthzBinding} {
		internalruntime.SetCommonLabels(obj, constants.ClusterLogging, ClfSAAuthzPolicyName, "admission")
	}
}

// clfSAAuthzPolicyFor returns a copy of clfSAAuthzPolicy with the operator
// exemption variable's expression replaced by a CEL string literal matching
// the operator's own ServiceAccount identity for operatorNS. Baking the
// identity in as a literal (rather than reading it from a ConfigMap param at
// admission time) means the exemption can never be bypassed or broken by a
// missing/unsynced param object.
func clfSAAuthzPolicyFor(operatorNS string) *admissionregistrationv1.ValidatingAdmissionPolicy {
	policy := clfSAAuthzPolicy.DeepCopy()
	literal := strconv.Quote(operatorServiceAccountUser(operatorNS))
	for i, v := range policy.Spec.Variables {
		if v.Name == clfSAAuthzOperatorUserVariable {
			policy.Spec.Variables[i].Expression = literal
		}
	}
	return policy
}
