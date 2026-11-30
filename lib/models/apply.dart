/// [ApplyResult] is the result of the server-side apply for a single resource,
/// as it is returned by the `KubernetesApply` function in the
/// `cmd/kubenav/kubernetes.go` file.
class ApplyResult {
  String apiVersion;
  String kind;
  String namespace;
  String name;
  String status;
  String? error;

  ApplyResult({
    required this.apiVersion,
    required this.kind,
    required this.namespace,
    required this.name,
    required this.status,
    required this.error,
  });

  factory ApplyResult.fromJson(Map<String, dynamic> data) {
    return ApplyResult(
      apiVersion: data['apiVersion'] ?? '',
      kind: data['kind'] ?? '',
      namespace: data['namespace'] ?? '',
      name: data['name'] ?? '',
      status: data['status'] ?? '',
      error: data['error'],
    );
  }

  /// [failed] returns `true` when the resource could not be applied.
  bool get failed => status == 'failed';

  /// [resource] returns the kind and the namespace / name of the resource in
  /// a format similar to the output of `kubectl apply`, e.g.
  /// `Deployment default/nginx`.
  String get resource {
    final kindName = kind.isNotEmpty ? kind : 'Unknown';
    final resourceName = name.isNotEmpty ? name : '<no name>';
    if (namespace.isNotEmpty) {
      return '$kindName $namespace/$resourceName';
    }
    return '$kindName $resourceName';
  }
}
