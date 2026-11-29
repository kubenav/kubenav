package apply

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"
)

func TestParseManifest(t *testing.T) {
	for _, tt := range []struct {
		name     string
		manifest string
		expected []string
	}{
		{
			name: "multiple yaml documents",
			manifest: `apiVersion: v1
kind: Namespace
metadata:
  name: example
---
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: example
  namespace: example
`,
			expected: []string{"v1/Namespace//example", "v1/ConfigMap/example/example"},
		},
		{
			name: "yaml list",
			manifest: `apiVersion: v1
kind: List
items:
  - apiVersion: v1
    kind: ConfigMap
    metadata:
      name: first
  - apiVersion: v1
    kind: ConfigMap
    metadata:
      name: second
`,
			expected: []string{"v1/ConfigMap//first", "v1/ConfigMap//second"},
		},
		{
			name: "multiple json objects",
			manifest: `{"apiVersion": "v1", "kind": "ConfigMap", "metadata": {"name": "first"}}
{"apiVersion": "v1", "kind": "ConfigMap", "metadata": {"name": "second"}}`,
			expected: []string{"v1/ConfigMap//first", "v1/ConfigMap//second"},
		},
		{
			name: "json array",
			manifest: `[
  {"apiVersion": "v1", "kind": "ConfigMap", "metadata": {"name": "first"}},
  {"apiVersion": "v1", "kind": "ConfigMap", "metadata": {"name": "second"}}
]`,
			expected: []string{"v1/ConfigMap//first", "v1/ConfigMap//second"},
		},
		{
			name:     "json list",
			manifest: `{"apiVersion": "v1", "kind": "List", "items": [{"apiVersion": "v1", "kind": "ConfigMap", "metadata": {"name": "first"}}]}`,
			expected: []string{"v1/ConfigMap//first"},
		},
		{
			name:     "empty manifest",
			manifest: "",
			expected: nil,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			objects, err := ParseManifest(tt.manifest)
			if err != nil {
				t.Fatalf("ParseManifest() returned an error: %v", err)
			}

			if actual := keys(objects); strings.Join(actual, ",") != strings.Join(tt.expected, ",") {
				t.Fatalf("ParseManifest() returned %v, expected %v", actual, tt.expected)
			}
		})
	}
}

func TestParseManifestInvalid(t *testing.T) {
	for _, manifest := range []string{
		"apiVersion: v1\nkind: [",
		"just a string",
	} {
		if _, err := ParseManifest(manifest); err == nil {
			t.Fatalf("ParseManifest(%q) returned no error", manifest)
		}
	}
}

func TestSortObjects(t *testing.T) {
	objects := []*unstructured.Unstructured{
		newObject("v1", "ConfigMap", "example", "first"),
		newObject("apiextensions.k8s.io/v1", "CustomResourceDefinition", "", "examples.example.com"),
		newObject("example.com/v1", "Example", "example", "example"),
		newObject("v1", "Namespace", "", "example"),
		newObject("v1", "ConfigMap", "example", "second"),
	}

	expected := []string{
		"v1/Namespace//example",
		"apiextensions.k8s.io/v1/CustomResourceDefinition//examples.example.com",
		"v1/ConfigMap/example/first",
		"example.com/v1/Example/example/example",
		"v1/ConfigMap/example/second",
	}

	if actual := keys(SortObjects(objects)); strings.Join(actual, ",") != strings.Join(expected, ",") {
		t.Fatalf("SortObjects() returned %v, expected %v", actual, expected)
	}
}

func TestSanitize(t *testing.T) {
	objects, err := ParseManifest(`apiVersion: v1
kind: ConfigMap
metadata:
  name: example
  namespace: default
  uid: 1d4c2f9e-0000-0000-0000-000000000000
  resourceVersion: "123"
  generation: 1
  creationTimestamp: "2026-01-01T00:00:00Z"
  managedFields:
    - manager: kubectl
      operation: Apply
  labels:
    app: example
data:
  key: value
status:
  phase: Active
`)
	if err != nil {
		t.Fatalf("ParseManifest() returned an error: %v", err)
	}

	object := objects[0]
	sanitize(object)

	metadata := object.Object["metadata"].(map[string]any)
	for _, field := range []string{"uid", "resourceVersion", "generation", "creationTimestamp", "managedFields"} {
		if _, ok := metadata[field]; ok {
			t.Fatalf("sanitize() did not remove metadata.%s", field)
		}
	}
	if _, ok := object.Object["status"]; ok {
		t.Fatal("sanitize() did not remove status")
	}
	if object.GetLabels()["app"] != "example" || object.Object["data"] == nil {
		t.Fatal("sanitize() removed user defined fields")
	}
}

func TestApply(t *testing.T) {
	ctx := context.Background()

	existing := newObject("v1", "ConfigMap", "default", "existing")
	existing.SetResourceVersion("1")
	unchanged := newObject("v1", "ConfigMap", "default", "unchanged")
	unchanged.SetResourceVersion("1")

	mapper := newFakeMapper()
	client := newFakeDynamicClient(existing, unchanged)

	applier := &Applier{mapper: mapper, client: client}

	objects, err := ParseManifest(`apiVersion: v1
kind: ConfigMap
metadata:
  name: new
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: existing
data:
  key: changed
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: unchanged
---
apiVersion: v1
kind: Namespace
metadata:
  name: example
  namespace: ignored
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: conflict
---
apiVersion: example.com/v1
kind: Unknown
metadata:
  name: unknown
---
apiVersion: v1
kind: ConfigMap
metadata:
  namespace: default
`)
	if err != nil {
		t.Fatalf("ParseManifest() returned an error: %v", err)
	}

	results := applier.Apply(ctx, "", objects, Options{})

	expected := []string{
		"Namespace//example=created",
		"ConfigMap/default/new=created",
		"ConfigMap/default/existing=configured",
		"ConfigMap/default/unchanged=unchanged",
		"ConfigMap/default/conflict=failed",
		"Unknown//unknown=failed",
		"ConfigMap/default/=failed",
	}
	if actual := resultKeys(results); strings.Join(actual, ",") != strings.Join(expected, ",") {
		t.Fatalf("Apply() returned %v, expected %v", actual, expected)
	}

	if !strings.Contains(results[4].Error, "use force") {
		t.Fatalf("Apply() returned error %q for a conflict, expected a hint to use force", results[4].Error)
	}
	if !strings.Contains(results[6].Error, "metadata.name must be set") {
		t.Fatalf("Apply() returned error %q for a resource without name", results[6].Error)
	}

	for _, action := range client.Actions() {
		patch, ok := action.(k8stesting.PatchActionImpl)
		if !ok {
			continue
		}
		if patch.GetPatchType() != "application/apply-patch+yaml" {
			t.Fatalf("Apply() used patch type %q, expected server-side apply", patch.GetPatchType())
		}
		if patch.PatchOptions.FieldManager != FieldManager {
			t.Fatalf("Apply() used field manager %q, expected %q", patch.PatchOptions.FieldManager, FieldManager)
		}
		if patch.GetResource().Resource == "namespaces" && patch.GetNamespace() != "" {
			t.Fatalf("Apply() applied a cluster scoped resource in namespace %q", patch.GetNamespace())
		}
	}
}

func TestApplyDryRunAndForce(t *testing.T) {
	ctx := context.Background()

	existing := newObject("v1", "ConfigMap", "example", "existing")
	existing.SetResourceVersion("1")

	client := newFakeDynamicClient(existing)
	applier := &Applier{mapper: newFakeMapper(), client: client}

	objects := []*unstructured.Unstructured{
		newObject("v1", "ConfigMap", "", "existing"),
		newObject("v1", "ConfigMap", "", "conflict"),
	}

	results := applier.Apply(ctx, "example", objects, Options{DryRun: true, Force: true})

	expected := []string{"ConfigMap/example/existing=configured", "ConfigMap/example/conflict=created"}
	if actual := resultKeys(results); strings.Join(actual, ",") != strings.Join(expected, ",") {
		t.Fatalf("Apply() returned %v, expected %v", actual, expected)
	}

	for _, action := range client.Actions() {
		if patch, ok := action.(k8stesting.PatchActionImpl); ok {
			if len(patch.PatchOptions.DryRun) != 1 || patch.PatchOptions.DryRun[0] != "All" {
				t.Fatalf("Apply() used dry run %v, expected [All]", patch.PatchOptions.DryRun)
			}
			if patch.PatchOptions.Force == nil || !*patch.PatchOptions.Force {
				t.Fatal("Apply() did not set force")
			}
		}
	}
}

func TestApplyCRD(t *testing.T) {
	ctx := context.Background()

	mapper := newFakeMapper()
	applier := &Applier{mapper: mapper, client: newFakeDynamicClient(), crdRetries: 3, crdRetryInterval: time.Millisecond}

	// The custom resource is only known by the mapper after the mapper was
	// reset twice, to simulate that the API server needs some time to serve
	// the new CRD.
	mapper.onReset = func(resets int) {
		if resets == 2 {
			mapper.add(schema.GroupVersionKind{Group: "example.com", Version: "v1", Kind: "Example"}, "examples", meta.RESTScopeNamespace)
		}
	}

	objects := []*unstructured.Unstructured{
		newObject("example.com/v1", "Example", "", "example"),
		newObject("apiextensions.k8s.io/v1", "CustomResourceDefinition", "", "examples.example.com"),
	}

	results := applier.Apply(ctx, "default", objects, Options{})

	expected := []string{"CustomResourceDefinition//examples.example.com=created", "Example/default/example=created"}
	if actual := resultKeys(results); strings.Join(actual, ",") != strings.Join(expected, ",") {
		t.Fatalf("Apply() returned %v, expected %v", actual, expected)
	}
}

func TestApplyDryRunHints(t *testing.T) {
	ctx := context.Background()

	client := newFakeDynamicClient()
	client.PrependReactor("patch", "configmaps", func(action k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewNotFound(schema.GroupResource{Resource: "namespaces"}, action.GetNamespace())
	})
	applier := &Applier{mapper: newFakeMapper(), client: client}

	crd := newObject("apiextensions.k8s.io/v1", "CustomResourceDefinition", "", "examples.example.com")
	crd.Object["spec"] = map[string]any{"group": "example.com", "names": map[string]any{"kind": "Example"}}

	objects := []*unstructured.Unstructured{
		newObject("v1", "Namespace", "", "example"),
		crd,
		newObject("v1", "ConfigMap", "example", "example"),
		newObject("example.com/v1", "Example", "example", "example"),
		newObject("v1", "ConfigMap", "other", "other"),
	}

	results := applier.Apply(ctx, "default", objects, Options{DryRun: true})

	if !strings.Contains(results[2].Error, "the Namespace is part of the manifest") {
		t.Fatalf("Apply() returned error %q, expected a hint for the namespace", results[2].Error)
	}
	if !strings.Contains(results[3].Error, "the CustomResourceDefinition is part of the manifest") {
		t.Fatalf("Apply() returned error %q, expected a hint for the CRD", results[3].Error)
	}
	if strings.Contains(results[4].Error, "part of the manifest") {
		t.Fatalf("Apply() returned error %q, expected no hint", results[4].Error)
	}
}

type fakeMapper struct {
	*meta.DefaultRESTMapper
	resets  int
	onReset func(resets int)
}

func newFakeMapper() *fakeMapper {
	mapper := &fakeMapper{DefaultRESTMapper: meta.NewDefaultRESTMapper(nil)}
	mapper.add(schema.GroupVersionKind{Version: "v1", Kind: "Namespace"}, "namespaces", meta.RESTScopeRoot)
	mapper.add(schema.GroupVersionKind{Version: "v1", Kind: "ConfigMap"}, "configmaps", meta.RESTScopeNamespace)
	mapper.add(schema.GroupVersionKind{Group: "apiextensions.k8s.io", Version: "v1", Kind: "CustomResourceDefinition"}, "customresourcedefinitions", meta.RESTScopeRoot)
	return mapper
}

func (m *fakeMapper) add(gvk schema.GroupVersionKind, plural string, scope meta.RESTScope) {
	m.AddSpecific(gvk, gvk.GroupVersion().WithResource(plural), gvk.GroupVersion().WithResource(strings.ToLower(gvk.Kind)), scope)
}

func (m *fakeMapper) RESTMappingWithContext(_ context.Context, gk schema.GroupKind, versions ...string) (*meta.RESTMapping, error) {
	return m.RESTMapping(gk, versions...)
}

func (m *fakeMapper) ResetWithContext(_ context.Context) {
	m.resets++
	if m.onReset != nil {
		m.onReset(m.resets)
	}
}

// newFakeDynamicClient returns a fake dynamic client, which simulates the
// server-side apply: Applying a resource named "conflict" returns a conflict
// error (unless force is set), applying a resource named "unchanged" returns
// the existing resource version and all other resources get a new resource
// version.
func newFakeDynamicClient(objects ...runtime.Object) *dynamicfake.FakeDynamicClient {
	client := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		{Version: "v1", Resource: "namespaces"}:                                               "NamespaceList",
		{Version: "v1", Resource: "configmaps"}:                                               "ConfigMapList",
		{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"}: "CustomResourceDefinitionList",
		{Group: "example.com", Version: "v1", Resource: "examples"}:                           "ExampleList",
	}, objects...)

	client.PrependReactor("patch", "*", func(action k8stesting.Action) (bool, runtime.Object, error) {
		patch := action.(k8stesting.PatchActionImpl)

		if patch.GetName() == "conflict" && (patch.PatchOptions.Force == nil || !*patch.PatchOptions.Force) {
			return true, nil, apierrors.NewConflict(patch.GetResource().GroupResource(), patch.GetName(), fmt.Errorf("conflict with \"kubectl\""))
		}

		object := &unstructured.Unstructured{}
		if err := object.UnmarshalJSON(patch.GetPatch()); err != nil {
			return true, nil, err
		}

		object.SetResourceVersion("2")
		if patch.GetName() == "unchanged" {
			object.SetResourceVersion("1")
		}

		return true, object, nil
	})

	return client
}

func newObject(apiVersion, kind, namespace, name string) *unstructured.Unstructured {
	object := &unstructured.Unstructured{}
	object.SetAPIVersion(apiVersion)
	object.SetKind(kind)
	object.SetNamespace(namespace)
	object.SetName(name)
	return object
}

func keys(objects []*unstructured.Unstructured) []string {
	var keys []string
	for _, object := range objects {
		keys = append(keys, fmt.Sprintf("%s/%s/%s/%s", object.GetAPIVersion(), object.GetKind(), object.GetNamespace(), object.GetName()))
	}
	return keys
}

func resultKeys(results []Result) []string {
	var keys []string
	for _, result := range results {
		keys = append(keys, fmt.Sprintf("%s/%s/%s=%s", result.Kind, result.Namespace, result.Name, result.Status))
	}
	return keys
}
