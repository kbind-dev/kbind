---
title: "kbind v2: Migrating from 0.x"
description: "Plan and execute a phased cutover from kube-bind 0.x to kbind v2 with side-by-side validation and manifest translation."
icon: material/swap-horizontal
date: 2026-12-04
authors:
  - olamilekan000
slug: kbind-v2-migrating-from-0x
---

# kbind v2: Migrating from 0.x

*Part 3: Move an existing 0.x deployment to v2 without breaking active consumers.*

In [Part 1](2026-11-24-kbind-v2-getting-started.md), we connected two clusters directly with the v2 core. In [Part 2](2026-11-26-kbind-v2-service-onboarding.md), we added the optional backend to publish offerings, authenticate consumers, and issue credentials. Both articles started from fresh clusters.

If you already run a 0.x `kube-bind` deployment, moving to v2 is not a version bump or a Helm upgrade. v2 introduces new API groups, a simpler synchronization model, and a different binding protocol. This article walks through how to audit an existing 0.x setup, run v2 alongside it safely, translate your manifests, and retire the old bindings cleanly.

<!-- more -->

## Why there is no in-place upgrade

The core loop is unchanged: consumers declare desired state, the konnector sends spec to the provider, and status flows back. Three architectural changes mean 0.x bindings cannot convert in place:

- **New API groups and kinds:** `kube-bind.io/v1alpha1` and `v1alpha2` are replaced by `core.kbind.io/v1alpha1` (`Connection`, `ClusterBinding`, `Binding`), `catalog.kbind.io/v1alpha1` (`Export`, `Collection`), and `iam.kbind.io/v1alpha1` (`Grant`). Note that v2's `ClusterBinding` is a **consumer-side** object, not the old provider-side `ClusterBinding`.
- **Identity mapping only:** Stock v2 core preserves scope, namespace, and name (`team-a/checkout-db` on the consumer becomes `team-a/checkout-db` on the provider). There is no `APIServiceNamespace` remapping and no `Prefixed` or `Namespaced` isolation mode in the shipped binary.
- **Explicit related-resource selectors:** `permissionClaims` with JSONPath reference following are replaced by credential RBAC plus explicit `relatedResources` rules for core `secrets` and `configmaps` using `labelSelector`, `names`, or both.

Keep the [0.x documentation](https://docs.kbind.dev/v0.8/) open for your existing clusters while planning the cutover, and use the [Migration guide](../../usage/migration.md) as a reference checklist.

## 1. Inventory your 0.x deployment

Before installing anything v2-related, capture what your 0.x deployment actually manages on both sides.

On the **provider** cluster:

```bash
kubectl --context=provider get \
  apiserviceexporttemplates.kube-bind.io,collections.kube-bind.io

kubectl --context=provider get \
  apiserviceexports.kube-bind.io,clusterbindings.kube-bind.io -A
```

On each **consumer** cluster:

```bash
kubectl --context=consumer get \
  apiservicebindings.kube-bind.io,apiservicenamespaces.kube-bind.io -A
```

Pay close attention to three details in the output:

1. **Isolation mode** (`Prefixed`, `Namespaced`, or `None`) on existing `APIServiceExport` objects.
2. **Permission claims** using `selector.references` (JSONPath), which need to be rewritten as label or name selectors in v2.
3. **Finalizers and cleanup policies** on active service instances so you know what deleting a 0.x binding will remove.

Back up both the binding manifests and the underlying service data before starting.

## 2. Check your provider boundary

Because stock v2 preserves namespace and name, check whether your current provider layout works with identity mapping:

- **0.x `None` isolation:** Consumer objects already land in matching namespaces and names on the provider. These offerings translate cleanly to v2.
- **0.x `Prefixed` or `Namespaced` isolation:** Objects stored under consumer-prefixed names or mapped provider namespaces do not match v2 targets. Move to an identity-compatible boundary (for example, dedicated namespaces or per-consumer provider clusters) before cutting over.

## 3. Run 0.x and v2 side by side

Because 0.x (`kube-bind.io`) and v2 (`core.kbind.io`, `catalog.kbind.io`, `iam.kbind.io`) use disjoint CRD groups and separate backend endpoints, both stacks can coexist on the same provider during a phased transition.

Keep the boundaries strict while both are running:

- **Never point both konnectors at the same APIs or target objects.** Test v2 on an isolated consumer cluster or dedicated namespace first.
- **Use fully qualified resource names** whenever both CRD sets exist on a cluster (for example, `kubectl get clusterbindings.core.kbind.io` vs `kubectl get clusterbindings.kube-bind.io`).
- **Keep CLI binaries separate:** the 0.x `kubectl bind` plugin cannot talk to a v2 gateway, and the [v2 plugin](../../setup/kubectl-plugin.md) cannot talk to a 0.x backend.

## 4. Translate your manifests

### Provider: `APIServiceExportTemplate` to CRD label and `Export`

In 0.x, an `APIServiceExportTemplate` declared both which CRDs were exported and any `permissionClaims`. In v2, the CRD label `core.kbind.io/exported=true` is the export declaration; the optional catalog `Export` adds human-facing metadata and binding defaults.

=== "0.x"

    ```yaml
    apiVersion: kube-bind.io/v1alpha2
    kind: APIServiceExportTemplate
    metadata:
      name: startup-databases
    spec:
      scope: Cluster
      description: Managed startup databases
      resources:
        - group: startup.example
          resource: databases
          versions: ["v1"]
      permissionClaims:
        - group: ""
          resource: secrets
          selector:
            labelSelector:
              matchLabels:
                startup.example/shared: "true"
    ```

=== "v2"

    Label the provider CRD first:

    ```bash
    kubectl --context=provider label crd databases.startup.example \
      core.kbind.io/exported=true --overwrite
    ```

    Then publish the catalog `Export` and `Collection`:

    ```yaml
    apiVersion: catalog.kbind.io/v1alpha1
    kind: Export
    metadata:
      name: startup-databases
    spec:
      title: Startup Databases
      description: Managed startup databases
      apis:
        - name: databases.startup.example
      defaults:
        conflictPolicy: Fail
        relatedResources:
          - group: ""
            resource: secrets
            direction: FromProvider
            selector:
              labelSelector:
                matchLabels:
                  startup.example/shared: "true"
    ---
    apiVersion: catalog.kbind.io/v1alpha1
    kind: Collection
    metadata:
      name: startup-stack
    spec:
      title: Startup Stack
      exports:
        - name: startup-databases
    ```

Verify the `Export` reaches `Ready=True` before inviting consumers to bind:

```bash
kubectl --context=provider wait --for=condition=Ready \
  exports.catalog.kbind.io/startup-databases --timeout=60s
```

Remember that `relatedResources` selectors control which Secrets or ConfigMaps sync, not the RBAC issued by the backend. Review [credential scope](../../developers/backend/index.md#credential-scope-and-installer-privileges) before publishing secret-bearing offerings.

### Consumer: `APIServiceBinding` to `Connection` and `ClusterBinding` / `Binding`

If you bind through the v2 backend (`kubectl bind export startup-databases`), the gateway generates a one-apply bundle containing the kubeconfig `Secret`, `Connection`, and `ClusterBinding`. If you manage consumer manifests directly (GitOps or core-only), split your old `APIServiceBinding` into a `Connection` plus a `ClusterBinding` (cluster-wide) or `Binding` (single namespace):

=== "0.x"

    ```yaml
    apiVersion: kube-bind.io/v1alpha2
    kind: APIServiceBinding
    metadata:
      name: startup-databases
    spec:
      kubeconfigSecretRef:
        namespace: kube-bind
        name: kubeconfig-xbm9b
        key: kubeconfig
    ```

=== "v2"

    ```yaml
    apiVersion: core.kbind.io/v1alpha1
    kind: Connection
    metadata:
      name: database-provider
    spec:
      kubeconfigSecretRef:
        namespace: kbind
        name: database-provider-kubeconfig
        key: kubeconfig
      schema:
        source: CRD
        pullPolicy: Bound
        updatePolicy: Always
    ---
    apiVersion: core.kbind.io/v1alpha1
    kind: ClusterBinding
    metadata:
      name: startup-databases
    spec:
      connectionRef:
        name: database-provider
      apis:
        - name: databases.startup.example
      conflictPolicy: Fail
    ```

### CLI changes

| Task | 0.x | v2 |
| --- | --- | --- |
| Authenticate to gateway | `kubectl bind login <url>` | `kubectl bind login <url>` |
| Browse catalog | `kubectl bind templates` / `collections` | `kubectl bind catalog` |
| Bind an offering | `kubectl bind` / `kubectl bind apiservice ...` | `kubectl bind export <name>` |
| Render bundle for GitOps | — | `kubectl bind export <name> -o yaml` |
| Install konnector standalone | — | `kubectl bind connect` |

## 5. Validate on an isolated consumer

Install the v2 konnector on a test consumer cluster (see the [core quickstart](../../setup/quickstart.md) or [Helm guide](../../setup/helm.md)), apply your v2 binding, and validate representative instances end to end before migrating real workloads:

- **Schema fidelity:** Confirm the consumer CRD establishes cleanly and check whether your provider API relies on multi-version conversion webhooks (v2 CRD pull serves a single version with conversion set to `None`; see [API concepts](../../usage/api-concepts.md#schema-updates-and-fidelity)).
- **Spec and status sync:** Create a test instance, confirm spec lands on the provider, and verify status returns to the consumer.
- **Related resources:** Confirm selected Secrets and ConfigMaps sync in the expected direction (`FromProvider` or `FromConsumer`).
- **Deletion behavior:** Delete the test instance and verify cleanup matches your expectations.

Do not switch `conflictPolicy` to `Adopt` to force v2 onto objects still owned by a 0.x binding. `Adopt` only takes over an unowned target, never a target marked as owned by another binding.

## 6. Drain and retire 0.x bindings

Once workloads are running against v2 bindings and verified:

1. Drain consumer workloads off the 0.x bindings and migrate any service-specific data.
2. Delete the old consumer instances and 0.x bindings following the cleanup procedure in the [0.x documentation](https://docs.kbind.dev/v0.8/).
3. Keep backups and provider credentials intact until old finalizers have cleared and teardown is complete.
4. Uninstall the 0.x konnector and remove legacy `kube-bind.io` CRDs once no consumers remain on 0.x.

## Updating existing operator integrations

If your 0.x deployment exposed third-party operators, check the updated v2 [integration guides](../../usage/integrations/index.md) before rewriting your manifests:

- [CloudNativePG](../../usage/integrations/cloudnativepg.md) — full v2 PostgreSQL walkthrough with credential synchronization.
- [cert-manager](../../usage/integrations/cert-manager.md), [Crossplane](../../usage/integrations/crossplane.md), and [kro](../../usage/integrations/kro.md) — operator examples adapted for v2 bindings.

Your existing provider-side operators can stay in place, but review multi-version CRDs, conversion webhooks, and Secret references individually before exposing them through a v2 `Export` or `ClusterBinding`.

## A deliberate cutover

Part 1 showed the v2 synchronization core, and Part 2 added the backend catalog and credential issuance. Moving from 0.x builds on both: keep existing deployments running while you establish v2 on an isolated consumer, translate your provider and consumer manifests explicitly, validate behavior end to end, and retire 0.x once traffic has moved. For a concise checklist and full concept mapping, see the [Migration guide](../../usage/migration.md) and [Synchronization](../../usage/synchronization.md).

