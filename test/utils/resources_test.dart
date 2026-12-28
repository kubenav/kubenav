import 'package:flutter_test/flutter_test.dart';
import 'package:kubenav/utils/resources.dart';

void main() {
  group('memoryMetricsStringToDouble', () {
    /// The expected values are in `Ki`.
    const values = <String, double>{
      // Binary units
      '64Ki': 64,
      '512Mi': 512 * 1024,
      '1Gi': 1024 * 1024,
      '1.5Gi': 1.5 * 1024 * 1024,
      '2Ti': 2 * 1024 * 1024 * 1024,
      // Decimal units
      '1024k': 1000,
      '512M': 500000,
      '1G': 976562.5,
      '1T': 976562500,
      // Bytes, with and without exponent
      '134217728': 128 * 1024,
      '1e9': 976562.5,
      '1E3': 0.9765625,
      '1024000m': 1,
      // Lowercase binary units, which were already supported
      '64ki': 64,
      '512mi': 512 * 1024,
      '1gi': 1024 * 1024,
      // Invalid values
      '': 0,
      '0': 0,
      'invalid': 0,
      '12X': 0,
    };

    for (final MapEntry(key: metric, value: expected) in values.entries) {
      test('converts "$metric"', () {
        expect(memoryMetricsStringToDouble(metric), closeTo(expected, 0.001));
      });
    }

    test('keeps the difference between 1G and 1Gi', () {
      expect(formatMemoryMetric(memoryMetricsStringToDouble('1G')), '953.67Mi');
      expect(formatMemoryMetric(memoryMetricsStringToDouble('1Gi')), '1.00Gi');
    });
  });
}
