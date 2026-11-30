import 'package:flutter_test/flutter_test.dart';
import 'package:kubenav/models/apply.dart';

void main() {
  group('ApplyResult', () {
    test('parses a successful result of a namespaced resource', () {
      final result = ApplyResult.fromJson({
        'apiVersion': 'apps/v1',
        'kind': 'Deployment',
        'namespace': 'default',
        'name': 'nginx',
        'status': 'created',
      });

      expect(result.failed, isFalse);
      expect(result.error, isNull);
      expect(result.resource, 'Deployment default/nginx');
    });

    test('parses a failed result of a cluster scoped resource', () {
      final result = ApplyResult.fromJson({
        'apiVersion': 'v1',
        'kind': 'Namespace',
        'namespace': '',
        'name': 'example',
        'status': 'failed',
        'error': 'forbidden',
      });

      expect(result.failed, isTrue);
      expect(result.error, 'forbidden');
      expect(result.resource, 'Namespace example');
    });

    test('handles a result without kind and name', () {
      final result = ApplyResult.fromJson({
        'status': 'failed',
        'error': 'apiVersion and kind must be set',
      });

      expect(result.resource, 'Unknown <no name>');
    });
  });
}
