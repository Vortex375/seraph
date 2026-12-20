// The music deep-link routes (contracts/app.md Routes): `/music/album`
// opens one album (`?id=<albumId>[&track=<trackId>]`, the track highlighted
// and scrolled to) and `/music/playlist` opens one playlist
// (`?id=<playlistId>`), reusing the same [AlbumDetailView] and
// [MusicPlaylistDetailView] pages the Music view opens, built from
// [MusicActions.fromGet()].
//
// Back leaves the page the way the contract asks: pop when the page was
// pushed (typically under `/music`), or `/music` itself when the route was
// opened directly and there is no music page behind it to return to.

import 'package:flutter/material.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/music/music_detail_views.dart';
import 'package:seraph_app/src/music/music_playlists_view.dart';
import 'package:seraph_app/src/music/music_view.dart';

/// Route name of the deep-linked album page.
const kMusicAlbumRouteName = '/music/album';

/// Route name of the deep-linked playlist page.
const kMusicPlaylistRouteName = '/music/playlist';

/// The deep-link routes for one album and one playlist.
///
/// Reads `id` (and the album's optional `track`) from the URL query.
List<GetPage<dynamic>> musicDeepLinkPages() => [
      GetPage(
        name: kMusicAlbumRouteName,
        page: () {
          final actions = MusicActions.fromGet();
          return _DeepLinkBackScope(
            child: AlbumDetailView(
              albumId: Get.parameters['id'] ?? '',
              highlightTrackId: Get.parameters['track'],
              client: actions.client,
              onPlayAll: actions.playAll,
              onPlay: actions.play,
              onPlayNext: actions.playNext,
            ),
          );
        },
      ),
      GetPage(
        name: kMusicPlaylistRouteName,
        page: () {
          final actions = MusicActions.fromGet();
          return _DeepLinkBackScope(
            child: MusicPlaylistDetailView(
              playlistId: Get.parameters['id'] ?? '',
              client: actions.client,
              onPlayAll: actions.playAll,
              onPlay: actions.play,
              onPlayNext: actions.playNext,
            ),
          );
        },
      ),
    ];

/// Handles the back request of a deep-linked music page (contracts/app.md
/// Routes): when the route was pushed - typically under `/music` - back
/// pops as usual; when it was opened directly it is the first route, so
/// back would leave the app, and instead the page is replaced with `/music`.
class _DeepLinkBackScope extends StatelessWidget {
  const _DeepLinkBackScope({required this.child});

  final Widget child;

  @override
  Widget build(BuildContext context) {
    // Evaluated at build time, when the route is already in the navigator:
    // false only while nothing sits below this page.
    final canPop = ModalRoute.of(context)?.canPop ?? true;
    return PopScope(
      canPop: canPop,
      onPopInvokedWithResult: (didPop, result) {
        if (didPop) return;
        Get.offNamed<void>(kMusicViewRouteName);
      },
      child: child,
    );
  }
}
