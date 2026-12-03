# Moving from 0.x

v2 replaces the 0.x API model and binding protocol. **There is no automatic conversion or supported in-place upgrade of existing bindings.** Keep the [0.x documentation](https://docs.kbind.dev/v0.8/) for existing deployments, and use separate test clusters to evaluate v2 first.

## Concepts that carry over

The consumer is still the source of desired state. The provider runs the service implementation. The konnector still sends spec to the provider and returns status to the consumer, connecting outward from the consumer.

The API objects and operational responsibilities around that loop have changed:

| 0.x concept | v2 replacement or change |
| --- | --- |
| `kube-bind.io` API group and its `v1alpha1`/`v1alpha2` kinds | `core.kbind.io/v1alpha1`, `catalog.kbind.io/v1alpha1`, and `iam.kbind.io/v1alpha1`, new objects, not a version-field edit |
| Consumer `APIServiceBinding` and connection bookkeeping | `Connection` references credentials, `ClusterBinding` or `Binding` chooses APIs and sync scope |
| `APIServiceExportTemplate` | Provider CRD export label (`core.kbind.io/exported=true`), plus optional catalog `Export` |
| Legacy `Collection` | New catalog `Collection` grouping Exports, create a new manifest |
| `APIServiceExportRequest` / binding handshake | Optional HTTP `/api/bind` produces a one-apply core bundle |
| Per-consumer `APIServiceExport` | Provider opt-in labels and core discovery, optional `Grant` records service-layer issuance |
| `BoundSchema` / old schema intermediates | Core pulls CRDs or synthesizes them from OpenAPI, controlled by `Connection.spec.schema` |
| `APIServiceNamespace` / mapped provider namespaces | No equivalent in stock core, namespace and name stay unchanged |
| `Prefixed`, `Namespaced`, and `None` isolation modes | Identity mapping only in the shipped binary, no scope conversion |
| Permission claims and JSONPath reference following | Credential RBAC plus explicit `relatedResources` selectors for Secrets/ConfigMaps |
| Backend required for the binding protocol | Backend optional, directly apply the Secret, Connection, and bindings |

The new `ClusterBinding` shares a name with an old kind, not its group, schema, or meaning. Use fully qualified resource names (`clusterbindings.core.kbind.io` vs `clusterbindings.kube-bind.io`) when inspecting clusters that contain both API groups.

## Before and after

### Provider: `APIServiceExportTemplate` to CRD label and `Export`

In 0.x, a provider defined an `APIServiceExportTemplate` listing resources and `permissionClaims`. In v2, exporting an API on plain Kubernetes starts with labelling the CRD with `core.kbind.io/exported=true`. If you use the optional backend catalog, add an `Export` (and optionally a `Collection`) referencing that CRD.

=== "0.x"

    ```yaml
    apiVersion: kube-bind.io/v1alpha2
    kind: APIServiceExportTemplate
    metadata:
      name: widgets
    spec:
      scope: Cluster
      description: "Managed widgets service"
      resources:
        - group: example.org
          resource: widgets
          versions: ["v1alpha1"]
      permissionClaims:
        - group: ""
          resource: configmaps
          selector:
            labelSelector:
              matchLabels:
                widgets.example.org/shared: "true"
    ```

=== "v2"

    First, mark the provider CRD as exported:

    ```bash
    kubectl --context=provider label crd widgets.example.org \
      core.kbind.io/exported=true --overwrite
    ```

    Then, if using the optional catalog, publish an `Export` (and `Collection` if you want to group offerings):

    ```yaml
    apiVersion: catalog.kbind.io/v1alpha1
    kind: Export
    metadata:
      name: widgets
    spec:
      title: Widgets
      description: Managed widgets service
      apis:
        - name: widgets.example.org
      defaults:
        conflictPolicy: Fail
        relatedResources:
          - group: ""
            resource: configmaps
            direction: FromProvider
            selector:
              labelSelector:
                matchLabels:
                  widgets.example.org/shared: "true"
    ---
    apiVersion: catalog.kbind.io/v1alpha1
    kind: Collection
    metadata:
      name: examples
    spec:
      title: Example services
      exports:
        - name: widgets
    ```

`relatedResources` supports `secrets` and `configmaps` in the core API group with `FromProvider` or `FromConsumer` direction, selected by `labelSelector`, `names`, or both. JSONPath reference following from 0.x `permissionClaims` has no direct equivalent.

### Consumer: `APIServiceBinding` to `Connection` and `Binding` / `ClusterBinding`

In 0.x, a single `APIServiceBinding` held the kubeconfig reference and represented the binding. In v2, `Connection` owns the provider credential and schema policy, while `ClusterBinding` (cluster-wide) or `Binding` (single namespace) activates sync for specific APIs.

=== "0.x"

    ```yaml
    apiVersion: kube-bind.io/v1alpha2
    kind: APIServiceBinding
    metadata:
      name: widgets
    spec:
      kubeconfigSecretRef:
        namespace: kube-bind
        name: kubeconfig-xbm9b
        key: kubeconfig
    ```

=== "v2 (cluster-wide)"

    ```yaml
    apiVersion: core.kbind.io/v1alpha1
    kind: Connection
    metadata:
      name: provider
    spec:
      kubeconfigSecretRef:
        namespace: kbind
        name: provider-kubeconfig
        key: kubeconfig
      schema:
        source: CRD
        pullPolicy: Bound
        updatePolicy: Always
    ---
    apiVersion: core.kbind.io/v1alpha1
    kind: ClusterBinding
    metadata:
      name: widgets
    spec:
      connectionRef:
        name: provider
      apis:
        - name: widgets.example.org
      conflictPolicy: Fail
    ```

=== "v2 (single namespace)"

    ```yaml
    apiVersion: core.kbind.io/v1alpha1
    kind: Connection
    metadata:
      name: provider
    spec:
      kubeconfigSecretRef:
        namespace: kbind
        name: provider-kubeconfig
        key: kubeconfig
      schema:
        source: CRD
        pullPolicy: Bound
        updatePolicy: Always
    ---
    apiVersion: core.kbind.io/v1alpha1
    kind: Binding
    metadata:
      name: widgets
      namespace: team-a
    spec:
      connectionRef:
        name: provider
      apis:
        - name: widgets.example.org
      conflictPolicy: Fail
    ```

All core objects are order-independent and can be applied in a single file alongside the kubeconfig `Secret`.

### CLI workflow changes

The v1 wire protocol is not bridged: a 0.x `kubectl bind` binary cannot talk to a v2 backend, and vice versa. Install the [v2 plugin](../setup/kubectl-plugin.md) before interacting with a v2 gateway.

| Task | 0.x | v2 |
| --- | --- | --- |
| Authenticate to gateway | `kubectl bind login <url>` | `kubectl bind login <url>` |
| Browse available offerings | `kubectl bind templates` / `collections` | `kubectl bind catalog` |
| Bind a service | `kubectl bind` (UI) or `kubectl bind apiservice ...` | `kubectl bind export <name>` |
| Render bundle for GitOps | — | `kubectl bind export <name> -o yaml` |
| Install konnector standalone | — | `kubectl bind connect` |

## Running 0.x and v2 side by side

Because 0.x (`kube-bind.io`) and v2 (`core.kbind.io`, `catalog.kbind.io`, `iam.kbind.io`) use disjoint CRD groups and separate backend endpoints, both stacks can run side by side on the same provider during a phased transition.

Keep the boundaries strict while both are active:

- Do not point the 0.x and v2 konnectors at the same target APIs or objects.
- Use separate provider namespaces or dedicated consumer clusters while validating v2.
- Use fully qualified resource names when inspecting clusters with both CRD sets installed (for example, `kubectl get clusterbindings.core.kbind.io`).

## Plan an explicit cutover

1. Inventory the APIs, objects, credentials, namespace mapping, related Secrets/ConfigMaps, and cleanup policies in your current installation. Back up both clusters' relevant resources and service data.
2. Choose a provider boundary that works with identity mapping. A 0.x object named with a consumer prefix or stored in a mapped namespace is not the same v2 target.
3. Install v2 on an isolated consumer. Use the [core quickstart](../setup/quickstart.md) to establish the new workflow. Keep the old konnector away from APIs and objects managed by the new one.
4. Recreate provider credentials and exported-API policy, then author new [core manifests](api-concepts.md). For the service layer, create [Exports and Collections](catalog.md) and obtain a new v2 bundle.
5. Recreate representative instances and validate schema behavior, spec ownership, status delivery, related resources, RBAC, and cleanup before planning a service-specific data migration.
6. Drain and retire old bindings using the cleanup behavior documented for their original release. Retain backups and credentials until the intended cleanup has completed.

Do not run both syncers against the same target objects as a migration shortcut. Do not switch `conflictPolicy` to `Adopt` just to bypass an unexplained collision: v2 adoption can take over an unowned target, not a target marked as owned by a different binding.

## Integration changes

Updated v2 [integration guides](integrations/index.md) are available — including a full v2 [CloudNativePG](integrations/cloudnativepg.md) walkthrough and v2-adapted [cert-manager](integrations/cert-manager.md), [Crossplane](integrations/crossplane.md), and [kro](integrations/kro.md) guides.

If you are migrating an existing 0.x operator setup, your provider-side operators can keep running, but each offering needs a new `Export` or explicit core binding, v2-compatible schemas, matching names and scopes, and sufficient RBAC.

Review multi-version CRDs, conversion webhooks, built-in Kubernetes resource dependencies, and service-specific Secret references individually. v2's related-resource selectors do not follow arbitrary JSONPath references, and the previous `Namespaced` isolation mode cannot be reproduced by changing a chart value or a `Mapper`.

See [synchronization](synchronization.md) for the shipped semantics and [architecture](../developers/architecture.md) for extension points.
