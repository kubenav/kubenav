// ignore: deprecated_member_use
import 'package:flutter/material.dart' as legacy;
import 'package:material_ui/material_ui.dart';

/// [AppLegacyMaterialWidget] provides a transparent [legacy.Material] for
/// widgets of third-party packages, which still use
/// `package:flutter/material.dart` and require a [legacy.Material] ancestor
/// (e.g. the `TextField` used by the `CodeField` widget of the
/// `code_text_field` package).
///
/// This is required, because the [Material] widgets created by
/// `package:material_ui` (e.g. via the [Scaffold]) are not detected by these
/// widgets. The [MaterialUiCompatibilityBridge] in the `main.dart` file only
/// provides the theme and localizations, but not the [legacy.Material].
///
/// The widget can be removed, when all third-party packages are migrated to
/// `package:material_ui`.
class AppLegacyMaterialWidget extends StatelessWidget {
  const AppLegacyMaterialWidget({super.key, required this.child});

  final Widget child;

  @override
  Widget build(BuildContext context) {
    return legacy.Material(
      type: legacy.MaterialType.transparency,
      child: child,
    );
  }
}
