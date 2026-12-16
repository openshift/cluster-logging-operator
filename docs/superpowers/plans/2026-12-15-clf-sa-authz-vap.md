# CLF ServiceAccount-Authorization VAP Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Cherry-pick the Pod/workload protected-SA ValidatingAdmissionPolicy (PR #3405) onto `release-6.2`, then add a third VAP bound to `ClusterLogForwarder` that closes CVE-2026-10609 natively via the CEL `authorizer` variable.

**Architecture:** Reuse the admission-policy machinery the cherry-pick brings in (`internal/admission` embed/decode pattern, `ReconcileProtectedSAPolicies` loop, startup runnable, `IsAdmissionPolicyAPIAvailable` gating) and add one more `{policy, binding}` pair to it. The new policy has no ConfigMap param — it calls `authorizer.check('use')` against the SA named in each CLF, live, on every `CREATE`/`UPDATE`.

**Tech Stack:** Go, controller-runtime, Kubernetes `ValidatingAdmissionPolicy` (CEL), Ginkgo/Gomega, envtest.

**Spec:** `docs/superpowers/specs/2026-12-15-clf-sa-authz-vap-design.md`

## Global Constraints

- Target branch: `release-6.2` (not `release-6.5` where the cherry-picked commit originated).
- Requires OCP 4.17+ / K8s 1.30+ (already accepted) — same floor the cherry-picked commit already requires.
- New policy authorization semantics must exactly match commit `1864c2a9851d`: group `""`, resource `serviceaccounts`, verb `use`, `name`/`namespace` from the CLF spec, checked against the real requester (`request.userInfo`).
- No ConfigMap/param for the new policy — must be a live, unconditional check (rejected alternative: gating on the `clo-protected-serviceaccounts` ConfigMap, which would miss first-use of a never-before-seen SA).
- Do not cherry-pick `1864c2a9851d` — deferred to a separate PR.
- Do not touch LOG-10804/CVE-2026-133354 remaining gaps (SCC grant, SA-token exfiltration path, DaemonSet resource tuning, `pods/exec` gap) — out of scope.
- Do not commit/push/open a PR as part of this plan. Stop after local verification (build, vet, relevant tests passing) — commit/push/PR are separate, approval-gated steps per the user's standing rule.

## Review Focus

- A CLF with no `spec.serviceAccount.name` set (if the CRD ever allows it, or during decode of older stored objects) must not panic the CEL expression or get an inscrutable deny — `has()`/empty-string guard must short-circuit to allow. Note: `ServiceAccount.Name` is a required, pattern-constrained field in the current CRD, so this is unreachable through a real apiserver today; it is validated at the decode/unit-test level (the guard clause is present in the expression), not via a live envtest create, and must stay that way rather than forcing an artificial envtest case against the real schema.
- An `UPDATE` to an existing CLF (not just `CREATE`) by a user who no longer has `use` rights on the already-set SA must still be denied — the policy's `matchConstraints.operations` must include `UPDATE`, not just `CREATE`.
- The operator's own reconciliation writes (e.g. status updates) must not be blocked by the new policy — confirm `matchConstraints` only matches the main resource, not `clusterlogforwarders/status`, so routine status patches aren't subject to this check against the operator's own identity (which may not independently have `use` rights on every SA it manages).
- The cherry-picked Pod/workload VAP's `ReconcileProtectedSAPolicies` loop must still successfully reconcile when a third `{policy, binding}` pair with a nil `ParamRef` is appended — the existing `if binding.Spec.ParamRef != nil` guard must not be accidentally tightened or removed when the new pair is added.
- envtest's embedded apiserver binary (`KUBEBUILDER_ASSETS`, pinned via `ENVTEST_K8S_VERSION` in the Makefile) must actually support the CEL `authorizer` variable — if the new envtest spec fails with an "undeclared reference to 'authorizer'" compile error from the CEL compiler, the fix is bumping `ENVTEST_K8S_VERSION`, not the policy.

---

## Task 1: Cherry-pick the Pod/workload protected-SA VAP onto release-6.2

**Files:**
- Modify: whatever `git cherry-pick` touches from commit `3cb28fa95d2306cb23e084d5f950fd8b808c04d3` (30 files — `internal/admission/*`, `internal/controller/protected_sa_*.go`, `internal/reconcile/admission.go`, `internal/reconcile/clusterlogforwarder/clusterlogforwarder.go`, `internal/runtime/rbac.go`, `internal/utils/serviceaccount*.go`, `internal/controller/kubebuilder_rbac.go`, `cmd/main.go`, `config/rbac/role.yaml`, `bundle/manifests/cluster-logging.clusterserviceversion.yaml`, `Makefile`, docs, `test/e2e/collection/admission/*`, `hack/test-protected-sa.sh`).

**Interfaces:**
- Produces (for Task 2/3 to build on): `internal/admission.ReconcileProtectedSAPolicies(ctx, k8sClient, operatorNS) error`, `internal/admission.ProtectedSAConfigMapName`, `internalruntime.Decode(string) runtime.Object`, `internalruntime.SetCommonLabels(obj, name, instance, component string)`, `internalreconcile.ValidatingAdmissionPolicy(ctx, client, *admissionregistrationv1.ValidatingAdmissionPolicy) error`, `internalreconcile.ValidatingAdmissionPolicyBinding(ctx, client, *admissionregistrationv1.ValidatingAdmissionPolicyBinding) error`, `internalreconcile.IsAdmissionPolicyAPIAvailable(client) bool`.

- [ ] **Step 1: Attempt the cherry-pick**

Run: `git cherry-pick 3cb28fa95d2306cb23e084d5f950fd8b808c04d3`
Expected: either it applies cleanly, or `git status` lists files `both modified`.

- [ ] **Step 2: Inspect and resolve each conflicted file against release-6.2's current content**

For each file `git status` lists as conflicted, read the conflict markers, read what the file currently does on `release-6.2` (e.g. `cmd/main.go` here registers only `LogFileMetricExporter`, `GrafanaDashboard`, and `observability.ClusterLogForwarder` controllers, with no TLS-profile controller or `internaltls` import to worry about), and resolve by inserting the incoming hunk's intent (new controller/runnable registration, new RBAC rule, new CSV webhook/role entries) at the equivalent point in release-6.2's existing structure — not by taking either side wholesale. In particular:
  - `cmd/main.go`: add the `internaladmission`/`internalcontroller`/`internalreconcile` imports, the `k8sClient := mgr.GetClient()` line (if not already redundant with existing code), and the `operatorNS := internaladmission.OperatorNamespace(); if internalreconcile.IsAdmissionPolicyAPIAvailable(k8sClient) { ... } else { ... }` block, placed immediately before the existing `//+kubebuilder:scaffold:builder` comment.
  - `config/rbac/role.yaml` / `internal/controller/kubebuilder_rbac.go`: add the `validatingadmissionpolicies`/`validatingadmissionpolicybindings` RBAC rule without discarding any rule already present on `release-6.2` that wasn't in the diff's base.
  - `bundle/manifests/cluster-logging.clusterserviceversion.yaml`: merge in only the fields the commit actually added (do not revert any release-6.2-specific CSV fields such as version/replaces that differ from release-6.5).
  - Resolve any other conflicted file the same way: incoming intent applied to current content.

- [ ] **Step 3: Mark resolutions and continue the cherry-pick**

Run: `git add <resolved files>` then `git cherry-pick --continue`
Expected: cherry-pick completes, producing one commit on `release-6.2`.

- [ ] **Step 4: Build and vet**

Run: `go build ./... && go vet ./...`
Expected: no errors. Fix any compile errors introduced by the conflict resolution (e.g. mismatched imports, renamed symbols between branches) before proceeding.

- [ ] **Step 5: Run the cherry-picked unit tests**

Run: `go test ./internal/admission/... ./internal/controller/... ./internal/reconcile/...`
Expected: PASS (the envtest-only specs in `internal/admission` skip themselves when `KUBEBUILDER_ASSETS` is unset).

- [ ] **Step 6: Run the cherry-picked envtest suite**

Run: `make test-admission-envtest`
Expected: PASS. If it fails to download/start envtest binaries in this environment, note the failure and proceed — do not treat it as a merge-conflict-resolution bug if the failure is purely about tool/network availability, but do not silently skip a real policy-logic failure.

- [ ] **Step 7: Commit**

(No separate commit needed — cherry-pick already created the commit in Step 3. If conflict resolution required amending beyond what `cherry-pick --continue` committed, create a follow-up commit here instead of amending.)

---

## Task 2: Add the CLF ServiceAccount-authorization VAP manifests

**Files:**
- Create: `internal/admission/clf-serviceaccount-authz.yaml`
- Create: `internal/admission/clf-serviceaccount-authz-binding.yaml`
- Test: `internal/admission/clf_sa_authz_policy_test.go`

**Interfaces:**
- Consumes: `internalruntime.Decode(string) runtime.Object` (from Task 1), `admissionregistrationv1.ValidatingAdmissionPolicy`/`ValidatingAdmissionPolicyBinding` types.
- Produces: the two YAML manifests, to be embedded by Task 3 as `clfSAAuthzPolicyYAML` / `clfSAAuthzBindingYAML`.

- [ ] **Step 1: Write the policy manifest**

`internal/admission/clf-serviceaccount-authz.yaml`:
```yaml
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingAdmissionPolicy
metadata:
  name: clo-clf-serviceaccount-authz
spec:
  failurePolicy: Fail
  matchConstraints:
    resourceRules:
      - apiGroups: ["observability.openshift.io"]
        apiVersions: ["v1"]
        operations: ["CREATE", "UPDATE"]
        resources: ["clusterlogforwarders"]
  variables:
    - name: saName
      expression: "has(object.spec.serviceAccount) && has(object.spec.serviceAccount.name) ? object.spec.serviceAccount.name : ''"
  validations:
    - expression: >-
        variables.saName == '' ||
        authorizer.group('').resource('serviceaccounts').namespace(request.namespace).name(variables.saName).check('use').allowed()
      messageExpression: >-
        'user "' + request.userInfo.username + '" is not authorized to use serviceaccount "' +
        request.namespace + '/' + variables.saName + '"'
      reason: Forbidden
```

- [ ] **Step 2: Write the binding manifest**

`internal/admission/clf-serviceaccount-authz-binding.yaml`:
```yaml
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingAdmissionPolicyBinding
metadata:
  name: clo-clf-serviceaccount-authz-binding
spec:
  policyName: clo-clf-serviceaccount-authz
  validationActions: [Deny]
  matchResources: {}
```

- [ ] **Step 3: Write a failing decode test**

```go
package admission

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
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

	It("decodes the binding pointing at the policy with Deny action and no paramRef", func() {
		Expect(clfSAAuthzBinding.Name).To(Equal("clo-clf-serviceaccount-authz-binding"))
		Expect(clfSAAuthzBinding.Spec.PolicyName).To(Equal("clo-clf-serviceaccount-authz"))
		Expect(clfSAAuthzBinding.Spec.ValidationActions).To(ConsistOf(admissionregistrationv1.Deny))
		Expect(clfSAAuthzBinding.Spec.ParamRef).To(BeNil())
	})
})
```

- [ ] **Step 4: Run test to verify it fails**

Run: `go test ./internal/admission/... -run TestAdmission -v`
Expected: FAIL — `clfSAAuthzPolicy`/`clfSAAuthzBinding` undefined (Task 3 not done yet).

- [ ] **Step 5: Commit**

```bash
git add internal/admission/clf-serviceaccount-authz.yaml internal/admission/clf-serviceaccount-authz-binding.yaml internal/admission/clf_sa_authz_policy_test.go
git commit -m "feat(admission): add CLF ServiceAccount-authorization VAP manifests"
```

---

## Task 3: Embed, decode, and wire the new VAP into reconciliation

**Files:**
- Create: `internal/admission/clf_sa_authz_policy.go`
- Modify: `internal/admission/protected_sa_policy.go` (the `ReconcileProtectedSAPolicies` function's `for _, p := range []struct{...}{...}` loop)

**Interfaces:**
- Consumes: `internalruntime.Decode(string) runtime.Object`, `internalruntime.SetCommonLabels(obj, name, instance, component string)`, `constants.ClusterLogging`, `ProtectedSAConfigMapName` (label-grouping constant reused, not a functional dependency), the embedded YAML from Task 2.
- Produces: package-level vars `clfSAAuthzPolicy *admissionregistrationv1.ValidatingAdmissionPolicy`, `clfSAAuthzBinding *admissionregistrationv1.ValidatingAdmissionPolicyBinding`, and constants `ClfSAAuthzPolicyName = "clo-clf-serviceaccount-authz"`, `ClfSAAuthzBindingName = "clo-clf-serviceaccount-authz-binding"` — used by Task 2's test and Task 4/5's tests.

- [ ] **Step 1: Write `internal/admission/clf_sa_authz_policy.go`**

```go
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
```

- [ ] **Step 2: Add the new pair to `ReconcileProtectedSAPolicies`'s loop in `internal/admission/protected_sa_policy.go`**

Append `{clfSAAuthzPolicy, clfSAAuthzBinding}` as a third entry in the existing `[]struct{ policy *admissionregistrationv1.ValidatingAdmissionPolicy; binding *admissionregistrationv1.ValidatingAdmissionPolicyBinding }{...}` slice literal. No other change to the loop body — the existing `if binding.Spec.ParamRef != nil` guard already handles this binding's nil `ParamRef` correctly.

- [ ] **Step 3: Run the Task 2 decode test to verify it now passes**

Run: `go test ./internal/admission/... -run TestAdmission -v`
Expected: PASS.

- [ ] **Step 4: Write a failing reconciliation test** in `internal/admission/protected_sa_policy_test.go` (extend the existing `Describe` block or add a new `It`):

```go
It("also reconciles the CLF ServiceAccount-authorization policy", func() {
	fakeClient = newClient()
	Expect(ReconcileProtectedSAPolicies(ctx, fakeClient, operatorNS)).To(Succeed())

	policy := &admissionregistrationv1.ValidatingAdmissionPolicy{}
	Expect(fakeClient.Get(ctx, client.ObjectKey{Name: ClfSAAuthzPolicyName}, policy)).To(Succeed())

	binding := &admissionregistrationv1.ValidatingAdmissionPolicyBinding{}
	Expect(fakeClient.Get(ctx, client.ObjectKey{Name: ClfSAAuthzBindingName}, binding)).To(Succeed())
	Expect(binding.Spec.ParamRef).To(BeNil())
})
```

- [ ] **Step 5: Run it to verify it passes** (it should already pass given Step 2's change — this step confirms the wiring, not new production code)

Run: `go test ./internal/admission/... -run TestAdmission -v`
Expected: PASS.

- [ ] **Step 6: Run `go build ./... && go vet ./...`**

Expected: no errors.

- [ ] **Step 7: Commit**

```bash
git add internal/admission/clf_sa_authz_policy.go internal/admission/protected_sa_policy.go internal/admission/protected_sa_policy_test.go
git commit -m "feat(admission): wire CLF ServiceAccount-authorization VAP into reconciliation"
```

---

## Task 4: envtest coverage against a real kube-apiserver

**Files:**
- Create: `internal/admission/clf_sa_authz_envtest_test.go`

**Interfaces:**
- Consumes: `clientAsUser(cfg, scheme, username) client.Client`, `internalruntime.NewClusterRole`, `internalruntime.NewPolicyRules`, `internalruntime.NewPolicyRule`, `internalruntime.NewClusterRoleBinding`, `internalruntime.NewClusterRoleRef`, all already defined in `internal/admission/protected_sa_envtest_test.go` from Task 1's cherry-pick — reuse them, do not redefine.
- Produces: nothing consumed elsewhere; this is a leaf test file.

- [ ] **Step 1: Write the envtest spec**

The `ClusterLogForwarder` CRD (unlike `Pod`/`Deployment` used by the existing envtest file) is not a built-in type, so `envtest.Environment` must load it via `CRDDirectoryPaths`, and every test CLF must be schema-valid: `spec.outputs` and `spec.pipelines` are both required (`+kubebuilder:validation:Required`), so `newTestCLF` builds a minimal-but-valid HTTP output + one pipeline, not just a bare `ServiceAccount`.

```go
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
		Expect(restricted.Update(ctx, clf)).To(HaveOccurred())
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
```

If the real CRD's schema (including any `x-kubernetes-validations` CEL rules on `Outputs`/`Pipelines`) rejects this fixture for a reason unrelated to ServiceAccount authorization, adjust the fixture's output/pipeline fields until it passes schema validation on an otherwise-authorized SA — do not weaken the `clf-serviceaccount-authz` policy's own CEL expression to work around a fixture problem.

- [ ] **Step 2: Run it**

Run: `KUBEBUILDER_ASSETS="$(go run sigs.k8s.io/controller-runtime/tools/setup-envtest@release-0.23 use 1.31.0 -p path)" go test -count=1 -run TestAdmission ./internal/admission/... -v`
Expected: PASS. If it fails with a CEL compile error mentioning `authorizer`, bump `ENVTEST_K8S_VERSION` in the Makefile and retry (see Review Focus). If it fails with a CRD schema validation error on the test fixture, fix the fixture per the note in Step 1, not the policy.

- [ ] **Step 3: Fix any failures, then re-run to confirm PASS**

- [ ] **Step 4: Run `make test-admission-envtest`** (covers this file plus the Task 1 cherry-picked envtest suite together)

Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/admission/clf_sa_authz_envtest_test.go
git commit -m "test(admission): envtest coverage for CLF ServiceAccount-authorization VAP"
```

---

## Task 5: e2e test against a live cluster

**Files:**
- Create: `test/e2e/collection/admission/clf_sa_authz_test.go`

**Interfaces:**
- Consumes: the `test/e2e/collection/admission` suite's existing `suite_test.go` (added by Task 1's cherry-pick) and the `framework.E2ETestFramework` / `BuildAuthorizationFor` helpers already used in `test/e2e/collection/sa_authorization/sa_authorization_test.go` (commit `1864c2a9851d`, not cherry-picked, but safe to read as a reference for the helper API).
- Produces: nothing consumed elsewhere.

- [ ] **Step 1: Write the e2e test**, mirroring the two scenarios from `1864c2a9851d`'s `test/e2e/collection/sa_authorization/sa_authorization_test.go` (reject without `use` permission, allow with it), adapted to this package's existing namespace/framework setup in `test/e2e/collection/admission/suite_test.go` and `protected_sa_test.go` (added by Task 1), asserting the VAP's `messageExpression` text (`not authorized to use serviceaccount`) instead of the webhook's error text.

- [ ] **Step 2: Run it** (requires a live cluster with VAP support — document in the test's header comment that it is skipped/not run in this plan's local verification; do not attempt to run it against a real OpenShift cluster as part of this plan)

- [ ] **Step 3: Commit**

```bash
git add test/e2e/collection/admission/clf_sa_authz_test.go
git commit -m "test(e2e): add CLF ServiceAccount-authorization VAP enforcement test"
```

---

## Task 6: Final local verification

**Files:** none (verification only).

- [ ] **Step 1: Full build**

Run: `go build ./...`
Expected: no errors.

- [ ] **Step 2: Full vet**

Run: `go vet ./...`
Expected: no errors.

- [ ] **Step 3: Full unit test suite**

Run: `make test-unit`
Expected: PASS.

- [ ] **Step 4: Admission envtest suite**

Run: `make test-admission-envtest`
Expected: PASS.

- [ ] **Step 5: Confirm no commit/push/PR has been made beyond the local commits created in Tasks 1–5**

Run: `git status` and `git log --oneline release-6.2..HEAD` (or equivalent) to show the local commits only.
Expected: changes exist only as local commits on `release-6.2`; nothing pushed, no PR opened. Stop here and report back — pushing/opening a PR requires separate, explicit approval.
