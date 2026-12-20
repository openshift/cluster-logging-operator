// This test requires a live OpenShift cluster with the VAP API available
// (OCP 4.17+) and the operator running with this VAP reconciled; it is not
// run as part of local build/unit/envtest verification — see
// docs/design/test-clf-serviceaccount-authz.md for how to run it and for a
// manual, scripted equivalent (hack/test-clf-sa-authz.sh).
package admission

import (
	"fmt"
	"os/exec"
	"strings"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	internaladmission "github.com/openshift/cluster-logging-operator/internal/admission"
	framework "github.com/openshift/cluster-logging-operator/test/framework/e2e"
)

// This test validates CVE-2026-10609 fix via the clo-clf-serviceaccount-authz
// ValidatingAdmissionPolicy (the VAP-native alternative to the webhook fix at
// commit 1864c2a9851d, exercising the same two scenarios against the VAP's
// messageExpression text instead of the webhook's SubjectAccessReview error).
var _ = Describe("[collection] CLF ServiceAccount authorization admission", func() {

	const (
		clfName  = "clf-sa-authz-test"
		targetSA = "privileged-sa"
	)

	var (
		e2e      *framework.E2ETestFramework
		deployNS string
		user     string
	)

	BeforeEach(func() {
		e2e = framework.NewE2ETestFramework()
		deployNS = e2e.Test.NS.Name
		user = fmt.Sprintf("system:serviceaccount:%s:restricted-user", deployNS)

		checkClfSAAuthzVAPInstalled()

		for _, sa := range []string{targetSA, "restricted-user"} {
			_, err := e2e.BuildAuthorizationFor(deployNS, sa).Create()
			Expect(err).ToNot(HaveOccurred(), "create ServiceAccount %s", sa)
		}

		grantCLFEditor(deployNS)
	})

	AfterEach(func() {
		if e2e != nil {
			e2e.Cleanup()
		}
	})

	It("denies CLF creation when the creator cannot 'use' the referenced ServiceAccount", func() {
		out, err := ocCreateAs(deployNS, user, clfYAML(deployNS, clfName, targetSA))
		Expect(err).To(HaveOccurred(), "expected CLF creation to be denied, got: %s", out)
		Expect(out).To(ContainSubstring("not authorized to use serviceaccount"))
	})

	It("allows CLF creation once the creator has 'use' permission on the ServiceAccount", func() {
		grantSAUsage(deployNS, "restricted-user", targetSA)

		out, err := ocCreateAs(deployNS, user, clfYAML(deployNS, clfName, targetSA))
		Expect(err).ToNot(HaveOccurred(), "expected CLF creation to succeed, got: %s", out)
	})
})

func checkClfSAAuthzVAPInstalled() {
	for _, resource := range []string{
		"validatingadmissionpolicy/" + internaladmission.ClfSAAuthzPolicyName,
		"validatingadmissionpolicybinding/" + internaladmission.ClfSAAuthzBindingName,
	} {
		out, err := exec.Command("oc", "get", resource).CombinedOutput()
		Expect(err).ToNot(HaveOccurred(), "expected %s to exist (operator must reconcile VAP): %s", resource, out)
	}
}

func grantCLFEditor(namespace string) {
	out, err := exec.Command("oc", "create", "role", "clf-editor",
		"--verb=create,update,get,list,watch,delete",
		"--resource=clusterlogforwarders.observability.openshift.io",
		"-n", namespace).CombinedOutput()
	if err != nil {
		Fail(fmt.Sprintf("create clf-editor role: %s %v", out, err))
	}

	out, err = exec.Command("oc", "create", "rolebinding", "restricted-user-clf-editor",
		"--role=clf-editor",
		"--serviceaccount="+namespace+":restricted-user",
		"-n", namespace).CombinedOutput()
	if err != nil {
		Fail(fmt.Sprintf("create clf-editor rolebinding: %s %v", out, err))
	}
}

func grantSAUsage(namespace, userName, saName string) {
	// 'use' is not a standard Kubernetes verb, so 'oc create role' rejects it;
	// create the Role via YAML instead.
	roleYaml := fmt.Sprintf(`apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: sa-user
  namespace: %s
rules:
- apiGroups: [""]
  resources: ["serviceaccounts"]
  resourceNames: ["%s"]
  verbs: ["use"]`, namespace, saName)

	cmd := exec.Command("oc", "create", "-f", "-")
	cmd.Stdin = strings.NewReader(roleYaml)
	out, err := cmd.CombinedOutput()
	if err != nil {
		Fail(fmt.Sprintf("create sa-user role: %s %v", out, err))
	}

	out, err = exec.Command("oc", "create", "rolebinding", "restricted-user-sa-user",
		"--role=sa-user",
		"--serviceaccount="+namespace+":"+userName,
		"-n", namespace).CombinedOutput()
	if err != nil {
		Fail(fmt.Sprintf("create sa-user rolebinding: %s %v", out, err))
	}
}

func clfYAML(namespace, name, sa string) string {
	return fmt.Sprintf(`
apiVersion: observability.openshift.io/v1
kind: ClusterLogForwarder
metadata:
  name: %s
  namespace: %s
spec:
  serviceAccount:
    name: %s
  outputs:
  - name: test-output
    type: lokiStack
    lokiStack:
      target:
        name: lokistack
        namespace: openshift-logging
      authentication:
        token:
          from: serviceAccount
  pipelines:
  - name: test-pipe
    inputRefs:
    - application
    outputRefs:
    - test-output
`, name, namespace, sa)
}
