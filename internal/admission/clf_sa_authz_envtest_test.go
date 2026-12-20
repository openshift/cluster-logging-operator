package admission

import (
	"context"
	"os"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	obsv1 "github.com/openshift/cluster-logging-operator/api/observability/v1"
	internalruntime "github.com/openshift/cluster-logging-operator/internal/runtime"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	apiruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

var _ = Describe("CLF ServiceAccount authorization VAP enforcement (envtest)", Ordered, func() {
	const (
		ns             = "clf-sa-authz-ns"
		targetSA       = "privileged-sa"
		restrictedUser = "system:serviceaccount:clf-sa-authz-ns:restricted-user"
	)

	var (
		testEnv     *envtest.Environment
		cfg         *rest.Config
		scheme      *apiruntime.Scheme
		adminClient client.Client
		restricted  client.Client
		ctx         context.Context
	)

	BeforeAll(func() {
		if os.Getenv("KUBEBUILDER_ASSETS") == "" {
			Skip("KUBEBUILDER_ASSETS not set; run via `make test-admission-envtest`")
		}
		ctx = context.Background()

		scheme = apiruntime.NewScheme()
		Expect(obsv1.AddToScheme(scheme)).To(Succeed())
		Expect(admissionregistrationv1.AddToScheme(scheme)).To(Succeed())
		Expect(corev1.AddToScheme(scheme)).To(Succeed())
		Expect(rbacv1.AddToScheme(scheme)).To(Succeed())

		testEnv = &envtest.Environment{
			Scheme:                   scheme,
			ControlPlaneStartTimeout: time.Minute,
			CRDDirectoryPaths:        []string{"../../config/crd/bases"},
			ErrorIfCRDPathMissing:    true,
		}
		var err error
		cfg, err = testEnv.Start()
		Expect(err).ToNot(HaveOccurred())

		adminClient, err = client.New(cfg, client.Options{Scheme: scheme})
		Expect(err).ToNot(HaveOccurred())
		restricted = clientAsUser(cfg, scheme, restrictedUser)

		Expect(adminClient.Create(ctx, internalruntime.NewNamespace(ns))).To(Succeed())

		grantCLFRBAC(ctx, adminClient, restrictedUser)

		Expect(adminClient.Create(ctx, clfSAAuthzPolicy.DeepCopy())).To(Succeed())
		Expect(adminClient.Create(ctx, clfSAAuthzBinding.DeepCopy())).To(Succeed())

		Eventually(func(g Gomega) {
			err := restricted.Create(ctx, newTestCLF(ns, "canary", targetSA))
			g.Expect(err).To(HaveOccurred())
			g.Expect(err.Error()).To(ContainSubstring("not authorized to use serviceaccount"))
		}, 90*time.Second, time.Second).Should(Succeed(), "CLF SA-authorization policy never became active")
	})

	AfterAll(func() {
		if testEnv != nil {
			Expect(testEnv.Stop()).To(Succeed())
		}
	})

	It("denies a CLF naming an SA the creator cannot use", func() {
		err := restricted.Create(ctx, newTestCLF(ns, "deny-create", targetSA))
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("not authorized to use serviceaccount"))
	})

	It("allows a CLF naming an SA the creator can use", func() {
		grantSAUseRBAC(ctx, adminClient, restrictedUser, targetSA)
		Expect(restricted.Create(ctx, newTestCLF(ns, "allow-create", targetSA))).To(Succeed())
	})

	It("denies an update that switches to an unauthorized SA", func() {
		clf := newTestCLF(ns, "deny-update", targetSA) // targetSA already authorized on restrictedUser from the previous spec
		Expect(adminClient.Create(ctx, clf)).To(Succeed())
		clf.Spec.ServiceAccount.Name = "unauthorized-sa"
		err := restricted.Update(ctx, clf)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("not authorized to use serviceaccount"))
	})
})

func grantCLFRBAC(ctx context.Context, c client.Client, user string) {
	role := internalruntime.NewClusterRole("clf-creator",
		internalruntime.NewPolicyRules(
			internalruntime.NewPolicyRule(
				[]string{"observability.openshift.io"},
				[]string{"clusterlogforwarders"},
				nil,
				[]string{"create", "update", "get", "list"},
			),
		)...,
	)
	Expect(c.Create(ctx, role)).To(Succeed())
	crb := internalruntime.NewClusterRoleBinding("clf-creator-binding",
		internalruntime.NewClusterRoleRef(role.Name),
		rbacSubjectForUser(user),
	)
	Expect(c.Create(ctx, crb)).To(Succeed())
}

func grantSAUseRBAC(ctx context.Context, c client.Client, user, saName string) {
	role := internalruntime.NewClusterRole("sa-user-"+saName,
		internalruntime.NewPolicyRules(
			internalruntime.NewPolicyRule(
				[]string{""},
				[]string{"serviceaccounts"},
				[]string{saName},
				[]string{"use"},
			),
		)...,
	)
	Expect(c.Create(ctx, role)).To(Succeed())
	crb := internalruntime.NewClusterRoleBinding("sa-user-"+saName+"-binding",
		internalruntime.NewClusterRoleRef(role.Name),
		rbacSubjectForUser(user),
	)
	Expect(c.Create(ctx, crb)).To(Succeed())
}

func rbacSubjectForUser(user string) rbacv1.Subject {
	return rbacv1.Subject{APIGroup: rbacv1.GroupName, Kind: "User", Name: user}
}

func newTestCLF(namespace, name, sa string) *obsv1.ClusterLogForwarder {
	return &obsv1.ClusterLogForwarder{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec: obsv1.ClusterLogForwarderSpec{
			ServiceAccount: obsv1.ServiceAccount{Name: sa},
			Outputs: []obsv1.OutputSpec{{
				Name: "out",
				Type: obsv1.OutputTypeHTTP,
				HTTP: &obsv1.HTTP{URLSpec: obsv1.URLSpec{URL: "https://example.com"}},
			}},
			Pipelines: []obsv1.PipelineSpec{{
				Name:       "pipe",
				InputRefs:  []string{"application"},
				OutputRefs: []string{"out"},
			}},
		},
	}
}
