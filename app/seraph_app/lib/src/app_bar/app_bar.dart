import 'package:flutter/material.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/chat/chat_view.dart';
import 'package:seraph_app/src/file_browser/file_browser_view.dart';
import 'package:seraph_app/src/gallery/gallery_view.dart';
import 'package:seraph_app/src/jobs/jobs_view.dart';
import 'package:seraph_app/src/login/login_controller.dart';
import 'package:seraph_app/src/media_player/history_view.dart';
import 'package:seraph_app/src/music/music_view.dart';
import 'package:seraph_app/src/share/my_shares_view.dart';
import 'package:seraph_app/src/share/share_controller.dart';
import 'package:seraph_app/src/spaces_admin/spaces_list_view.dart';
import '../settings/settings_view.dart';

/// The "Seraph" word mark, tinted with the surrounding text color so it
/// follows the app bar's foreground in light and dark themes.
class SeraphWordmark extends StatelessWidget {
  const SeraphWordmark({super.key});

  @override
  Widget build(BuildContext context) {
    return Image.asset(
      'assets/images/seraph_wordmark.png',
      height: 28,
      color: DefaultTextStyle.of(context).style.color,
      semanticLabel: 'Seraph',
    );
  }
}

AppBar seraphAppBar(
  BuildContext context, {
  String name = '',
  String routeName = '',
  List<Widget> actions = const [],
  PreferredSizeWidget? bottom,
  Widget? title,
}) {
  final ShareController shareController = Get.find();
  final bool hasLoginController = Get.isRegistered<LoginController>();

  return AppBar(
    title: title ??
        Row(
          crossAxisAlignment: CrossAxisAlignment.center,
          children: [
            const SeraphWordmark(),
            const SizedBox(width: 12),
            if (!shareController.shareMode.value)
              Expanded(
                child: Align(
                  alignment: Alignment.centerLeft,
                  child: _buildNavDropdown(hasLoginController, routeName),
                ),
              ),
            if (shareController.shareMode.value)
              Expanded(
                child: Text(
                  shareController.title.value ?? '',
                  style: const TextStyle(fontSize: 18),
                  overflow: TextOverflow.ellipsis,
                ),
              ),
          ],
        ),
    actions: actions,
    bottom: bottom,
  );
}

Widget _buildNavDropdown(bool hasLoginController, String routeName) {
  if (!hasLoginController) {
    return _buildDropdown(false, routeName);
  }
  return Obx(() {
    final isAdmin = Get.find<LoginController>().isSpaceAdmin.value;
    return _buildDropdown(isAdmin, routeName);
  });
}

Widget _buildDropdown(bool isAdmin, String currentRoute) {
  final items = <DropdownMenuItem<String>>[
    const DropdownMenuItem(
      value: FileBrowserView.routeName,
      child: Text('Cloud Files', overflow: TextOverflow.ellipsis),
    ),
    const DropdownMenuItem(
      value: GalleryView.routeName,
      child: Text('Gallery', overflow: TextOverflow.ellipsis),
    ),
    const DropdownMenuItem(
      value: kMusicViewRouteName,
      child: Text('Music', overflow: TextOverflow.ellipsis),
    ),
    const DropdownMenuItem(
      value: ChatView.routeName,
      child: Text('Chat', overflow: TextOverflow.ellipsis),
    ),
    const DropdownMenuItem(
      value: HistoryView.routeName,
      child: Text('Recent playlists', overflow: TextOverflow.ellipsis),
    ),
    // FR-025: "My Shares" after "Recent playlists" (research.md R10).
    const DropdownMenuItem(
      value: MySharesView.routeName,
      child: Text('My Shares', overflow: TextOverflow.ellipsis),
    ),
    const DropdownMenuItem(enabled: false, child: Divider()),
    if (isAdmin) ...const [
      DropdownMenuItem(
        value: SpacesListView.routeName,
        child: Text('Spaces Admin', overflow: TextOverflow.ellipsis),
      ),
      DropdownMenuItem(
        value: JobsView.routeName,
        child: Text('Jobs', overflow: TextOverflow.ellipsis),
      ),
    ],
    const DropdownMenuItem(
      value: SettingsView.routeName,
      child: Text('App Settings', overflow: TextOverflow.ellipsis),
    ),
  ];

  return DropdownButtonHideUnderline(
    child: DropdownButton<String>(
      isExpanded: true,
      value: currentRoute,
      items: items,
      onChanged: (value) => Get.offAllNamed(value!),
    ),
  );
}
