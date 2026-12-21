
import 'dart:developer' as developer;

import 'package:audio_service/audio_service.dart';
import 'package:flutter/material.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/file_browser/file_service.dart';
import 'package:seraph_app/src/media_player/audio_player_controller.dart';
import 'package:seraph_app/src/media_player/album_art.dart';
import 'package:seraph_app/src/media_player/audio_tags.dart';
import 'package:seraph_app/src/media_player/history_view.dart';
import 'package:seraph_app/src/media_player/queue_view.dart';
import 'package:seraph_app/src/share/share_controller.dart';
import 'package:seraph_app/src/share/share_sheet.dart';

class AudioPlayerView extends StatefulWidget {

  static const String routeName = '/player';
  
  const AudioPlayerView({super.key});

  @override
  State<AudioPlayerView> createState() => _AudioPlayerViewState();
}

class _AudioPlayerViewState extends State<AudioPlayerView> {

  /// The thumb position while the user drags. Kept local so playback (and the
  /// position stream) is not seeked on every change; a single seek happens on
  /// release.
  Duration? _dragPosition;

  /// Stable across rebuilds - a fresh [GlobalKey] each build would dispose the
  /// slider mid-drag.
  final GlobalKey _dismissKey = GlobalKey();

  String format(Duration d) => d.toString().split('.').first.padLeft(8, "0");

  @override
  Widget build(BuildContext context) {
    final AudioPlayerController controller = Get.find();

    return Dismissible(
      key: _dismissKey,
      direction: DismissDirection.down,
      onDismissed: (dir) => Get.back(),
      child: Scaffold(
        appBar: AppBar(
          backgroundColor: Theme.of(context).colorScheme.surfaceContainerHigh,
          leading: IconButton(
            icon: const Icon(Icons.expand_more),
            onPressed: () {
              Get.back();
            },
          ),
          actions: [
            // FR-023a: the now-playing screen offers the Share Sheet for
            // the current Track's file. The MIME is guessed from the
            // path's suffix - a MediaItem carries none.
            Obx(() {
              final item = controller.currentMediaItem.value;
              final path = item == null ? null : mediaItemPath(item);
              return IconButton(
                icon: const Icon(Icons.share),
                tooltip: 'Share',
                onPressed: item == null || path == null
                    ? null
                    : () async {
                        final fileService = Get.find<FileService>();
                        // R2-F2: a MediaItem carries no size, but every other
                        // Share placement carries the real one (listing/props)
                        // and the Android relay registers the file with
                        // ShareTarget.size. Resolve it here, before the sheet
                        // opens, with a WebDAV stat; a failed stat leaves the
                        // size null and the ShareTarget falls back to the
                        // documented 0-byte hint (`target.size ?? 0` in
                        // share_sheet.dart) - the content still streams and
                        // seeks fine either way.
                        int? size;
                        try {
                          size = (await fileService.stat(path))?.size;
                        } catch (err) {
                          developer.log('Share size lookup failed: $err',
                              name: 'seraph.share', error: err);
                        }
                        if (!context.mounted) {
                          return;
                        }
                        // FR-024: a share-link recipient who reached this
                        // screen (FileViewerView's MediaBottomBar) gets no
                        // Share link action - like every other placement,
                        // the share mode passes through.
                        showShareSheet(context, [
                          ShareTarget(
                            name: item.title,
                            serverPath: path,
                            mimeType: fileService.mimeTypeForPath(path),
                            size: size,
                          ),
                        ],
                            shareMode:
                                Get.find<ShareController>().shareMode.value);
                      },
              );
            }),
            IconButton(
              icon: const Icon(Icons.queue_music),
              tooltip: 'Queue',
              onPressed: () {
                showModalBottomSheet(
                  context: context,
                  isScrollControlled: true,
                  showDragHandle: true,
                  builder: (context) => const FractionallySizedBox(
                    heightFactor: 0.7,
                    child: QueueView(),
                  ),
                );
              },
            ),
            IconButton(
              icon: const Icon(Icons.history),
              tooltip: 'Recent playlists',
              onPressed: () => Get.toNamed(HistoryView.routeName),
            ),
            IconButton(icon: const Icon(Icons.close),
            onPressed: () {
              controller.closePlayer();
              Get.back();
            })
          ],
        ),
        body: Container(
          color: Theme.of(context).colorScheme.surfaceContainerHigh,
          child: Center(
            child: Column(
              mainAxisAlignment: MainAxisAlignment.center,
              spacing: 4,
              children: [
                Obx(() {
                  final item = controller.currentMediaItem.value;
                  final textTheme = Theme.of(context).textTheme;
                  final subtitle = [item?.artist, item?.album].whereType<String>().join(' · ');
                  final details = item == null ? '' : trackDetails(item);
                  return Padding(
                    padding: const EdgeInsets.symmetric(horizontal: 24),
                    child: Column(
                      children: [
                        LayoutBuilder(builder: (context, constraints) => AlbumArt(
                          item: item,
                          size: constraints.maxWidth.clamp(0, 320).toDouble(),
                        )),
                        const SizedBox(height: 24),
                        Text(item?.title ?? 'No Media',
                            style: textTheme.titleLarge,
                            textAlign: TextAlign.center,
                            maxLines: 2,
                            overflow: TextOverflow.ellipsis),
                        if (subtitle.isNotEmpty)
                          Text(subtitle,
                              style: textTheme.titleMedium,
                              textAlign: TextAlign.center,
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis),
                        if (details.isNotEmpty)
                          Text(details,
                              style: textTheme.bodySmall,
                              textAlign: TextAlign.center),
                        const SizedBox(height: 8),
                      ],
                    ),
                  );
                }),
                Obx(() {
                  final duration = controller.currentMediaItem.value?.duration;
                  final shown = _dragPosition ?? controller.position.value;
                  final max = duration?.inMilliseconds.toDouble() ?? 0;
                  final hasDuration = max > 0;
                  final value = hasDuration
                      ? shown.inMilliseconds.clamp(0, max.toInt()).toDouble()
                      : 0.0;
                  final buffered = hasDuration
                      ? controller.bufferedPosition.value.inMilliseconds
                          .clamp(value.toInt(), max.toInt())
                          .toDouble()
                      : 0.0;
                  return Slider(
                    max: hasDuration ? max : 1,
                    value: value,
                    secondaryTrackValue: hasDuration ? buffered : null,
                    onChangeStart: hasDuration
                        ? (value) => setState(
                            () => _dragPosition = Duration(milliseconds: value.round()))
                        : null,
                    onChanged: hasDuration
                        ? (value) => setState(
                            () => _dragPosition = Duration(milliseconds: value.round()))
                        : null,
                    onChangeEnd: hasDuration
                        ? (value) {
                            setState(() => _dragPosition = null);
                            controller.seek(Duration(milliseconds: value.round()));
                          }
                        : null,
                  );
                }),
                Row(
                  mainAxisAlignment: MainAxisAlignment.end,
                  children: [
                    Obx(() => Text(
                      "${format(_dragPosition ?? controller.position.value)} / ${format(controller.currentMediaItem.value?.duration ?? const Duration())}",
                      style: const TextStyle(fontFamily: 'monospace'),
                    ))
                  ],
                ),
                const SizedBox(height: 16),
                Row(
                  mainAxisAlignment: MainAxisAlignment.center,
                  spacing: 16,
                  children: [
                    Obx(() => IconButton(
                      icon: const Icon(Icons.shuffle),
                      tooltip: controller.shuffle.value ? 'Shuffle on' : 'Shuffle off',
                      isSelected: controller.shuffle.value,
                      onPressed: controller.toggleShuffle,
                    )),
                    Obx(() => IconButton(
                      icon: const Icon(Icons.skip_previous),
                      iconSize: 30,
                      onPressed: controller.currentIndex.value <= 0 && !_wraps(controller) ? null : controller.previous,
                    )),
                    Obx(() => IconButton.filledTonal(
                      icon: _playButtonIcon(controller.playing.value, controller.buffering.value),
                      iconSize: 50,
                      onPressed: controller.playing.value ? controller.pause : controller.play,
                    )),
                    Obx(() => IconButton(
                      icon: const Icon(Icons.skip_next),
                      iconSize: 30,
                      onPressed: controller.currentIndex.value >= controller.playlist.length - 1 && !_wraps(controller) ? null : controller.next,
                    )),
                    Obx(() {
                      final mode = controller.repeatMode.value;
                      return IconButton(
                        icon: Icon(mode == AudioServiceRepeatMode.one ? Icons.repeat_one : Icons.repeat),
                        tooltip: switch (mode) {
                          AudioServiceRepeatMode.one => 'Repeat track',
                          AudioServiceRepeatMode.all => 'Repeat queue',
                          _ => 'No repeat',
                        },
                        isSelected: mode != AudioServiceRepeatMode.none,
                        onPressed: controller.cycleRepeat,
                      );
                    }),
                  ]
                )
              ]
            ),
          ),
        ),
      ),
    );
  }

  /// With repeat or shuffle on, previous/next work past the queue's ends.
  bool _wraps(AudioPlayerController c) =>
      c.shuffle.value || c.repeatMode.value != AudioServiceRepeatMode.none;

  Widget _playButtonIcon(bool playing, bool buffering) {
    if (buffering) {
      return const SizedBox(
        width: 50,
        height: 50,
        child: CircularProgressIndicator(
          strokeWidth: 2.5,
        ),
      );
    }
    return playing ? const Icon(Icons.pause) : const Icon(Icons.play_arrow);
  }
}
