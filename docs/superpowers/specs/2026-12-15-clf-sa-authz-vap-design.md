# Design: Cherry-pick protected-SA VAP + add CLF-level SA-authorization VAP

## Intent

Close CVE-2026-10609 (GHSA-9xm2-gw56-wj7m) on `release-6.2` using a VAP-native
mechanism, per the security team's stated preference for ValidatingAdmissionPolicy
over admission webhooks. Build on the already-reviewed Pod/workload protected-SA
VAP work (PR #3405) by cherry-picking it, then add the piece that actually closes
the CVE: a CEL `authorizer`-based check on `ClusterLogForwarder` itself.

## Background

- CVE-2026-10609: a user who can create a `ClusterLogForwarder` can name any
  existing `ServiceAccount` in `spec.serviceAccount.name`. Without a check, the
  operator creates collector infrastructure using that SA and forwards its
  token-bearing capability, regardless of whether the CLF author is actually
  authorized to `use` that SA.
- Commit `1864c2a9851d` (reviewed, not part of this change) fixes this with a
  `ValidatingAdmissionWebhook` that runs a `SubjectAccessReview` for
  `request.userInfo` against `{group: "", resource: "serviceaccounts", verb:
  "use", name: <spec'd SA>, namespace: <clf namespace>}` on CLF `CREATE`/`UPDATE`.
- Commit `3cb28fa95d2306cb23e084d5f950fd8b808c04d3` (PR #3405) adds two
  `ValidatingAdmissionPolicy`/binding pairs that protect SAs from being reused by
  directly-forged `Pod`/`Deployment`/etc. resources, trust-anchored on
  `request.userInfo` of the *workload* creator (operator SA or built-in
  kube-system controllers). This does **not** close CVE-2026-10609: the
  CLF-author's identity is never checked — only "was this Pod created by a
  trusted identity," which the operator itself always satisfies regardless of
  whether the CLF author had rights to the named SA.

## Goals

1. Cherry-pick `3cb28fa95d2306cb23e084d5f950fd8b808c04d3` onto `release-6.2`,
   resolving conflicts against this branch's actual tree.
2. Add a third `ValidatingAdmissionPolicy` + binding, bound to
   `ClusterLogForwarder` (`observability.openshift.io/v1`) `CREATE`/`UPDATE`,
   using the CEL `authorizer` variable to perform the same check as
   `1864c2a9851d`, natively, with no webhook.

## Non-goals / anti-goals

- Cherry-picking `1864c2a9851d` itself — deferred to a separate, later PR.
- Closing the remaining gaps in LOG-10804/CVE-2026-133354 (the `logging-scc`
  grant itself, the SA-token exfiltration path, tenant-tunable DaemonSet
  resources, the `pods/exec`/`pods/ephemeralcontainers` gap) — tracked
  separately; this change only provides an incidental, partial compensating
  control via the cherry-picked Pod/workload VAP.
- Reusing the `clo-protected-serviceaccounts` ConfigMap/param pattern for the
  new policy — rejected because it is populated from already-seen CLF service
  accounts, so it would miss the first use of a never-before-seen SA, which is
  exactly the CVE-2026-10609 scenario.

## Constraints

- Target branch is `release-6.2`, not `release-6.5` where the cherry-picked
  commit originated — expect merge conflicts in files that diverged between
  the two branches (at minimum `cmd/main.go`, likely
  `bundle/manifests/cluster-logging.clusterserviceversion.yaml`,
  `config/rbac/role.yaml`); resolve each against `release-6.2`'s actual current
  content, not by blindly taking either side.
- Requires OCP 4.17+ / Kubernetes 1.30+ (ValidatingAdmissionPolicy GA, which is
  also when the CEL `authorizer` variable is available) — already accepted.
- New policy's authorization semantics must match `1864c2a9851d` exactly:
  group `""`, resource `serviceaccounts`, verb `use`, `name`/`namespace` from
  the CLF spec, checked against the real requester.

## Approach

Single new `ValidatingAdmissionPolicy` + binding, no params:

- Files: `internal/admission/clf-serviceaccount-authz.yaml`,
  `internal/admission/clf-serviceaccount-authz-binding.yaml`.
- Policy name `clo-clf-serviceaccount-authz`, binding name
  `clo-clf-serviceaccount-authz-binding`.
- `matchConstraints`: `apiGroups: [observability.openshift.io]`,
  `apiVersions: [v1]`, `operations: [CREATE, UPDATE]`,
  `resources: [clusterlogforwarders]`.
- Validation:
  `!has(object.spec.serviceAccount.name) || object.spec.serviceAccount.name == '' || authorizer.group('').resource('serviceaccounts').namespace(request.namespace).name(object.spec.serviceAccount.name).check('use').allowed()`
- `failurePolicy: Fail`; binding `validationActions: [Deny]`; no `paramKind`.
- Wired into the existing `ReconcileProtectedSAPolicies` loop in
  `internal/admission/protected_sa_policy.go` as a third `{policy, binding}`
  pair — reuses the existing startup runnable and
  `IsAdmissionPolicyAPIAvailable` gating in `cmd/main.go`. No new RBAC: CEL
  `authorizer.check()` runs in-process in the apiserver's own authorization
  chain, it is not an API call the operator's ServiceAccount needs rights for.

## Testing

- Unit test asserting the new YAML decodes and its `matchConstraints`/
  validation fields are as expected.
- envtest (extending the pattern in
  `internal/admission/protected_sa_envtest_test.go`, impersonation + real RBAC
  grants) covering: deny without `use` rights, allow once granted, allow when
  `spec.serviceAccount.name` is empty/unset, and both `CREATE` and `UPDATE`.
- e2e test under `test/e2e/collection/admission` mirroring the two scenarios
  already written (against the webhook, not yet cherry-picked) in
  `test/e2e/collection/sa_authorization/sa_authorization_test.go` at commit
  `1864c2a9851d`, driven against the VAP instead.

## What's left to the builder

- Exact Go variable/function naming inside the new
  `internal/admission/clf_sa_authz_policy.go` file (mirror the existing
  `protected_sa_policy.go` init pattern).
- Resolution details of the cherry-pick's merge conflicts (not pre-decided —
  inspect each against `release-6.2`'s current state).
