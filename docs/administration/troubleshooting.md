# Cluster Logging Operator Troubleshooting

## Known issues

## Frequently Asked Questions (FAQs)

### 1. I've made changes to my `ClusterLogForwarder` (CLF) instance but the collectors are not redeployed/updated. Why is that?
    
   - There could be an issue with one of the inputs, outputs, or pipelines of the CLF. Check the CLF status in one of 2 ways:
        1. Streamed events of the CLF.
            
            ```$ oc describe clf --show-events=true```

        2. Check the `status` section of the CLF instance `YAML` output.
        
            ```$ oc get clf -oyaml```

### 2. Warning Message: `Currently ignoring file too small to fingerprint`
If you see this warning message in your logs, here is an explanation of what it means and what actions you should take.
This message appears because the file, at the moment it was checked, did not contain a complete line of text.
The default strategy for identifying files is to read the first complete line. A "complete line" is a sequence of text 
that must end with a newline character (\n). This is designed to prevent the system from accidentally processing a log 
entry that is still being written to disk.

### Common Scenario: Container Logs and `conmon`
In container environments that use runtime like CRI-O, a utility called `conmon` manages container I/O.
A key behavior of `conmon` is that it immediately creates an empty log file the moment a container starts, even before 
the application inside the container has written its first log message.
Because the log file exists but is empty (0 bytes), the log collector will find it, see that it doesn't contain a complete line,
and expected to generate this warning.

#### Is This an Error?
Usually, no. In most cases, this is normal and expected behavior.
It typically happens when a file is being created or/and actively written to. An application writes a burst of text but 
has not yet finished the line with a newline character. The system checks the file at this exact moment, sees the incomplete line,
logs the warning, and simply waits to check again. On the next check, the line will likely be complete, and the message will disappear.
This warning might indicate a problem only if it persists for a very long time for a file that you know is no longer being written to.
This could suggest that the application generating the log is not correctly terminating its lines.
#### What to Do
**Observe**: For an actively changing log file, see if the warning appears once, no action is needed. Your system is working perfectly.

**Check the file content**: If the warning persists, open the file mentioned in the message. Look at the very last line.
Does it have a newline character at the end? If not, the application writing the log is not properly terminating its lines.

**Check the source application**: Ensure that the application generating the logs is configured to append a newline character 
(\n) to every log entry. This is standard practice for most logging libraries and systems.

### 3. A Pod or workload is denied: `uses protected ServiceAccount ... which is only allowed for use by authorized ClusterLogForwarders`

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

### 4. A `ClusterLogForwarder` create/update is denied: `is not authorized to use serviceaccount ...`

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