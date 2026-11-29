import 'package:code_text_field/code_text_field.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:kubenav/widgets/shared/app_legacy_material_widget.dart';
import 'package:material_ui/material_ui.dart';

Widget _buildApp(Widget child) {
  return MaterialApp(
    builder: (BuildContext context, Widget? child) {
      // ignore: deprecated_member_use
      return MaterialUiCompatibilityBridge(child: child!);
    },
    home: Scaffold(body: child),
  );
}

void main() {
  group('AppLegacyMaterialWidget', () {
    testWidgets('renders a CodeField with the widget', (
      WidgetTester tester,
    ) async {
      final controller = CodeController(text: 'apiVersion: v1');
      addTearDown(controller.dispose);

      await tester.pumpWidget(
        _buildApp(
          AppLegacyMaterialWidget(child: CodeField(controller: controller)),
        ),
      );

      expect(tester.takeException(), isNull);
      expect(find.byType(CodeField), findsOneWidget);
    });
  });
}
