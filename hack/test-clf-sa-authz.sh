#!/usr/bin/env bash
#
# Manual test for the CLF ServiceAccount-authorization admission policy
# (CVE-2026-10609): a ValidatingAdmissionPolicy requires the user or
# ServiceAccount creating/updating a ClusterLogForwarder to hold the 'use'
# verb on the ServiceAccount named in spec.serviceAccount.name.
#
# This is the runnable form of docs/design/test-clf-serviceaccount-authz.md —
# read that doc for the full narrative; this script automates the same steps.
#
# Prerequisites:
#   - oc logged in as cluster-admin
#   - OCP 4.17+ (ValidatingAdmissionPolicy + CEL authorizer variable)
#   - cluster-logging-operator running with this VAP reconciled
#
# Usage:
#   ./hack/test-clf-sa-authz.sh
#   NS=my-test ./hack/test-clf-sa-authz.sh
#   ./hack/test-clf-sa-authz.sh --no-cleanup
#   ./hack/test-clf-sa-authz.sh --cleanup-only
#
set -euo pipefail

OC="${OC:-oc}"
NS="${NS:-clf-sa-authz-manual-test}"
RESTRICTED_SA="${RESTRICTED_SA:-restricted-user}"
TARGET_SA="${TARGET_SA:-privileged-sa}"
CLF_NAME="${CLF_NAME:-clf-sa-authz-test}"
CLEANUP_ONLY=false
NO_CLEANUP=false

usage() { sed -n '2,20p' "$0" | sed 's/^# \?//'; exit "${1:-0}"; }

while [[ $# -gt 0 ]]; do
  case "$1" in
    -h|--help) usage 0 ;;
    --cleanup-only) CLEANUP_ONLY=true; shift ;;
    --no-cleanup) NO_CLEANUP=true; shift ;;
    *) echo "Unknown option: $1" >&2; usage 1 ;;
  esac
done

pass() { echo "[PASS] $*"; }
fail() { echo "[FAIL] $*" >&2; exit 1; }
info() { echo "[INFO] $*"; }

restricted_user() { echo "system:serviceaccount:${NS}:${RESTRICTED_SA}"; }

cleanup() {
  info "Cleaning up"
  "${OC}" delete clusterlogforwarder "${CLF_NAME}" -n "${NS}" --ignore-not-found >/dev/null 2>&1 || true
  "${OC}" delete ns "${NS}" --wait=true --timeout=120s --ignore-not-found >/dev/null 2>&1 || true
}

check_vap() {
  info "Checking ValidatingAdmissionPolicy resources"
  "${OC}" get validatingadmissionpolicy clo-clf-serviceaccount-authz >/dev/null
  "${OC}" get validatingadmissionpolicybinding clo-clf-serviceaccount-authz-binding >/dev/null
  pass "VAP and binding exist"
}

setup_namespace() {
  info "Setting up namespace ${NS}"
  "${OC}" create ns "${NS}" >/dev/null
  "${OC}" create sa "${RESTRICTED_SA}" -n "${NS}" >/dev/null
  "${OC}" create sa "${TARGET_SA}" -n "${NS}" >/dev/null
  # Allow the restricted user to create/update CLFs — deliberately does NOT
  # include 'use' on any ServiceAccount.
  "${OC}" create role clf-editor -n "${NS}" \
    --verb=create,update,patch,get,list,watch,delete \
    --resource=clusterlogforwarders.observability.openshift.io \
    --dry-run=client -o yaml | "${OC}" apply -f - >/dev/null
  "${OC}" create rolebinding restricted-user-clf-editor -n "${NS}" \
    --role=clf-editor \
    --serviceaccount="${NS}:${RESTRICTED_SA}" \
    --dry-run=client -o yaml | "${OC}" apply -f - >/dev/null
}

clf_yaml() {
  local sa="$1"
  cat <<EOF
apiVersion: observability.openshift.io/v1
kind: ClusterLogForwarder
metadata:
  name: ${CLF_NAME}
  namespace: ${NS}
spec:
  serviceAccount:
    name: ${sa}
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
}

test_create_denied_without_use() {
  info "Test: CLF naming an SA the author cannot 'use' => DENY"
  if out="$(clf_yaml "${TARGET_SA}" | "${OC}" create -n "${NS}" --as="$(restricted_user)" -f - 2>&1)"; then
    fail "CLF create succeeded but was expected to be denied: ${out}"
  fi
  grep -qi 'not authorized to use serviceaccount' <<<"${out}" \
    || fail "CLF denied but message unexpected: ${out}"
  pass "CLF create denied without 'use' permission"
}

grant_sa_use() {
  local sa="$1"
  info "Granting restricted user 'use' on ${sa}"
  # 'use' is not a standard Kubernetes verb, so 'oc create role' rejects it;
  # create the Role via YAML instead.
  cat <<EOF | "${OC}" apply -f - >/dev/null
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: sa-user-${sa}
  namespace: ${NS}
rules:
- apiGroups: [""]
  resources: ["serviceaccounts"]
  resourceNames: ["${sa}"]
  verbs: ["use"]
EOF
  "${OC}" create rolebinding "restricted-user-sa-user-${sa}" -n "${NS}" \
    --role="sa-user-${sa}" \
    --serviceaccount="${NS}:${RESTRICTED_SA}" \
    --dry-run=client -o yaml | "${OC}" apply -f - >/dev/null
}

test_create_allowed_with_use() {
  info "Test: CLF naming an SA the author CAN 'use' => ALLOW"
  grant_sa_use "${TARGET_SA}"
  if ! out="$(clf_yaml "${TARGET_SA}" | "${OC}" create -n "${NS}" --as="$(restricted_user)" -f - 2>&1)"; then
    fail "CLF create failed but was expected to succeed: ${out}"
  fi
  pass "CLF create allowed once 'use' is granted"
}

test_update_denied_switching_to_unauthorized_sa() {
  info "Test: CLF update switching to a different unauthorized SA => DENY"
  if out="$("${OC}" patch clusterlogforwarder "${CLF_NAME}" -n "${NS}" \
      --as="$(restricted_user)" --type=merge \
      -p '{"spec":{"serviceAccount":{"name":"another-unauthorized-sa"}}}' 2>&1)"; then
    fail "CLF update succeeded but was expected to be denied: ${out}"
  fi
  grep -qi 'not authorized to use serviceaccount' <<<"${out}" \
    || fail "CLF update denied but message unexpected: ${out}"
  pass "CLF update denied when switching to an unauthorized SA"
}

main() {
  command -v "${OC}" >/dev/null 2>&1 || fail "oc not found (set OC=...)"
  "${OC}" whoami >/dev/null 2>&1 || fail "not logged in ($OC whoami failed)"

  if [[ "${CLEANUP_ONLY}" == true ]]; then cleanup; pass "cleanup complete"; exit 0; fi

  check_vap
  setup_namespace
  test_create_denied_without_use
  test_create_allowed_with_use
  test_update_denied_switching_to_unauthorized_sa

  echo
  pass "all CLF ServiceAccount-authorization admission tests passed"

  if [[ "${NO_CLEANUP}" == false ]]; then cleanup; info "namespace ${NS} removed"; else info "leaving namespace ${NS} (--no-cleanup)"; fi
}

main "$@"
