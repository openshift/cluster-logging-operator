# Cluster Logging Operator Troubleshooting

## Known issues

## Frequently Asked Questions (FAQs)

1. I've made changes to my `ClusterLogForwarder` (CLF) instance but the collectors are not redeployed/updated. Why is that?
    - There could be an issue with one of the inputs, outputs, or pipelines of the CLF. Check the CLF status in one of 2 ways:
        1. Streamed events of the CLF.
            
            ```$ oc describe clf --show-events=true```

        2. Check the `status` section of the CLF instance `YAML` output.
        
            ```$ oc get clf -oyaml```

### 2. A Pod or workload is denied: `uses protected ServiceAccount ... which is only allowed for use by authorized ClusterLogForwarders`

The cluster logging operator installs ValidatingAdmissionPolicies that refuse
a Pod or workload that references a collector ServiceAccount (one referenced by
a `ClusterLogForwarder`) unless the creator is the operator or a built-in
kube-system controller. This prevents users who can create Pods from inheriting
the collector SA's privileges (e.g. `logging-scc` host mounts).

**Common causes**

- A user tried to create a standalone Pod/Deployment/DaemonSet that sets
  `serviceAccountName` to a collector ServiceAccount.
- A workload copies the collector's labels/annotations/name — this does not help;
  the policy keys on the authenticated creator identity, not on Pod metadata.

**What to do**

1. Confirm the policies are present (operator must be running):

   ```sh
   oc get validatingadmissionpolicy clo-protected-sa-pods clo-protected-sa-workloads
   oc get validatingadmissionpolicybinding clo-protected-sa-pods-binding clo-protected-sa-workloads-binding
   ```

2. Do not reuse a collector ServiceAccount for non-collector workloads. Use a
   ServiceAccount that is not referenced by any `ClusterLogForwarder`, and grant
   it only the permissions your workload actually needs.

3. The set of protected ServiceAccounts is maintained by the operator in the
   `clo-protected-serviceaccounts` ConfigMap in the operator namespace; it is
   rebuilt from the current `ClusterLogForwarder` list on every change.

See [`docs/design/validatingadmissionpolicy-guide.md`](../design/validatingadmissionpolicy-guide.md)
for how the policies work and `./hack/test-protected-sa.sh` for a lightweight
verification script.

### 3. A `ClusterLogForwarder` create/update is denied: `is not authorized to use serviceaccount ...`

The cluster logging operator installs a `ValidatingAdmissionPolicy`
(`clo-clf-serviceaccount-authz`) that requires the user or ServiceAccount
creating or updating a `ClusterLogForwarder` to hold the `use` verb on the
ServiceAccount named in `spec.serviceAccount.name`. This closes a privilege
escalation path (CVE-2026-10609) where a user without rights to a privileged
ServiceAccount could still name it in a CLF and have the operator deploy a
collector — and forward that ServiceAccount's capabilities — on their behalf.

**Common causes**

- A CLF author's Role/ClusterRole does not grant `use` on `serviceaccounts` for
  the specific ServiceAccount their CLF references. `use` on `serviceaccounts`
  is not part of the default OpenShift `admin`/`edit` roles.
- **Upgrading the operator to a version that includes this policy**: every
  existing `ClusterLogForwarder` keeps running, but the *next* `create` or
  `update` of a CLF by its original author will be denied until the grant
  below is applied. Apply it proactively, for every namespace with an existing
  CLF, before or immediately after upgrading.

**What to do**

1. Confirm the policy is present (operator must be running):

   ```sh
   oc get validatingadmissionpolicy clo-clf-serviceaccount-authz
   oc get validatingadmissionpolicybinding clo-clf-serviceaccount-authz-binding
   ```

2. Grant the CLF author (user or ServiceAccount) `use` on the specific
   ServiceAccount their CLF references — do not grant it cluster-wide or for
   all ServiceAccounts:

   ```yaml
   apiVersion: rbac.authorization.k8s.io/v1
   kind: Role
   metadata:
     name: sa-user
     namespace: <clf-namespace>
   rules:
   - apiGroups: [""]
     resources: ["serviceaccounts"]
     resourceNames: ["<serviceaccount-name>"]
     verbs: ["use"]
   ---
   apiVersion: rbac.authorization.k8s.io/v1
   kind: RoleBinding
   metadata:
     name: sa-user-binding
     namespace: <clf-namespace>
   subjects:
   - kind: User          # or ServiceAccount, Group
     name: <clf-author>
     apiGroup: rbac.authorization.k8s.io
   roleRef:
     kind: Role
     name: sa-user
     apiGroup: rbac.authorization.k8s.io
   ```

3. Retry the `ClusterLogForwarder` create/update.

See [`docs/design/protect-collector-serviceaccounts.md`](../design/protect-collector-serviceaccounts.md#6-alternative-considered-then-shipped-a-clf-author-use-verb-vap)
for the design rationale and the upgrade-impact tradeoff this policy accepts,
and [`docs/design/test-clf-serviceaccount-authz.md`](../design/test-clf-serviceaccount-authz.md)
(or `./hack/test-clf-sa-authz.sh` for a runnable version) to verify it by hand.
