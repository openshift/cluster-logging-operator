# Manually testing the CLF ServiceAccount-authorization VAP (CVE-2026-10609)

Companion docs:
- `docs/design/protect-collector-serviceaccounts.md` §6 "Update (shipped)" — the design rationale and the accepted upgrade-breakage tradeoff.
- `docs/administration/troubleshooting.md` #4 — the admin-facing remedy for a denied CLF.
- `docs/design/validatingadmissionpolicy-guide.md` — general VAP/CEL mechanics.

This walks through verifying `clo-clf-serviceaccount-authz` by hand against a
live OpenShift cluster, step by step. For automated coverage, see:
- `internal/admission/clf_sa_authz_policy_test.go` — decode/shape + CEL guard, unit, no cluster needed.
- `internal/admission/clf_sa_authz_envtest_test.go` — real enforcement against a local envtest apiserver: `make test-admission-envtest`.
- `test/e2e/collection/admission/clf_sa_authz_test.go` — the same scenarios below, automated against a live cluster.
- `hack/test-clf-sa-authz.sh` — this document, as a runnable script.

## Prerequisites

- `oc` logged in as cluster-admin.
- OCP 4.17+ (`ValidatingAdmissionPolicy` + the CEL `authorizer` variable require it).
- `cluster-logging-operator` running, with this VAP reconciled.

## Scenario

### 0. Confirm the policy is installed

```sh
oc get validatingadmissionpolicy clo-clf-serviceaccount-authz
oc get validatingadmissionpolicybinding clo-clf-serviceaccount-authz-binding
```

Both must exist — the operator reconciles them at startup (gracefully skipped
if the VAP API is unavailable, e.g. pre-4.17).

### 1. Set up a namespace and identities

Create a namespace, a `restricted-user` ServiceAccount to impersonate (no
privileges yet), and a `privileged-sa` ServiceAccount to be the CLF's target —
representing an SA the restricted user does **not** own or control.

```sh
NS=clf-sa-authz-manual-test
oc create ns "$NS"
oc create sa restricted-user -n "$NS"
oc create sa privileged-sa -n "$NS"
```

Grant `restricted-user` rights to create/update `ClusterLogForwarder` objects
— this is the delegable, namespace-scoped permission every CLF author needs,
and deliberately does **not** include `use` on any ServiceAccount:

```sh
oc create role clf-editor -n "$NS" \
  --verb=create,update,patch,get,list,watch,delete \
  --resource=clusterlogforwarders.observability.openshift.io
oc create rolebinding restricted-user-clf-editor -n "$NS" \
  --role=clf-editor \
  --serviceaccount="$NS:restricted-user"
```

RBAC treats `update` (PUT, a full-object replace) and `patch` (PATCH) as
distinct verbs — granting one does not imply the other. Step 4 below uses
`oc patch`, which needs `patch`; both are granted above so either style of
edit works.

### 2. Deny: CLF creation naming an SA the author cannot `use`

```sh
cat <<EOF | oc create -n "$NS" --as="system:serviceaccount:$NS:restricted-user" -f -
apiVersion: observability.openshift.io/v1
kind: ClusterLogForwarder
metadata:
  name: clf-sa-authz-test
spec:
  serviceAccount:
    name: privileged-sa
  outputs:
  - name: test-output
    type: lokiStack
    lokiStack:
      target: { name: lokistack, namespace: openshift-logging }
      authentication: { token: { from: serviceAccount } }
  pipelines:
  - name: test-pipe
    inputRefs: [application]
    outputRefs: [test-output]
EOF
```

**Expected:** denied, with a message containing `is not authorized to use
serviceaccount "clf-sa-authz-manual-test/privileged-sa"`.

### 3. Grant `use`, then retry: allow

`use` on `serviceaccounts` is not a default-granted verb — it must be
explicitly bound to the specific ServiceAccount, scoped by `resourceNames` so
it doesn't grant broader access than intended:

```sh
cat <<EOF | oc create -f -
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: sa-user
  namespace: $NS
rules:
- apiGroups: [""]
  resources: ["serviceaccounts"]
  resourceNames: ["privileged-sa"]
  verbs: ["use"]
EOF
oc create rolebinding restricted-user-sa-user -n "$NS" \
  --role=sa-user \
  --serviceaccount="$NS:restricted-user"
```

Retry the same `oc create` from step 2. **Expected:** succeeds this time.

### 4. Deny: UPDATE that switches to a different unauthorized SA

```sh
oc patch clusterlogforwarder clf-sa-authz-test -n "$NS" \
  --as="system:serviceaccount:$NS:restricted-user" \
  --type=merge -p '{"spec":{"serviceAccount":{"name":"another-unauthorized-sa"}}}'
```

**Expected:** denied, same message pattern, naming `another-unauthorized-sa`.
This proves the policy re-checks on every `UPDATE`, not just `CREATE` — an
author who once had access to one SA cannot pivot to a different, unauthorized
one via an edit.

### 5. Clean up

```sh
oc delete clusterlogforwarder clf-sa-authz-test -n "$NS" --ignore-not-found
oc delete ns "$NS" --wait=true --timeout=120s --ignore-not-found
```

## Notes

- This script only proves deny/allow at admission time. It does not check
  that the operator actually deploys a working collector — the CLF may show
  `Authorized=False` for unrelated reasons (e.g. no LokiStack, no `collect-*`
  ClusterRole bound to `privileged-sa`) once admission succeeds; that is
  expected and out of scope here.
- If you're verifying the **upgrade-impact** tradeoff from
  `docs/design/protect-collector-serviceaccounts.md` §6, skip steps 1-3 and
  instead, as the identity that already owns a pre-existing CLF (one created
  before this VAP was installed, never granted `use` on the SA it already
  references), patch an unrelated metadata field — not
  `spec.serviceAccount` — for example:

  ```sh
  oc patch clusterlogforwarder <name> -n <ns> \
    --as="system:serviceaccount:<ns>:<existing-author>" \
    --type=merge -p '{"metadata":{"annotations":{"test":"x"}}}'
  ```

  **Expected:** denied with the same "not authorized to use serviceaccount"
  message, even though the SA reference itself didn't change — this is the
  upgrade breakage: the policy re-evaluates the current SA on every `UPDATE`,
  not just on the first `CREATE`. Grant `use` on that SA to the existing
  author (the Role/RoleBinding pattern from step 3) and retry: it now
  succeeds.
