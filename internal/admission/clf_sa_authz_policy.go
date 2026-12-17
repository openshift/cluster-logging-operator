package admission

import (
	_ "embed"

	"github.com/openshift/cluster-logging-operator/internal/constants"
	internalruntime "github.com/openshift/cluster-logging-operator/internal/runtime"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
)

const (
	ClfSAAuthzPolicyName  = "clo-clf-serviceaccount-authz"
	ClfSAAuthzBindingName = "clo-clf-serviceaccount-authz-binding"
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
