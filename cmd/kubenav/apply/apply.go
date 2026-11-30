// Package apply implements the server-side apply of a manifest, which can
// contain multiple Kubernetes resources, similar to "kubectl apply
// --server-side -f <file>".
package apply

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
)

const (
	// FieldManager is the name of the field manager, which is used for the
	// server-side apply.
	FieldManager = "kubenav"

	// StatusCreated, StatusConfigured, StatusUnchanged and StatusFailed are the
	// possible values for the status of an applied resource.
	StatusCreated    = "created"
	StatusConfigured = "configured"
	StatusUnchanged  = "unchanged"
	StatusFailed     = "failed"
)

// Options are the options for the server-side apply. If "DryRun" is true, the
// resources are only validated by the API server, but not persisted. If
// "Force" is true, conflicts with other field managers are ignored and the
// ownership of the conflicting fields is taken.
type Options struct {
	DryRun bool `json:"dryRun"`
	Force  bool `json:"force"`
}

// Result is the result of the server-side apply for a single resource.
type Result struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Namespace  string `json:"namespace"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Error      string `json:"error,omitempty"`
}

// Mapper is the interface, which is used to get the REST mapping for a
// resource. The mapper must be resettable, so that we can discover the
// resources for CRDs, which were created during the apply.
type Mapper interface {
	RESTMappingWithContext(ctx context.Context, gk schema.GroupKind, versions ...string) (*meta.RESTMapping, error)
	ResetWithContext(ctx context.Context)
}

// Applier applies a list of resources via server-side apply.
type Applier struct {
	mapper Mapper
	client dynamic.Interface

	// crdRetries and crdRetryInterval define how often and in which interval
	// we try to get the REST mapping for a resource, when a CRD was applied
	// before, because it can take some time until the API server serves a new
	// CRD.
	crdRetries       int
	crdRetryInterval time.Duration
}

// NewApplier returns a new Applier for the given rest config.
func NewApplier(restConfig *rest.Config) (*Applier, error) {
	discoveryClient, err := discovery.NewDiscoveryClientForConfig(restConfig)
	if err != nil {
		return nil, err
	}

	dynamicClient, err := dynamic.NewForConfig(restConfig)
	if err != nil {
		return nil, err
	}

	return &Applier{
		mapper:           restmapper.NewDeferredDiscoveryRESTMapperWithContext(memory.NewMemCacheClientWithContext(discoveryClient)),
		client:           dynamicClient,
		crdRetries:       10,
		crdRetryInterval: 1 * time.Second,
	}, nil
}

// ParseManifest parses the given manifest into a list of resources. The
// manifest can contain multiple YAML documents, multiple JSON objects or a JSON
// array of objects. Lists (e.g. "kind: List") are expanded into their items and
// empty documents are ignored.
func ParseManifest(manifest string) ([]*unstructured.Unstructured, error) {
	var objects []*unstructured.Unstructured

	decoder := yaml.NewYAMLOrJSONDecoder(strings.NewReader(manifest), 4096)
	for {
		var document any
		if err := decoder.Decode(&document); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, fmt.Errorf("failed to parse manifest: %w", err)
		}

		documentObjects, err := toObjects(document)
		if err != nil {
			return nil, err
		}
		objects = append(objects, documentObjects...)
	}

	return objects, nil
}

// toObjects converts a decoded document into a list of resources. A document
// can be a single resource, a list of resources (e.g. "kind: List") or a JSON
// array of resources.
func toObjects(document any) ([]*unstructured.Unstructured, error) {
	switch value := document.(type) {
	case nil:
		return nil, nil
	case []any:
		var objects []*unstructured.Unstructured
		for _, item := range value {
			itemObjects, err := toObjects(item)
			if err != nil {
				return nil, err
			}
			objects = append(objects, itemObjects...)
		}
		return objects, nil
	case map[string]any:
		object := &unstructured.Unstructured{Object: value}
		if object.IsList() {
			var objects []*unstructured.Unstructured
			if err := object.EachListItem(func(item runtime.Object) error {
				objects = append(objects, item.(*unstructured.Unstructured))
				return nil
			}); err != nil {
				return nil, fmt.Errorf("failed to parse list: %w", err)
			}
			return objects, nil
		}
		return []*unstructured.Unstructured{object}, nil
	default:
		return nil, fmt.Errorf("failed to parse manifest: unexpected document of type %T", document)
	}
}

// Apply applies the given resources via server-side apply. The resources are
// sorted, so that Namespaces and CustomResourceDefinitions are applied first.
// Namespaced resources without a namespace are applied in the given
// "namespace". An error for a single resource doesn't stop the apply of the
// other resources, instead the error is returned in the result for the
// resource.
func (a *Applier) Apply(ctx context.Context, namespace string, objects []*unstructured.Unstructured, options Options) []Result {
	if namespace == "" {
		namespace = metav1.NamespaceDefault
	}

	results := make([]Result, 0, len(objects))
	crdApplied := false
	manifestNamespaces, manifestKinds := manifestDefinitions(objects)

	for _, object := range SortObjects(objects) {
		result := a.applyObject(ctx, namespace, object, options, crdApplied)
		if result.Status == StatusFailed && options.DryRun {
			result.Error = dryRunHint(result, object, manifestNamespaces, manifestKinds)
		}
		results = append(results, result)

		if result.Status != StatusFailed && isCRD(object) && !options.DryRun {
			// When a CRD was applied, we have to reset the mapper, so that the
			// resources for the CRD can be discovered.
			crdApplied = true
			a.mapper.ResetWithContext(ctx)
		}
	}

	return results
}

// applyObject applies a single resource via server-side apply and returns the
// result.
func (a *Applier) applyObject(ctx context.Context, namespace string, object *unstructured.Unstructured, options Options, crdApplied bool) Result {
	result := Result{
		APIVersion: object.GetAPIVersion(),
		Kind:       object.GetKind(),
		Namespace:  object.GetNamespace(),
		Name:       object.GetName(),
		Status:     StatusFailed,
	}

	if object.GetAPIVersion() == "" || object.GetKind() == "" {
		result.Error = "apiVersion and kind must be set"
		return result
	}
	if object.GetName() == "" {
		result.Error = "metadata.name must be set"
		return result
	}

	mapping, err := a.restMapping(ctx, object.GroupVersionKind(), crdApplied)
	if err != nil {
		result.Error = err.Error()
		return result
	}

	var resourceClient dynamic.ResourceInterface
	if mapping.Scope.Name() == meta.RESTScopeNameNamespace {
		if object.GetNamespace() == "" {
			object.SetNamespace(namespace)
		}
		resourceClient = a.client.Resource(mapping.Resource).Namespace(object.GetNamespace())
	} else {
		object.SetNamespace("")
		resourceClient = a.client.Resource(mapping.Resource)
	}
	result.Namespace = object.GetNamespace()

	sanitize(object)

	// Get the current resource, so that we can check if the resource was
	// created, configured or if it is unchanged.
	currentResourceVersion := ""
	current, err := resourceClient.Get(ctx, object.GetName(), metav1.GetOptions{})
	if err == nil {
		currentResourceVersion = current.GetResourceVersion()
	} else if !apierrors.IsNotFound(err) {
		result.Error = err.Error()
		return result
	}

	applyOptions := metav1.ApplyOptions{
		FieldManager: FieldManager,
		Force:        options.Force,
	}
	if options.DryRun {
		applyOptions.DryRun = []string{metav1.DryRunAll}
	}

	applied, err := resourceClient.Apply(ctx, object.GetName(), object, applyOptions)
	if err != nil {
		result.Error = err.Error()
		if apierrors.IsConflict(err) && !options.Force {
			result.Error = fmt.Sprintf("%s (use force to take the ownership of the conflicting fields)", result.Error)
		}
		return result
	}

	switch {
	case currentResourceVersion == "":
		result.Status = StatusCreated
	case options.DryRun || applied.GetResourceVersion() != currentResourceVersion:
		result.Status = StatusConfigured
	default:
		result.Status = StatusUnchanged
	}

	return result
}

// restMapping returns the REST mapping for the given group version kind. If a
// CRD was applied before and no mapping was found, we retry to get the mapping,
// because it can take some time until a new CRD is served by the API server.
func (a *Applier) restMapping(ctx context.Context, gvk schema.GroupVersionKind, crdApplied bool) (*meta.RESTMapping, error) {
	mapping, err := a.mapper.RESTMappingWithContext(ctx, gvk.GroupKind(), gvk.Version)
	if err == nil || !meta.IsNoMatchError(err) || !crdApplied {
		return mapping, err
	}

	for range a.crdRetries {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(a.crdRetryInterval):
		}

		a.mapper.ResetWithContext(ctx)
		mapping, err = a.mapper.RESTMappingWithContext(ctx, gvk.GroupKind(), gvk.Version)
		if err == nil || !meta.IsNoMatchError(err) {
			return mapping, err
		}
	}

	return nil, err
}

// manifestDefinitions returns the names of all Namespaces and the group kinds
// of all CustomResourceDefinitions, which are defined in the given resources.
func manifestDefinitions(objects []*unstructured.Unstructured) (map[string]bool, map[schema.GroupKind]bool) {
	namespaces := make(map[string]bool)
	kinds := make(map[schema.GroupKind]bool)

	for _, object := range objects {
		switch {
		case isNamespace(object):
			namespaces[object.GetName()] = true
		case isCRD(object):
			group, _, _ := unstructured.NestedString(object.Object, "spec", "group")
			kind, _, _ := unstructured.NestedString(object.Object, "spec", "names", "kind")
			kinds[schema.GroupKind{Group: group, Kind: kind}] = true
		}
	}

	return namespaces, kinds
}

// dryRunHint adds a hint to the error of a failed resource in a dry run, when
// the resource failed because it depends on a Namespace or
// CustomResourceDefinition from the same manifest, which is not created in a
// dry run.
func dryRunHint(result Result, object *unstructured.Unstructured, namespaces map[string]bool, kinds map[schema.GroupKind]bool) string {
	if kinds[object.GroupVersionKind().GroupKind()] && strings.Contains(result.Error, "no matches for kind") {
		return result.Error + " (the CustomResourceDefinition is part of the manifest, but it is not created in a dry run)"
	}
	if namespaces[result.Namespace] && strings.Contains(result.Error, "not found") {
		return result.Error + " (the Namespace is part of the manifest, but it is not created in a dry run)"
	}
	return result.Error
}

// SortObjects returns a sorted copy of the given resources, where Namespaces
// are first, followed by CustomResourceDefinitions and all other resources. The
// order of the resources within these groups is preserved.
func SortObjects(objects []*unstructured.Unstructured) []*unstructured.Unstructured {
	sorted := slices.Clone(objects)
	slices.SortStableFunc(sorted, func(a, b *unstructured.Unstructured) int {
		return priority(a) - priority(b)
	})
	return sorted
}

func priority(object *unstructured.Unstructured) int {
	switch {
	case isNamespace(object):
		return 0
	case isCRD(object):
		return 1
	default:
		return 2
	}
}

func isNamespace(object *unstructured.Unstructured) bool {
	gvk := object.GroupVersionKind()
	return gvk.Group == "" && gvk.Kind == "Namespace"
}

func isCRD(object *unstructured.Unstructured) bool {
	gvk := object.GroupVersionKind()
	return gvk.Group == "apiextensions.k8s.io" && gvk.Kind == "CustomResourceDefinition"
}

// sanitize removes all fields from the resource, which are set by the API
// server and which are not allowed or not useful for a server-side apply. This
// allows users to apply manifests, which were exported from a cluster (e.g. via
// the "Show YAML" action).
func sanitize(object *unstructured.Unstructured) {
	object.SetManagedFields(nil)
	object.SetResourceVersion("")
	object.SetUID("")
	object.SetCreationTimestamp(metav1.Time{})
	object.SetGeneration(0)
	object.SetSelfLink("")
	unstructured.RemoveNestedField(object.Object, "metadata", "creationTimestamp")
	unstructured.RemoveNestedField(object.Object, "status")
}
