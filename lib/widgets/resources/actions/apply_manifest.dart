import 'dart:convert';
import 'dart:io';

import 'package:code_text_field/code_text_field.dart';
import 'package:file_picker/file_picker.dart';
import 'package:flutter/foundation.dart';
import 'package:highlight/languages/json.dart' as highlight_json;
import 'package:highlight/languages/yaml.dart' as highlight_yaml;
import 'package:kubenav/models/apply.dart';
import 'package:kubenav/repositories/app_repository.dart';
import 'package:kubenav/repositories/clusters_repository.dart';
import 'package:kubenav/services/helpers_service.dart';
import 'package:kubenav/services/kubernetes_service.dart';
import 'package:kubenav/utils/constants.dart';
import 'package:kubenav/utils/helpers.dart';
import 'package:kubenav/utils/logger.dart';
import 'package:kubenav/utils/showmodal.dart';
import 'package:kubenav/utils/themes.dart';
import 'package:kubenav/widgets/resources/resources/resources.dart';
import 'package:kubenav/widgets/shared/app_bottom_sheet_widget.dart';
import 'package:kubenav/widgets/shared/app_legacy_material_widget.dart';
import 'package:material_ui/material_ui.dart';
import 'package:provider/provider.dart';

/// [_applyManifestJson] is a helper function to prettify the provided
/// [template] in the [ApplyManifest] widget, when the user has enabled the
/// `json` option in the settings.
///
/// This is required to run the `json.decode` function in an isolate.
String _applyManifestJson(String template) {
  final parsedTemplate = json.decode(template);
  JsonEncoder encoder = const JsonEncoder.withIndent('  ');
  return encoder.convert(parsedTemplate);
}

/// The [ApplyManifest] widget can be used to create or update resources via
/// server-side apply, similar to `kubectl apply --server-side -f <file>`. The
/// manifest can contain multiple resources of any kind (including custom
/// resources) as YAML documents, JSON objects or a JSON array.
///
/// The code editor is initialized with the template of the provided
/// [resource], so that a single resource of the current type can be created
/// easily. The user can also load the manifest from a file.
class ApplyManifest extends StatefulWidget {
  const ApplyManifest({super.key, required this.resource});

  final Resource resource;

  @override
  State<ApplyManifest> createState() => _ApplyManifestState();
}

class _ApplyManifestState extends State<ApplyManifest> {
  CodeController _codeController = CodeController();
  bool _dryRun = false;
  bool _force = false;
  bool _isLoading = false;
  List<ApplyResult>? _results;
  bool _resultsDryRun = false;

  /// [_init] is called when the widget is initialized. Within the [_init]
  /// function we prettify the provided [widget.resource.template] and convert
  /// it to either a json document or a yaml document depending on the users
  /// settings.
  Future<void> _init() async {
    AppRepository appRepository = Provider.of<AppRepository>(
      context,
      listen: false,
    );

    _codeController = CodeController(
      text: '',
      language: appRepository.settings.editorFormat == 'json'
          ? highlight_json.json
          : highlight_yaml.yaml,
    );

    try {
      if (appRepository.settings.editorFormat == 'json') {
        _codeController.text = await compute(
          _applyManifestJson,
          widget.resource.template,
        );
      } else {
        final data = await HelpersService().prettifyYAML(
          widget.resource.template,
        );
        _codeController.text = data;
      }
    } catch (err) {
      Logger.log('ApplyManifest _init', 'Encoding Failed', err);
    }
  }

  /// [_selectFile] allows users to load the manifest from a file on their
  /// device. The content of the selected file replaces the content of the
  /// code editor.
  ///
  /// NOTE: If Apple complains about access to the photo gallery we have to add
  /// the `type` and `allowedExtensions` fields again.
  Future<void> _selectFile() async {
    try {
      final PlatformFile? result = await FilePicker.pickFile(
        // type: FileType.custom,
        // allowedExtensions: ['yaml', 'yml', 'json'],
      );

      if (result != null && result.path != null) {
        final File file = File(result.path!);
        final content = await file.readAsString();
        setState(() {
          _codeController.text = content;
          _results = null;
        });
      }
    } catch (err) {
      Logger.log('ApplyManifest _selectFile', 'Failed to Select File', err);
      if (mounted) {
        showSnackbar(context, 'Failed to Select File', err.toString());
      }
    }
  }

  /// [_apply] applies the manifest from the code editor. Namespaced resources
  /// without a namespace are applied in the namespace of the active cluster
  /// (or in the `default` namespace, when all namespaces are selected).
  ///
  /// When all resources were applied successfully, the modal is closed. When
  /// the user selected the dry run option or when the apply failed for at least
  /// one resource, the results are shown in the modal.
  Future<void> _apply() async {
    ClustersRepository clustersRepository = Provider.of<ClustersRepository>(
      context,
      listen: false,
    );
    AppRepository appRepository = Provider.of<AppRepository>(
      context,
      listen: false,
    );

    try {
      setState(() {
        _isLoading = true;
      });

      final cluster = await clustersRepository.getClusterWithCredentials(
        clustersRepository.activeClusterId,
      );
      final namespace = cluster!.namespace != ''
          ? cluster.namespace
          : 'default';

      final results = await KubernetesService(
        cluster: cluster,
        proxy: appRepository.settings.proxy,
        timeout: appRepository.settings.timeout,
      ).apply(namespace, _codeController.text, _dryRun, _force);

      final failed = results.where((e) => e.failed).length;

      setState(() {
        _isLoading = false;
        _results = results;
        _resultsDryRun = _dryRun;
      });

      if (mounted) {
        if (failed > 0) {
          showSnackbar(
            context,
            'Apply Failed',
            '$failed of ${results.length} resources could not be applied',
          );
        } else if (!_dryRun) {
          showSnackbar(context, 'Manifest Applied', _summary(results));
          Navigator.pop(context);
        }
      }
    } catch (err) {
      Logger.log('ApplyManifest _apply', 'Apply Failed', err);
      setState(() {
        _isLoading = false;
      });
      if (mounted) {
        showSnackbar(context, 'Apply Failed', err.toString());
      }
    }
  }

  /// [_summary] returns a short summary of the provided [results], e.g.
  /// `2 created, 1 configured`.
  String _summary(List<ApplyResult> results) {
    final counts = <String, int>{};
    for (final result in results) {
      counts[result.status] = (counts[result.status] ?? 0) + 1;
    }
    return counts.entries.map((e) => '${e.value} ${e.key}').join(', ');
  }

  /// [_buildResult] renders the result for a single resource, with an icon for
  /// the status, the resource and the error message, if the resource could not
  /// be applied.
  Widget _buildResult(ApplyResult result) {
    final colors = Theme.of(context).extension<CustomColors>()!;

    return Row(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Icon(
          result.failed ? Icons.error : Icons.check_circle,
          size: 20,
          color: result.failed ? colors.error : colors.success,
        ),
        const SizedBox(width: Constants.spacingSmall),
        Expanded(
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(
                '${result.resource} ${result.status}${_resultsDryRun ? ' (dry run)' : ''}',
                style: primaryTextStyle(context),
              ),
              if (result.error != null && result.error!.isNotEmpty)
                Text(
                  result.error!,
                  style: secondaryTextStyle(context, color: colors.error),
                ),
            ],
          ),
        ),
      ],
    );
  }

  @override
  void initState() {
    super.initState();
    _init();
  }

  @override
  void dispose() {
    _codeController.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return AppBottomSheetWidget(
      title: 'Apply',
      subtitle: 'Create or update resources',
      icon: Icons.publish,
      closePressed: () {
        Navigator.pop(context);
      },
      actionText: _dryRun ? 'Apply (Dry Run)' : 'Apply',
      actionPressed: () {
        _apply();
      },
      actionIsLoading: _isLoading,
      child: SingleChildScrollView(
        physics: const ClampingScrollPhysics(),
        child: Padding(
          padding: const EdgeInsets.only(
            top: Constants.spacingMiddle,
            bottom: Constants.spacingMiddle,
            left: Constants.spacingMiddle,
            right: Constants.spacingMiddle,
          ),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Row(
                mainAxisAlignment: MainAxisAlignment.spaceBetween,
                crossAxisAlignment: CrossAxisAlignment.center,
                children: [
                  const Text('Dry Run'),
                  Switch(
                    activeThumbColor: Theme.of(context).colorScheme.primary,
                    onChanged: (value) {
                      setState(() {
                        _dryRun = value;
                      });
                    },
                    value: _dryRun,
                  ),
                ],
              ),
              const SizedBox(height: Constants.spacingMiddle),
              Row(
                mainAxisAlignment: MainAxisAlignment.spaceBetween,
                crossAxisAlignment: CrossAxisAlignment.center,
                children: [
                  const Text('Force Conflicts'),
                  Switch(
                    activeThumbColor: Theme.of(context).colorScheme.primary,
                    onChanged: (value) {
                      setState(() {
                        _force = value;
                      });
                    },
                    value: _force,
                  ),
                ],
              ),
              const SizedBox(height: Constants.spacingMiddle),
              ElevatedButton(
                style: ElevatedButton.styleFrom(
                  backgroundColor: Theme.of(context).colorScheme.primary,
                  foregroundColor: Theme.of(context).colorScheme.onPrimary,
                  minimumSize: const Size.fromHeight(40),
                  shape: RoundedRectangleBorder(
                    borderRadius: BorderRadius.circular(
                      Constants.sizeBorderRadius,
                    ),
                  ),
                ),
                onPressed: () {
                  _selectFile();
                },
                child: Text(
                  'Load from File',
                  style: primaryTextStyle(
                    context,
                    color: Theme.of(context).colorScheme.onPrimary,
                  ),
                ),
              ),
              if (_results != null) ...[
                const SizedBox(height: Constants.spacingMiddle),
                ..._results!.map(
                  (result) => Padding(
                    padding: const EdgeInsets.only(
                      bottom: Constants.spacingSmall,
                    ),
                    child: _buildResult(result),
                  ),
                ),
              ],
              const SizedBox(height: Constants.spacingMiddle),
              AppLegacyMaterialWidget(
                child: CodeTheme(
                  data: CodeThemeData(
                    styles: Theme.of(context)
                        .extension<EditorColors>()!
                        .getTheme(),
                  ),
                  child: CodeField(
                    controller: _codeController,
                    enabled: true,
                    textStyle: TextStyle(
                      fontSize: 14,
                      fontFamily: getMonospaceFontFamily(),
                    ),
                  ),
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}
