package auth_test

import (
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	auth "github.com/openshift/cluster-logging-operator/internal/auth"
	"github.com/openshift/cluster-logging-operator/internal/constants"
	"github.com/openshift/cluster-logging-operator/test"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

var _ = Describe("NewMetaDataReaderClusterRoleBinding", func() {
	It("should stub a well-formed clusterrolebinding", func() {
		expectedName := auth.MetaDataReaderClusterRoleBindingName(constants.OpenshiftNS, "logcollector")
		Expect(test.YAMLString(auth.NewMetaDataReaderClusterRoleBinding(constants.OpenshiftNS, "logcollector"))).To(MatchYAML(
			fmt.Sprintf(`apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: %s
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: metadata-reader
subjects:
- kind: ServiceAccount
  name: logcollector
  namespace: openshift-logging
`, expectedName)))
	})

	It("should not have owner references", func() {
		crb := auth.NewMetaDataReaderClusterRoleBinding(constants.OpenshiftNS, "logcollector")
		Expect(crb.OwnerReferences).To(BeEmpty())
	})
})

var _ = Describe("MetaDataReaderClusterRoleBindingName", func() {
	It("should be deterministic for the same identity", func() {
		Expect(auth.MetaDataReaderClusterRoleBindingName(constants.OpenshiftNS, "logcollector")).
			To(Equal(auth.MetaDataReaderClusterRoleBindingName(constants.OpenshiftNS, "logcollector")))
	})

	It("should not collide across namespace/service-account pairs that share a string form", func() {
		// namespace "foo" with account "bar-baz" and namespace "foo-bar" with account "baz"
		// both read as metadata-reader-foo-bar-baz under the old naming
		Expect(auth.MetaDataReaderClusterRoleBindingName("foo", "bar-baz")).
			ToNot(Equal(auth.MetaDataReaderClusterRoleBindingName("foo-bar", "baz")))
	})

	It("should respect the 253-character object name limit for worst-case identities", func() {
		name := auth.MetaDataReaderClusterRoleBindingName(strings.Repeat("a", 63), strings.Repeat("b", 253))
		Expect(len(name)).To(BeNumerically("<=", 253))
		Expect(validation.IsDNS1123Subdomain(name)).To(BeEmpty())
	})

	It("should keep distinct identities distinct after truncation", func() {
		longSA := strings.Repeat("c", 253)
		Expect(auth.MetaDataReaderClusterRoleBindingName("ns", longSA)).
			ToNot(Equal(auth.MetaDataReaderClusterRoleBindingName("ns", longSA[:250]+"xyz")))
	})
})

var _ = Describe("ServiceAccount SCC Role & RoleBinding", func() {
	It("should stub a well-formed role", func() {
		Expect(test.YAMLString(auth.NewServiceAccountSCCRole(constants.OpenshiftNS, "my-clf", "my-sa", metav1.OwnerReference{}))).To(MatchYAML(
			`apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: my-clf-my-sa-scc
  namespace: openshift-logging
rules:
- apiGroups:
    - security.openshift.io
  resourceNames:
    - logging-scc
  resources:
    - securitycontextconstraints
  verbs:
    - use
`))
	})

	It("should stub a well-formed roleBinding", func() {
		Expect(test.YAMLString(auth.NewServiceAccountSCCRoleBinding(constants.OpenshiftNS, "my-clf", "my-sa", metav1.OwnerReference{}))).To(MatchYAML(
			`apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: my-clf-scc
  namespace: openshift-logging
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: my-clf-my-sa-scc
subjects:
  - kind: ServiceAccount
    name: my-sa
    namespace: openshift-logging
`))
	})

})
