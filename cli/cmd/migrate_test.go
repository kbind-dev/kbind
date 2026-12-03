/*
Copyright 2026 The kbind Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kbind-dev/kbind/v2/pkg/kubeapply"
)

func TestMigrateExportTemplateAndCollection(t *testing.T) {
	input := `
apiVersion: kube-bind.io/v1alpha2
kind: APIServiceExportTemplate
metadata:
  name: widgets
  labels:
    team: platform
  annotations:
    example.org/note: keep
    kubectl.kubernetes.io/last-applied-configuration: "{}"
spec:
  scope: Namespaced
  description: Managed widgets service
  schemaUpdatePolicy: Always
  namespaces:
    - name: widgets-system
  resources:
    - group: example.org
      resource: widgets
      versions: ["v1alpha1"]
    - group: example.org
      resource: widgets
      versions: ["v1"]
    - group: ""
      resource: services
  permissionClaims:
    - group: ""
      resource: configmaps
      selector:
        labelSelector:
          matchLabels:
            widgets.example.org/shared: "true"
        namedResources:
          - name: shared-config
            namespace: team-a
          - name: shared-config
            namespace: team-b
    - group: ""
      resource: secrets
      selector:
        references:
          - group: example.org
            resource: widgets
            jsonPath:
              name: spec.secretRef.name
    - group: apps
      resource: deployments
      selector: {}
---
apiVersion: kube-bind.io/v1alpha2
kind: Collection
metadata:
  name: examples
spec:
  description: Example services
  templates:
    - name: widgets
    - name: widgets
`

	out, warnings, err := migrateYAML([]byte(input), migrateOptions{})
	require.NoError(t, err)

	// Output must not leak empty Go struct fields.
	require.NotContains(t, string(out), "creationTimestamp")
	require.NotContains(t, string(out), "status:")

	objs, err := kubeapply.DecodeYAML(out)
	require.NoError(t, err)
	require.Len(t, objs, 2)

	// Export assertions.
	exp := objs[0]
	require.Equal(t, "catalog.kbind.io/v1alpha1", exp.GetAPIVersion())
	require.Equal(t, "Export", exp.GetKind())
	require.Equal(t, "widgets", exp.GetName())
	require.Equal(t, map[string]string{"team": "platform"}, exp.GetLabels())
	require.Equal(t, map[string]string{"example.org/note": "keep"}, exp.GetAnnotations())

	expSpec, ok := exp.Object["spec"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "widgets", expSpec["title"])
	require.Equal(t, "Managed widgets service", expSpec["description"])

	apis, ok := expSpec["apis"].([]any)
	require.True(t, ok)
	require.Len(t, apis, 1, "duplicate widget resource and core service should not create extra entries")
	require.Equal(t, "widgets.example.org", apis[0].(map[string]any)["name"])

	defaults := expSpec["defaults"].(map[string]any)
	require.Equal(t, "Fail", defaults["conflictPolicy"])
	related := defaults["relatedResources"].([]any)
	require.Len(t, related, 1, "JSONPath-based secrets claim and apps/deployments claim must be skipped")
	rel := related[0].(map[string]any)
	require.Equal(t, "configmaps", rel["resource"])
	require.Equal(t, "FromProvider", rel["direction"])
	sel := rel["selector"].(map[string]any)
	require.Equal(t, []any{"shared-config"}, sel["names"], "same-named resources across namespaces must be deduplicated")
	require.Equal(t, map[string]any{"widgets.example.org/shared": "true"}, sel["labelSelector"].(map[string]any)["matchLabels"])

	// Collection assertions.
	col := objs[1]
	require.Equal(t, "catalog.kbind.io/v1alpha1", col.GetAPIVersion())
	require.Equal(t, "Collection", col.GetKind())
	require.Equal(t, "examples", col.GetName())
	colSpec := col.Object["spec"].(map[string]any)
	require.Equal(t, "examples", colSpec["title"])
	require.Equal(t, "Example services", colSpec["description"])
	exports := colSpec["exports"].([]any)
	require.Len(t, exports, 1, "duplicate template names must be deduplicated")
	require.Equal(t, "widgets", exports[0].(map[string]any)["name"])

	joinedWarnings := strings.Join(warnings, "\n")
	require.Contains(t, joinedWarnings, "spec.scope=Namespaced")
	require.Contains(t, joinedWarnings, "spec.schemaUpdatePolicy")
	require.Contains(t, joinedWarnings, "spec.namespaces")
	require.Contains(t, joinedWarnings, "core.kbind.io/exported=true")
	require.Contains(t, joinedWarnings, "skipping permissionClaim for secrets with JSONPath selector.references")
	require.Contains(t, joinedWarnings, "namedResources[].namespace")
	require.Contains(t, joinedWarnings, "apps/deployments")
	require.Contains(t, joinedWarnings, "FromProvider")
}

func TestMigratePermissionClaimSafetyAndCoalescing(t *testing.T) {
	input := `
apiVersion: kube-bind.io/v1alpha2
kind: APIServiceExportTemplate
metadata:
  name: coalesced
spec:
  resources:
    - group: example.org
      resource: widgets
  permissionClaims:
    - group: ""
      resource: configmaps
      selector:
        namedResources:
          - name: cm-a
          - name: cm-shared
    - group: ""
      resource: configmaps
      selector:
        namedResources:
          - name: cm-shared
          - name: cm-b
    - group: ""
      resource: configmaps
      selector:
        labelSelector:
          matchLabels:
            app: conflicting
    - group: ""
      resource: secrets
      selector:
        labelSelector:
          matchExpressions:
            - key: app
              operator: InvalidOp
              values: ["x"]
`

	out, warnings, err := migrateYAML([]byte(input), migrateOptions{})
	require.NoError(t, err)

	objs, err := kubeapply.DecodeYAML(out)
	require.NoError(t, err)
	require.Len(t, objs, 1)

	expSpec := objs[0].Object["spec"].(map[string]any)
	defaults := expSpec["defaults"].(map[string]any)
	related := defaults["relatedResources"].([]any)
	require.Len(t, related, 1, "names-only claims coalesce; conflicting labelSelector claim and invalid secrets selector are skipped")

	rel := related[0].(map[string]any)
	require.Equal(t, "configmaps", rel["resource"])
	sel := rel["selector"].(map[string]any)
	require.Equal(t, []any{"cm-a", "cm-shared", "cm-b"}, sel["names"])

	joined := strings.Join(warnings, "\n")
	require.Contains(t, joined, "skipping competing permissionClaim for configmaps")
	require.Contains(t, joined, "skipping permissionClaim for secrets: invalid labelSelector")
}

func TestMigrateAPIServiceBinding(t *testing.T) {
	input := `
apiVersion: kube-bind.io/v1alpha2
kind: APIServiceBinding
metadata:
  name: sheriffs
spec:
  kubeconfigSecretRef:
    namespace: kube-bind
    name: kubeconfig-xbm9b
    key: kubeconfig
status:
  boundSchemas:
    - group: wildwest.dev
      resource: sheriffs
  permissionClaims:
    - group: ""
      resource: secrets
      selector:
        labelSelector:
          matchLabels:
            app: sheriff
`

	t.Run("cluster-wide default", func(t *testing.T) {
		out, warnings, err := migrateYAML([]byte(input), migrateOptions{})
		require.NoError(t, err)

		objs, err := kubeapply.DecodeYAML(out)
		require.NoError(t, err)
		require.Len(t, objs, 2)

		conn := objs[0]
		require.Equal(t, "core.kbind.io/v1alpha1", conn.GetAPIVersion())
		require.Equal(t, "Connection", conn.GetKind())
		require.Equal(t, "sheriffs", conn.GetName())

		cb := objs[1]
		require.Equal(t, "core.kbind.io/v1alpha1", cb.GetAPIVersion())
		require.Equal(t, "ClusterBinding", cb.GetKind())
		require.Equal(t, "sheriffs", cb.GetName())
		require.Empty(t, cb.GetNamespace())

		cbSpec := cb.Object["spec"].(map[string]any)
		require.Equal(t, "sheriffs", cbSpec["connectionRef"].(map[string]any)["name"])
		apis := cbSpec["apis"].([]any)
		require.Len(t, apis, 1)
		require.Equal(t, "sheriffs.wildwest.dev", apis[0].(map[string]any)["name"])

		joined := strings.Join(warnings, "\n")
		require.Contains(t, joined, "kubectl label crd sheriffs.wildwest.dev core.kbind.io/exported=true --overwrite")
	})

	t.Run("namespaced binding", func(t *testing.T) {
		out, _, err := migrateYAML([]byte(input), migrateOptions{namespace: "team-a"})
		require.NoError(t, err)

		objs, err := kubeapply.DecodeYAML(out)
		require.NoError(t, err)
		require.Len(t, objs, 2)

		b := objs[1]
		require.Equal(t, "Binding", b.GetKind())
		require.Equal(t, "team-a", b.GetNamespace())
	})
}

func TestMigrateListAndUnsupportedKinds(t *testing.T) {
	input := `
apiVersion: v1
kind: List
items:
  - apiVersion: kube-bind.io/v1alpha2
    kind: APIServiceExport
    metadata:
      name: old-export
  - apiVersion: kube-bind.io/v1alpha2
    kind: BoundSchema
    metadata:
      name: old-schema
  - apiVersion: kube-bind.io/v1alpha2
    kind: ClusterBinding
    metadata:
      name: old-cluster-binding
  - apiVersion: kube-bind.io/v1alpha2
    kind: Collection
    metadata:
      name: databases
    spec:
      templates:
        - name: postgres
`
	out, warnings, err := migrateYAML([]byte(input), migrateOptions{})
	require.NoError(t, err)

	objs, err := kubeapply.DecodeYAML(out)
	require.NoError(t, err)
	require.Len(t, objs, 1)
	require.Equal(t, "Collection", objs[0].GetKind())
	require.Equal(t, "databases", objs[0].GetName())

	joined := strings.Join(warnings, "\n")
	require.Contains(t, joined, "skipping APIServiceExport")
	require.Contains(t, joined, "skipping BoundSchema")
	require.Contains(t, joined, "skipping 0.x ClusterBinding")
}

func TestMigrateCmdPrintsWarningsOnNoConvertibleObjects(t *testing.T) {
	input := `
apiVersion: kube-bind.io/v1alpha2
kind: APIServiceExport
metadata:
  name: legacy-export
`
	root := New()
	var stdout, stderr bytes.Buffer
	root.SetIn(strings.NewReader(input))
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs([]string{"migrate", "-f", "-"})

	err := root.Execute()
	require.Error(t, err)
	require.Contains(t, err.Error(), "no convertible 0.x kube-bind.io objects found")
	require.Empty(t, stdout.String())
	require.Contains(t, stderr.String(), "warning: skipping APIServiceExport \"legacy-export\"")
}

func TestMigrateCmdStdinAndOutputFile(t *testing.T) {
	input := `
apiVersion: kube-bind.io/v1alpha2
kind: APIServiceExportTemplate
metadata:
  name: widgets
spec:
  resources:
    - group: example.org
      resource: widgets
`
	outPath := filepath.Join(t.TempDir(), "migrated.yaml")

	root := New()
	var stdout, stderr bytes.Buffer
	root.SetIn(strings.NewReader(input))
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs([]string{"migrate", "-f", "-", "-o", outPath})

	require.NoError(t, root.Execute())
	require.Empty(t, stdout.String())
	require.Contains(t, stderr.String(), "warning:")

	written, err := os.ReadFile(outPath)
	require.NoError(t, err)
	require.Contains(t, string(written), "apiVersion: catalog.kbind.io/v1alpha1")
	require.Contains(t, string(written), "kind: Export")
}
