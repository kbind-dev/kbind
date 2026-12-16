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
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	catalogv1alpha1 "github.com/kbind-dev/kbind/sdk/v2/apis/catalog/v1alpha1"
	corev1alpha1 "github.com/kbind-dev/kbind/sdk/v2/apis/core/v1alpha1"
	"github.com/kbind-dev/kbind/v2/pkg/kubeapply"
)

const legacyGroupPrefix = "kube-bind.io/"

type migrateOptions struct {
	namespace string
}

// newMigrateCmd converts 0.x kube-bind.io YAML manifests into v2 kbind.io
// manifests offline, printing warnings to stderr for fields that have no
// direct v2 equivalent.
func newMigrateCmd() *cobra.Command {
	var (
		filenames []string
		output    string
		opts      migrateOptions
	)

	cmd := &cobra.Command{
		Use:   "migrate -f <file|->",
		Short: "Convert 0.x kube-bind.io YAML manifests to v2 kbind.io manifests",
		Long: `Migrate reads 0.x kube-bind.io YAML manifests from files or stdin and outputs
equivalent v2 kbind.io manifests. Warnings about manual follow-up steps or
unsupported 0.x features are written to stderr so stdout stays valid YAML.

Supported conversions:
  APIServiceExportTemplate -> catalog.kbind.io/v1alpha1 Export
  Collection               -> catalog.kbind.io/v1alpha1 Collection
  APIServiceBinding        -> core.kbind.io/v1alpha1 Connection + ClusterBinding (or Binding with --namespace)

  kubectl bind migrate -f old-catalog.yaml
  kubectl bind migrate -f old-catalog.yaml -o v2-catalog.yaml
  kubectl get apiserviceexporttemplates -o yaml | kubectl bind migrate -f -`,
		Args: cobra.NoArgs,
	}

	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		if len(filenames) == 0 {
			return fmt.Errorf("at least one -f/--filename is required (use - for stdin)")
		}

		var combined bytes.Buffer
		for _, f := range filenames {
			data, err := readInput(f, cmd.InOrStdin())
			if err != nil {
				return err
			}
			if combined.Len() > 0 {
				combined.WriteString("\n---\n")
			}
			combined.Write(data)
		}

		out, warnings, err := migrateYAML(combined.Bytes(), opts)
		for _, w := range warnings {
			fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", w)
		}
		if err != nil {
			return err
		}

		if output != "" {
			if err := os.WriteFile(output, out, 0o600); err != nil {
				return fmt.Errorf("writing %s: %w", output, err)
			}
			return nil
		}
		_, err = cmd.OutOrStdout().Write(out)
		return err
	}

	cmd.Flags().StringSliceVarP(&filenames, "filename", "f", nil, "0.x YAML file(s) to migrate (use - for stdin)")
	cmd.Flags().StringVarP(&output, "output", "o", "", "write migrated YAML to file instead of stdout")
	cmd.Flags().StringVarP(&opts.namespace, "namespace", "n", "", "emit a namespaced Binding instead of ClusterBinding when converting APIServiceBinding")
	return cmd
}

func readInput(path string, stdin io.Reader) ([]byte, error) {
	if path == "-" {
		data, err := io.ReadAll(stdin)
		if err != nil {
			return nil, fmt.Errorf("reading stdin: %w", err)
		}
		return data, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	return data, nil
}

// migrateYAML converts a multi-document 0.x YAML stream into v2 YAML documents
// and returns any migration warnings.
func migrateYAML(data []byte, opts migrateOptions) ([]byte, []string, error) {
	rawObjs, err := kubeapply.DecodeYAML(data)
	if err != nil {
		return nil, nil, err
	}
	objs, err := flattenObjects(rawObjs)
	if err != nil {
		return nil, nil, err
	}

	var (
		docs     [][]byte
		warnings []string
	)
	for _, obj := range objs {
		converted, ws, err := convertObject(obj, opts)
		if err != nil {
			return nil, nil, err
		}
		docs = append(docs, converted...)
		warnings = append(warnings, ws...)
	}

	if len(docs) == 0 {
		return nil, warnings, fmt.Errorf("no convertible 0.x kube-bind.io objects found")
	}

	return bytes.Join(docs, []byte("---\n")), warnings, nil
}

// flattenObjects unwraps Kubernetes List objects (e.g. from `kubectl get -o yaml`).
func flattenObjects(objs []*unstructured.Unstructured) ([]*unstructured.Unstructured, error) {
	var out []*unstructured.Unstructured
	for _, obj := range objs {
		if !obj.IsList() {
			out = append(out, obj)
			continue
		}
		items, _, err := unstructured.NestedSlice(obj.Object, "items")
		if err != nil {
			return nil, fmt.Errorf("reading list items: %w", err)
		}
		for _, raw := range items {
			if m, ok := raw.(map[string]any); ok {
				out = append(out, &unstructured.Unstructured{Object: m})
			}
		}
	}
	return out, nil
}

func convertObject(obj *unstructured.Unstructured, opts migrateOptions) ([][]byte, []string, error) {
	apiVersion := obj.GetAPIVersion()
	kind := obj.GetKind()
	name := obj.GetName()

	if !strings.HasPrefix(apiVersion, legacyGroupPrefix) {
		return nil, []string{fmt.Sprintf("skipping %s %q (apiVersion %q is not kube-bind.io/*)", kind, name, apiVersion)}, nil
	}

	switch kind {
	case "APIServiceExportTemplate":
		return convertExportTemplate(obj)
	case "Collection":
		return convertCollection(obj)
	case "APIServiceBinding":
		return convertAPIServiceBinding(obj, opts)
	case "APIServiceExport":
		return nil, []string{fmt.Sprintf("skipping APIServiceExport %q: v2 replaces per-consumer exports with provider CRD labels (%s=true) and optional iam.kbind.io/v1alpha1 Grants", name, corev1alpha1.LabelExported)}, nil
	case "APIServiceExportRequest":
		return nil, []string{fmt.Sprintf("skipping APIServiceExportRequest %q: v2 replaces bind-request CRDs with HTTP /api/bind bundle pickup", name)}, nil
	case "BoundSchema":
		return nil, []string{fmt.Sprintf("skipping BoundSchema %q: v2 core pulls CRDs directly or synthesizes them from OpenAPI", name)}, nil
	case "APIServiceNamespace":
		return nil, []string{fmt.Sprintf("skipping APIServiceNamespace %q: stock v2 core uses identity mapping without provider namespace remapping", name)}, nil
	case "ClusterBinding":
		return nil, []string{fmt.Sprintf("skipping 0.x ClusterBinding %q: provider-side ClusterBindings are replaced by iam.kbind.io/v1alpha1 Grants (v2 core.kbind.io ClusterBinding is a consumer-side object)", name)}, nil
	default:
		return nil, []string{fmt.Sprintf("skipping unsupported kube-bind.io kind %s %q", kind, name)}, nil
	}
}

func convertExportTemplate(obj *unstructured.Unstructured) ([][]byte, []string, error) {
	name := obj.GetName()
	var warnings []string

	description, _, _ := unstructured.NestedString(obj.Object, "spec", "description")
	scope, _, _ := unstructured.NestedString(obj.Object, "spec", "scope")
	if scope == "Namespaced" {
		warnings = append(warnings, fmt.Sprintf("APIServiceExportTemplate %q: spec.scope=Namespaced isolation has no equivalent in stock v2 core (identity mapping only)", name))
	}

	schemaUpdatePolicy, _, _ := unstructured.NestedString(obj.Object, "spec", "schemaUpdatePolicy")
	if schemaUpdatePolicy != "" {
		warnings = append(warnings, fmt.Sprintf("APIServiceExportTemplate %q: spec.schemaUpdatePolicy=%q is now configured on the consumer Connection.spec.schema.updatePolicy (Always or Once)", name, schemaUpdatePolicy))
	}

	namespaces, _, _ := unstructured.NestedSlice(obj.Object, "spec", "namespaces")
	if len(namespaces) > 0 {
		warnings = append(warnings, fmt.Sprintf("APIServiceExportTemplate %q: spec.namespaces (%d entries) is not bootstrapped by v2 Exports; create namespaces directly or rely on identity mapping", name, len(namespaces)))
	}

	resources, _, err := unstructured.NestedSlice(obj.Object, "spec", "resources")
	if err != nil {
		return nil, nil, fmt.Errorf("APIServiceExportTemplate %q: reading spec.resources: %w", name, err)
	}

	apis, apiWarnings := extractAPIRefs(resources, fmt.Sprintf("APIServiceExportTemplate %q", name), true)
	warnings = append(warnings, apiWarnings...)
	if len(apis) == 0 {
		return nil, warnings, fmt.Errorf("APIServiceExportTemplate %q has no exportable CRD resources", name)
	}

	rawClaims, _, _ := unstructured.NestedSlice(obj.Object, "spec", "permissionClaims")
	related, claimWarnings := convertPermissionClaims(fmt.Sprintf("APIServiceExportTemplate %q", name), rawClaims)
	warnings = append(warnings, claimWarnings...)

	export := catalogv1alpha1.Export{
		TypeMeta: metav1.TypeMeta{
			APIVersion: catalogv1alpha1.GroupVersion.String(),
			Kind:       "Export",
		},
		ObjectMeta: cleanObjectMeta(obj, ""),
		Spec: catalogv1alpha1.ExportSpec{
			Title:       name,
			Description: description,
			APIs:        apis,
			Defaults: catalogv1alpha1.BindingDefaults{
				ConflictPolicy:   corev1alpha1.ConflictPolicyFail,
				RelatedResources: related,
			},
		},
	}

	out, err := marshalCleanYAML(export)
	if err != nil {
		return nil, nil, err
	}
	return [][]byte{out}, warnings, nil
}

func convertCollection(obj *unstructured.Unstructured) ([][]byte, []string, error) {
	name := obj.GetName()
	description, _, _ := unstructured.NestedString(obj.Object, "spec", "description")

	templates, _, err := unstructured.NestedSlice(obj.Object, "spec", "templates")
	if err != nil {
		return nil, nil, fmt.Errorf("collection %q: reading spec.templates: %w", name, err)
	}

	var (
		exports []catalogv1alpha1.ExportRef
		seen    = make(map[string]struct{})
	)
	for _, raw := range templates {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		tName, _, _ := unstructured.NestedString(m, "name")
		if tName == "" {
			continue
		}
		if _, dup := seen[tName]; dup {
			continue
		}
		seen[tName] = struct{}{}
		exports = append(exports, catalogv1alpha1.ExportRef{Name: tName})
	}
	if len(exports) == 0 {
		return nil, nil, fmt.Errorf("collection %q has no spec.templates entries", name)
	}

	col := catalogv1alpha1.Collection{
		TypeMeta: metav1.TypeMeta{
			APIVersion: catalogv1alpha1.GroupVersion.String(),
			Kind:       "Collection",
		},
		ObjectMeta: cleanObjectMeta(obj, ""),
		Spec: catalogv1alpha1.CollectionSpec{
			Title:       name,
			Description: description,
			Exports:     exports,
		},
	}

	out, err := marshalCleanYAML(col)
	if err != nil {
		return nil, nil, err
	}
	return [][]byte{out}, nil, nil
}

func convertAPIServiceBinding(obj *unstructured.Unstructured, opts migrateOptions) ([][]byte, []string, error) {
	name := obj.GetName()
	var warnings []string

	secretNS, _, _ := unstructured.NestedString(obj.Object, "spec", "kubeconfigSecretRef", "namespace")
	secretName, _, _ := unstructured.NestedString(obj.Object, "spec", "kubeconfigSecretRef", "name")
	secretKey, _, _ := unstructured.NestedString(obj.Object, "spec", "kubeconfigSecretRef", "key")
	if secretNS == "" || secretName == "" {
		return nil, nil, fmt.Errorf("APIServiceBinding %q is missing spec.kubeconfigSecretRef.namespace or name", name)
	}
	if secretKey == "" {
		secretKey = "kubeconfig"
	}

	conn := corev1alpha1.Connection{
		TypeMeta: metav1.TypeMeta{
			APIVersion: corev1alpha1.GroupVersion.String(),
			Kind:       "Connection",
		},
		ObjectMeta: cleanObjectMeta(obj, ""),
		Spec: corev1alpha1.ConnectionSpec{
			KubeconfigSecretRef: corev1alpha1.SecretKeyRef{
				Namespace: secretNS,
				Name:      secretName,
				Key:       secretKey,
			},
			Schema: corev1alpha1.SchemaPolicy{
				Source:       corev1alpha1.SchemaSourceCRD,
				PullPolicy:   corev1alpha1.PullPolicyBound,
				UpdatePolicy: corev1alpha1.UpdatePolicyAlways,
			},
		},
	}

	boundSchemas, _, _ := unstructured.NestedSlice(obj.Object, "status", "boundSchemas")
	apis, apiWarnings := extractAPIRefs(boundSchemas, fmt.Sprintf("APIServiceBinding %q", name), true)
	warnings = append(warnings, apiWarnings...)
	if len(apis) == 0 {
		warnings = append(warnings, fmt.Sprintf("APIServiceBinding %q: status.boundSchemas was empty; populate spec.apis (<plural>.<group>) manually on the generated binding", name))
	}

	rawClaims, _, _ := unstructured.NestedSlice(obj.Object, "status", "permissionClaims")
	related, claimWarnings := convertPermissionClaims(fmt.Sprintf("APIServiceBinding %q", name), rawClaims)
	warnings = append(warnings, claimWarnings...)

	spec := corev1alpha1.BindingSpec{
		ConnectionRef:    corev1alpha1.ConnectionRef{Name: name},
		APIs:             apis,
		ConflictPolicy:   corev1alpha1.ConflictPolicyFail,
		RelatedResources: related,
	}

	connYAML, err := marshalCleanYAML(conn)
	if err != nil {
		return nil, nil, err
	}
	bindingYAML, err := marshalCleanYAML(newBindingObject(cleanObjectMeta(obj, opts.namespace), spec))
	if err != nil {
		return nil, nil, err
	}

	return [][]byte{connYAML, bindingYAML}, warnings, nil
}

func newBindingObject(meta metav1.ObjectMeta, spec corev1alpha1.BindingSpec) any {
	if meta.Namespace != "" {
		return corev1alpha1.Binding{
			TypeMeta:   metav1.TypeMeta{APIVersion: corev1alpha1.GroupVersion.String(), Kind: "Binding"},
			ObjectMeta: meta,
			Spec:       spec,
		}
	}
	return corev1alpha1.ClusterBinding{
		TypeMeta:   metav1.TypeMeta{APIVersion: corev1alpha1.GroupVersion.String(), Kind: "ClusterBinding"},
		ObjectMeta: meta,
		Spec:       spec,
	}
}

func extractAPIRefs(entries []any, source string, warnExportLabel bool) ([]corev1alpha1.APIRef, []string) {
	var (
		apis     []corev1alpha1.APIRef
		warnings []string
		seen     = make(map[string]struct{})
	)
	for _, raw := range entries {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		group, _, _ := unstructured.NestedString(m, "group")
		resource, _, _ := unstructured.NestedString(m, "resource")
		if resource == "" {
			continue
		}
		if group == "" {
			if source != "" {
				warnings = append(warnings, fmt.Sprintf("%s: skipping core resource %q (v2 only exports CRDs as <plural>.<group>)", source, resource))
			}
			continue
		}
		apiName := resource + "." + group
		if _, dup := seen[apiName]; dup {
			continue
		}
		seen[apiName] = struct{}{}
		apis = append(apis, corev1alpha1.APIRef{Name: apiName})
		if warnExportLabel && source != "" {
			warnings = append(warnings, fmt.Sprintf("%s: remember to label provider CRD: kubectl label crd %s %s=true --overwrite", source, apiName, corev1alpha1.LabelExported))
		}
	}
	return apis, warnings
}

func convertPermissionClaims(source string, rawClaims []any) ([]corev1alpha1.RelatedResource, []string) {
	var (
		related    []corev1alpha1.RelatedResource
		warnings   []string
		byResource = make(map[string]int)
	)
	for _, raw := range rawClaims {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		group, _, _ := unstructured.NestedString(m, "group")
		resource, _, _ := unstructured.NestedString(m, "resource")
		if group == "core" {
			group = ""
		}
		if group != "" || (resource != "secrets" && resource != "configmaps") {
			warnings = append(warnings, fmt.Sprintf("%s: skipping permissionClaim for %s/%s (v2 relatedResources only supports core secrets and configmaps)", source, group, resource))
			continue
		}

		// Skip claims using JSONPath selector.references: dropping them would
		// widen the selector and risk exposing unintended Secrets or ConfigMaps.
		if refs, found, _ := unstructured.NestedSlice(m, "selector", "references"); found && len(refs) > 0 {
			warnings = append(warnings, fmt.Sprintf("%s: skipping permissionClaim for %s with JSONPath selector.references (%d entries); replace manually with labelSelector or names", source, resource, len(refs)))
			continue
		}

		sel := &corev1alpha1.RelatedResourceSelector{}
		hasSelector := false

		if rawLS, found, _ := unstructured.NestedMap(m, "selector", "labelSelector"); found && len(rawLS) > 0 {
			ls, err := mapToLabelSelector(rawLS)
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("%s: skipping permissionClaim for %s: invalid labelSelector: %v", source, resource, err))
				continue
			}
			sel.LabelSelector = ls
			hasSelector = true
		}

		if namedList, found, _ := unstructured.NestedSlice(m, "selector", "namedResources"); found && len(namedList) > 0 {
			hasNS := false
			seenNames := make(map[string]struct{})
			for _, nr := range namedList {
				nm, ok := nr.(map[string]any)
				if !ok {
					continue
				}
				n, _, _ := unstructured.NestedString(nm, "name")
				ns, _, _ := unstructured.NestedString(nm, "namespace")
				if ns != "" {
					hasNS = true
				}
				if n == "" {
					continue
				}
				if _, dup := seenNames[n]; dup {
					continue
				}
				seenNames[n] = struct{}{}
				sel.Names = append(sel.Names, n)
				hasSelector = true
			}
			if hasNS {
				warnings = append(warnings, fmt.Sprintf("%s: permissionClaim for %s used namedResources[].namespace; v2 relatedResources.selector.names matches by name without per-entry namespace scoping", source, resource))
			}
		}

		if !hasSelector {
			sel = nil
			warnings = append(warnings, fmt.Sprintf("%s: permissionClaim for %s produced an unrestricted relatedResource selector; add an explicit labelSelector or names before applying", source, resource))
		}

		if idx, exists := byResource[resource]; exists {
			existing := &related[idx]
			if existing.Selector != nil && existing.Selector.LabelSelector == nil &&
				sel != nil && sel.LabelSelector == nil && len(sel.Names) > 0 {
				existing.Selector.Names = appendUniqueStrings(existing.Selector.Names, sel.Names)
				continue
			}
			warnings = append(warnings, fmt.Sprintf("%s: skipping competing permissionClaim for %s; multiple relatedResources rules for the same resource delete each other's synced copies in v2 — combine into a single selector manually", source, resource))
			continue
		}

		warnings = append(warnings, fmt.Sprintf("%s: defaulted relatedResource %s direction to FromProvider; verify whether FromConsumer is needed instead", source, resource))

		byResource[resource] = len(related)
		related = append(related, corev1alpha1.RelatedResource{
			Group:     "",
			Resource:  resource,
			Direction: corev1alpha1.FromProvider,
			Selector:  sel,
		})
	}
	return related, warnings
}

func appendUniqueStrings(dst, src []string) []string {
	seen := make(map[string]struct{}, len(dst))
	for _, s := range dst {
		seen[s] = struct{}{}
	}
	for _, s := range src {
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		dst = append(dst, s)
	}
	return dst
}

func mapToLabelSelector(raw map[string]any) (*metav1.LabelSelector, error) {
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var ls metav1.LabelSelector
	if err := json.Unmarshal(b, &ls); err != nil {
		return nil, err
	}
	if _, err := metav1.LabelSelectorAsSelector(&ls); err != nil {
		return nil, err
	}
	return &ls, nil
}

func cleanObjectMeta(obj *unstructured.Unstructured, namespace string) metav1.ObjectMeta {
	meta := metav1.ObjectMeta{
		Name:      obj.GetName(),
		Namespace: namespace,
	}
	if labels := obj.GetLabels(); len(labels) > 0 {
		meta.Labels = labels
	}
	if anns := obj.GetAnnotations(); len(anns) > 0 {
		cleaned := make(map[string]string, len(anns))
		for k, v := range anns {
			if k == "kubectl.kubernetes.io/last-applied-configuration" {
				continue
			}
			cleaned[k] = v
		}
		if len(cleaned) > 0 {
			meta.Annotations = cleaned
		}
	}
	return meta
}

// marshalCleanYAML marshals a typed SDK object to YAML and strips empty
// metadata.creationTimestamp and status fields produced by Go struct tags.
func marshalCleanYAML(obj any) ([]byte, error) {
	raw, err := json.Marshal(obj)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	if meta, ok := m["metadata"].(map[string]any); ok {
		delete(meta, "creationTimestamp")
	}
	if status, ok := m["status"].(map[string]any); ok && len(status) == 0 {
		delete(m, "status")
	}
	return yaml.Marshal(m)
}
