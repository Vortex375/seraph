// Management screen for Subsonic API keys (spec FR-024): lists the user's
// keys (name, prefix, created, last used), creates one behind a name prompt
// and shows the plaintext *once* - the server never returns it again - and
// revokes keys behind a confirmation.
//
// The endpoint is Seraph REST (`/api/subsonic/api-keys`) talking through
// [MusicService], i.e. plain session/bearer auth - not the Subsonic protocol
// routes. The view follows the management-screen structure of
// `GallerySourceFoldersView`: stateful widget, load-on-init, snackbars for
// failures, dialog-driven mutations with a re-load afterwards. Dependencies
// are injectable (constructor first, Get fallback) so widget tests can fake
// the client without registering anything.

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/music/music_service.dart';
import 'package:seraph_app/src/media_player/media_bottom_bar.dart';

/// Longest key name the server accepts (contracts/rest-api.md); validated
/// client-side so an obviously bad name never round-trips.
const int apiKeyNameMaxLength = 100;

const List<String> _shortMonths = [
  'Jan',
  'Feb',
  'Mar',
  'Apr',
  'May',
  'Jun',
  'Jul',
  'Aug',
  'Sep',
  'Oct',
  'Nov',
  'Dec',
];

/// Formats epoch milliseconds like other dates in the app: a short local
/// date ("3 Jun 2025"), or [neverLabel] when absent/zero.
String formatApiKeyTimestamp(int? epochMs, {String neverLabel = 'Never'}) {
  if (epochMs == null || epochMs == 0) return neverLabel;
  final dt = DateTime.fromMillisecondsSinceEpoch(epochMs).toLocal();
  return '${dt.day} ${_shortMonths[dt.month - 1]} ${dt.year}';
}

/// Derives the Subsonic server URL to hand to third-party clients from the
/// configured server URL: any trailing slashes stripped, `/subsonic` suffixed
/// (so `https://host/` becomes `https://host/subsonic`).
String subsonicServerUrl(String serverUrl) {
  var base = serverUrl.trim();
  while (base.endsWith('/')) {
    base = base.substring(0, base.length - 1);
  }
  return '$base/subsonic';
}

/// The name-prompt dialog of the create flow: pops the entered name when
/// Create is pressed or the field submitted, null on Cancel/dismiss.
///
/// Owns its [TextEditingController] as state so it outlives `showDialog`'s
/// exit animation - disposing right after the pop future completes crashes
/// against the still-mounted TextField during the transition.
class _NewApiKeyDialog extends StatefulWidget {
  const _NewApiKeyDialog();

  @override
  State<_NewApiKeyDialog> createState() => _NewApiKeyDialogState();
}

class _NewApiKeyDialogState extends State<_NewApiKeyDialog> {
  final TextEditingController _controller = TextEditingController();

  @override
  void dispose() {
    _controller.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return AlertDialog(
      title: const Text('New API key'),
      content: TextField(
        controller: _controller,
        autofocus: true,
        maxLength: apiKeyNameMaxLength,
        decoration: const InputDecoration(
          labelText: 'Name',
          hintText: 'e.g. Phone subsonic client',
        ),
        onSubmitted: (value) => Navigator.of(context).pop(value),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.of(context).pop(),
          child: const Text('Cancel'),
        ),
        FilledButton(
          onPressed: () => Navigator.of(context).pop(_controller.text),
          child: const Text('Create'),
        ),
      ],
    );
  }
}

/// The Subsonic API keys screen.
class ApiKeysView extends StatefulWidget {
  static const routeName = '/music/api-keys';

  const ApiKeysView({super.key, this.service});

  /// The client to talk to; defaults to the registered [MusicService]. Tests
  /// pass a fake instead, so nothing in this view requires `Get.find`.
  final MusicService? service;

  @override
  State<ApiKeysView> createState() => _ApiKeysViewState();
}

class _ApiKeysViewState extends State<ApiKeysView> {
  MusicService? _service;
  List<ApiKey> _keys = [];
  bool _isLoading = true;
  String? _error;

  @override
  void initState() {
    super.initState();
    if (widget.service != null) {
      _service = widget.service;
    } else if (Get.isRegistered<MusicService>()) {
      _service = Get.find<MusicService>();
    } else {
      _error = 'MusicService is not available.';
      _isLoading = false;
    }
    if (_service != null) {
      _loadKeys();
    }
  }

  /// The URL to configure in third-party Subsonic clients alongside a new
  /// key; best-effort when no [SettingsController] backing was found.
  String get _serverUrl {
    try {
      return subsonicServerUrl(
          _service?.settingsController.serverUrl.value ?? '');
    } catch (_) {
      return '';
    }
  }

  Future<void> _loadKeys() async {
    final service = _service;
    if (service == null) return;
    setState(() {
      _isLoading = true;
      _error = null;
    });
    try {
      final keys = await service.listApiKeys();
      if (mounted) {
        setState(() {
          _keys = keys;
        });
      }
    } catch (e) {
      if (mounted) {
        setState(() {
          _error = 'Failed to load API keys: $e';
        });
      }
    } finally {
      if (mounted) {
        setState(() {
          _isLoading = false;
        });
      }
    }
  }

  void _showMessage(String message) {
    if (!mounted) return;
    ScaffoldMessenger.of(context)
        .showSnackBar(SnackBar(content: Text(message)));
  }

  /// Asks for a key name, creates the key, then shows the returned plaintext
  /// exactly once. The key lives only in this method's locals: closing the
  /// dialog discards it - it is never stored, logged or re-fetched.
  Future<void> _createKey() async {
    final service = _service;
    if (service == null) return;

    final name = await showDialog<String>(
      context: context,
      builder: (context) => const _NewApiKeyDialog(),
    );

    if (name == null || !mounted) return;

    final trimmed = name.trim();
    if (trimmed.isEmpty || trimmed.length > apiKeyNameMaxLength) {
      _showMessage(
          'The key name must be between 1 and $apiKeyNameMaxLength characters.');
      return;
    }

    ApiKey created;
    try {
      created = await service.createApiKey(trimmed);
    } catch (e) {
      _showMessage('Failed to create API key: $e');
      return;
    }
    await _loadKeys();
    if (!mounted) return;
    await _showCreatedKeyDialog(created);
  }

  /// Shows the freshly created key's plaintext once, with copy buttons for
  /// the key and the server URL. The plaintext is a parameter, not state:
  /// once this dialog closes the value is gone.
  Future<void> _showCreatedKeyDialog(ApiKey created) {
    final key = created.key ?? '';
    final serverUrl = _serverUrl;
    return showDialog<void>(
      context: context,
      builder: (context) => AlertDialog(
        title: const Text('API key created'),
        content: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            const Text(
              'Copy the key now - it is shown only this once and cannot be '
              'retrieved later.',
            ),
            const SizedBox(height: 12),
            SelectableText(
              key,
              style: const TextStyle(fontFamily: 'monospace'),
            ),
            if (serverUrl.isNotEmpty) ...[
              const SizedBox(height: 12),
              const Text('Server URL for your Subsonic client:'),
              SelectableText(serverUrl),
            ],
          ],
        ),
        actions: [
          TextButton.icon(
            onPressed: () async {
              await Clipboard.setData(ClipboardData(text: key));
              if (context.mounted) {
                Navigator.of(context).pop();
              }
            },
            icon: const Icon(Icons.copy),
            label: const Text('Copy key'),
          ),
          FilledButton(
            onPressed: () => Navigator.of(context).pop(),
            child: const Text('Done'),
          ),
        ],
      ),
    );
  }

  Future<void> _revokeKey(ApiKey keyItem) async {
    final service = _service;
    if (service == null) return;

    final confirmed = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: const Text('Revoke API key?'),
        content: Text(
            '"${keyItem.name}" (${keyItem.prefix}...) will stop working for '
            'Subsonic clients on its next use. This cannot be undone.'),
        actions: [
          TextButton(
            onPressed: () => Navigator.of(context).pop(false),
            child: const Text('Cancel'),
          ),
          FilledButton(
            onPressed: () => Navigator.of(context).pop(true),
            child: const Text('Revoke'),
          ),
        ],
      ),
    );

    if (confirmed != true) return;

    try {
      await service.deleteApiKey(keyItem.id);
    } catch (e) {
      _showMessage('Failed to revoke API key: $e');
      return;
    }
    await _loadKeys();
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      bottomNavigationBar: const MediaBottomBar(),
      appBar: AppBar(
        title: const Text('API keys'),
        actions: [
          IconButton(
            icon: const Icon(Icons.add),
            tooltip: 'New API key',
            onPressed: _service == null ? null : _createKey,
          ),
        ],
      ),
      floatingActionButton: FloatingActionButton.extended(
        onPressed: _createKey,
        icon: const Icon(Icons.add),
        label: const Text('New key'),
      ),
      body: _buildBody(),
    );
  }

  Widget _buildBody() {
    if (_isLoading) {
      return const Center(child: CircularProgressIndicator());
    }
    if (_error != null) {
      return Center(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Text(_error!, textAlign: TextAlign.center),
            const SizedBox(height: 8),
            FilledButton.tonal(
              onPressed: _loadKeys,
              child: const Text('Retry'),
            ),
          ],
        ),
      );
    }
    if (_keys.isEmpty) {
      return const Center(
        child: Padding(
          padding: EdgeInsets.all(24),
          child: Text(
            'No API keys yet. Create one to let a third-party Subsonic '
            'client connect to this server.',
            textAlign: TextAlign.center,
          ),
        ),
      );
    }
    return RefreshIndicator(
      onRefresh: _loadKeys,
      child: ListView.separated(
        physics: const AlwaysScrollableScrollPhysics(),
        itemCount: _keys.length,
        separatorBuilder: (_, __) => const Divider(height: 1),
        itemBuilder: (context, index) {
          final keyItem = _keys[index];
          return ListTile(
            leading: const Icon(Icons.vpn_key_outlined),
            title: Text(keyItem.name),
            subtitle: Text(
              '${keyItem.prefix}...\n'
              'Created ${formatApiKeyTimestamp(keyItem.createdAt, neverLabel: 'Unknown')} · '
              'Last used ${formatApiKeyTimestamp(keyItem.lastUsedAt)}',
            ),
            trailing: IconButton(
              icon: const Icon(Icons.delete_outline),
              tooltip: 'Revoke',
              onPressed: () => _revokeKey(keyItem),
            ),
          );
        },
      ),
    );
  }
}
