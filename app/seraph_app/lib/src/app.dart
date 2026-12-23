import 'package:flutter/material.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/chat/chat_image_view.dart';
import 'package:seraph_app/src/chat/chat_session_view.dart';
import 'package:seraph_app/src/chat/chat_view.dart';
import 'package:seraph_app/src/file_browser/file_browser_controller.dart';
import 'package:seraph_app/src/file_browser/file_browser_view.dart';
import 'package:seraph_app/src/file_viewer/file_viewer_controller.dart';
import 'package:seraph_app/src/file_viewer/file_viewer_view.dart';
import 'package:seraph_app/src/gallery/gallery_people_view.dart';
import 'package:seraph_app/src/gallery/gallery_photo_viewer.dart';
import 'package:seraph_app/src/gallery/gallery_source_folders_view.dart';
import 'package:seraph_app/src/gallery/gallery_view.dart';
import 'package:seraph_app/src/initial_binding.dart';
import 'package:seraph_app/src/localization/app_localizations.dart';
import 'package:seraph_app/src/media_player/audio_player_view.dart';
import 'package:seraph_app/src/music/api_keys_view.dart';
import 'package:seraph_app/src/music/music_folders_view.dart';
import 'package:seraph_app/src/music/music_routes.dart';
import 'package:seraph_app/src/music/music_view.dart';
import 'package:seraph_app/src/music/subsonic_client.dart';
import 'package:seraph_app/src/media_player/history_view.dart';
import 'package:seraph_app/src/media_player/video_player_controller.dart';
import 'package:seraph_app/src/search/search_controller.dart';
import 'package:seraph_app/src/search/search_view.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';
import 'package:seraph_app/src/share/my_shares_view.dart';
import 'package:seraph_app/src/share/share_controller.dart';
import 'package:seraph_app/src/share/share_view.dart';
import 'package:seraph_app/src/jobs/jobs_view.dart';
import 'package:seraph_app/src/spaces_admin/spaces_list_view.dart';

import 'login/login_view.dart';
import 'settings/settings_view.dart';

/// The Music routes; shared with the route tests so they exercise the real
/// pages.
List<GetPage<dynamic>> musicPages() => [
      GetPage(
        name: kMusicViewRouteName,
        page: () => MusicView(client: Get.find<SubsonicClient>()),
      ),
      GetPage(
        name: kMusicFoldersRouteName,
        page: () => const MusicFoldersView(),
      ),
      ...musicDeepLinkPages(),
    ];

/// The share-mode routes; shared with the route tests so they exercise the
/// real pages. The `/share` binding registers everything ShareView's
/// single-file branch reads: the tagged FileViewerController and the
/// VideoPlayerController the file viewer's app bar asks for (missing it
/// crashed every single-file share link - T052 walkthrough).
List<GetPage<dynamic>> shareModePages() => [
      GetPage(
          name: ShareController.routeName,
          page: () {
            if (Get.find<ShareController>().isDir.value) {
              Get.find<FileBrowserController>()
                  .setPathFromRoute(Get.parameters['path']);
            }
            return const ShareView();
          },
          transition: Transition.noTransition,
          binding: BindingsBuilder(() {
            Get.put(FileViewerController(), tag: 'shareview');
            Get.put(VideoPlayerController());
          })),
      GetPage(
          name: FileViewerView.routeName,
          page: () => const FileViewerView(),
          binding: BindingsBuilder(() {
            Get.put(FileViewerController());
            Get.put(VideoPlayerController());
          })),
      GetPage(
          name: AudioPlayerView.routeName,
          page: () => const AudioPlayerView(),
          opaque: false,
          transition: Transition.downToUp),
    ];

/// The Widget that configures your application.
class MyApp extends StatelessWidget {
  const MyApp({
    super.key,
  });

  @override
  Widget build(BuildContext context) {
    final ShareController shareController = Get.find();

    List<GetPage<dynamic>> pages;
    if (shareController.shareMode.value) {
      pages = shareModePages();
    } else {
      pages = [
        GetPage(
          name: FileBrowserView.routeName,
          page: () {
            Get.find<FileBrowserController>()
                .setPathFromRoute(Get.parameters['path']);
            return const LoginView(child: FileBrowserView());
          },
          transition: Transition.noTransition,
        ),
        GetPage(name: GalleryView.routeName, page: () => const GalleryView()),
        ...musicPages(),
        GetPage(
          name: GalleryPeopleView.routeName,
          page: () => const GalleryPeopleView(),
        ),
        GetPage(
          name: GallerySourceFoldersView.routeName,
          page: () => const GallerySourceFoldersView(),
        ),
        GetPage(
          name: GalleryPhotoViewerView.routeName,
          // A plain fade leaves the motion to the photo's Hero flight.
          transition: Transition.fadeIn,
          page: () => GalleryPhotoViewerView(
            initialIndex: int.tryParse(Get.parameters['index'] ?? '') ?? 0,
          ),
        ),
        GetPage(
            name: FileViewerView.routeName,
            page: () => const FileViewerView(),
            binding: BindingsBuilder(() {
              Get.put(FileViewerController());
              Get.put(VideoPlayerController());
            })),
        GetPage(
            name: AudioPlayerView.routeName,
            page: () => const AudioPlayerView(),
            opaque: false,
            transition: Transition.downToUp),
        GetPage(
            name: SearchView.routeName,
            page: () => const SearchView(),
            binding: BindingsBuilder(() {
              Get.put(MySearchController(Get.find()));
            })),
        GetPage(
          name: ChatView.routeName,
          page: () => const ChatView(),
        ),
        GetPage(
          name: ChatSessionView.routeName,
          page: () => const ChatSessionView(),
        ),
        GetPage(
          name: ChatImageView.routeName,
          page: () => const ChatImageView(),
        ),
        GetPage(
          name: ApiKeysView.routeName,
          page: () => const ApiKeysView(),
        ),
        GetPage(name: HistoryView.routeName, page: () => const HistoryView()),
        // FR-025 / FR-032: My Shares for signed-in users; the share-mode
        // branch above deliberately has no such route, so a share-link
        // recipient never sees it.
        GetPage(
          name: MySharesView.routeName,
          page: () => const MySharesView(),
        ),
        GetPage(name: SettingsView.routeName, page: () => const SettingsView()),
        GetPage(
          name: SpacesListView.routeName,
          page: () => const SpacesListView(),
        ),
        GetPage(name: JobsView.routeName, page: () => const JobsView()),
      ];
    }

    final SettingsController settingsController = Get.find();
    return Obx(() => GetMaterialApp(
          // Provide the generated AppLocalizations to the MaterialApp. This
          // allows descendant Widgets to display the correct translations
          // depending on the user's locale.
          localizationsDelegates: AppLocalizations.localizationsDelegates,
          supportedLocales: AppLocalizations.supportedLocales,

          // Use AppLocalizations to configure the correct application title
          // depending on the user's locale.
          //
          // The appTitle is defined in .arb files found in the localization
          // directory.
          onGenerateTitle: (BuildContext context) =>
              AppLocalizations.of(context)!.appTitle,

          // Define a light and dark color theme. Then, read the user's
          // preferred ThemeMode (light, dark, or system default) from the
          // SettingsController to display the correct theme.
          // year2023: false opts the slider and progress indicators into the
          // current Material 3 (December 2023) design - see the audio player
          // seek bar / mini player (ticket 01).
          theme: ThemeData(
            useMaterial3: true,
            // ignore: deprecated_member_use
            sliderTheme: const SliderThemeData(year2023: false),
            // ignore: deprecated_member_use
            progressIndicatorTheme: const ProgressIndicatorThemeData(year2023: false),
          ),
          darkTheme: ThemeData(
            brightness: Brightness.dark,
            useMaterial3: true,
            // ignore: deprecated_member_use
            sliderTheme: const SliderThemeData(year2023: false),
            // ignore: deprecated_member_use
            progressIndicatorTheme: const ProgressIndicatorThemeData(year2023: false),
          ),
          themeMode: settingsController.themeMode.value,

          initialRoute: shareController.shareMode.value
              ? ShareController.routeName
              : FileBrowserView.routeName,
          getPages: pages,
          initialBinding: InitialBinding(),
        ));
  }
}
