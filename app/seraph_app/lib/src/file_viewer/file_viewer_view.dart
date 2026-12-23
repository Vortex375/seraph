import 'package:flutter/material.dart';
import 'package:get/get.dart';
import 'package:media_kit_video/media_kit_video.dart';
import 'package:seraph_app/src/chat/refine_image.dart';
import 'package:seraph_app/src/file_browser/file_browser_controller.dart';
import 'package:seraph_app/src/file_viewer/file_viewer_controller.dart';
import 'package:seraph_app/src/gallery/gallery_tile.dart'
    show galleryThumbnailSize;
import 'package:seraph_app/src/gallery/hdr_photo_view.dart';
import 'package:seraph_app/src/gallery/photo_pager_arrows.dart';
import 'package:seraph_app/src/gallery/web_photo_view.dart';
import 'package:seraph_app/src/media_player/media_bottom_bar.dart';
import 'package:seraph_app/src/media_player/video_player_controller.dart';
import 'package:seraph_app/src/share/share_sheet.dart';

import '../file_browser/file_service.dart';

class FileViewerView extends StatelessWidget{
  
  static const String routeName = '/view';
  final String? tag;

  const FileViewerView({super.key, this.tag});

  @override
  Widget build(BuildContext context) {
    final FileService fileService = Get.find();
    final FileViewerController controller = Get.find(tag: tag);
    final FileBrowserController fileBrowserController = Get.find();
    final VideoPlayerController videoPlayerController = Get.find();

    final Widget? previewWidget = fileBrowserController.getPreviewWidget();

    return Obx(() => Scaffold(
      appBar: !controller.isUiVisible.value ? null : AppBar(
        leading: videoPlayerController.open.value ? IconButton(onPressed: videoPlayerController.stop, icon: const Icon(Icons.arrow_back)) : null,
        backgroundColor: Colors.transparent,
        actions: [
          // Follows the current page: image files only.
          AnimatedBuilder(
            animation: controller.pageController,
            builder: (context, _) => Obx(() {
              final pages = controller.pageController;
              final page = pages.hasClients &&
                      pages.position.hasContentDimensions
                  ? pages.page!.round()
                  : controller.initialIndex;
              if (page < 0 ||
                  page >= controller.files.length ||
                  !fileService.isImageFile(controller.files[page])) {
                return const SizedBox.shrink();
              }
              final file = controller.files[page];
              return RefineImageButton(
                sources: () async => [
                  (
                    filename: file.name ?? file.path!.split('/').last,
                    loadBytes: () => fileService.fetchFileBytes(file.path!),
                    preview: null,
                  ),
                ],
              );
            }),
          ),
          // FR-004: the Share button replaced the standalone Open with
          // button; the sheet carries Open with for the open file.
          IconButton(
            icon: const Icon(Icons.share),
            tooltip: 'Share',
            onPressed: () {
              final page = controller.pageController.page?.toInt() ??
                  controller.initialIndex;
              if (page < 0 || page >= controller.files.length) {
                return;
              }
              showShareSheet(
                  context, [shareTargetForFile(controller.files[page])]);
            },
          ),
        ],
      ),
      extendBody: true,
      extendBodyBehindAppBar: true,
      body: Obx(() {
        if (controller.isMissing.value) {
          // FR-009: the linked file is gone - a message, not an error page.
          return const Center(child: Text(kNoLongerAvailable));
        }
        return PhotoPagerArrows(
        controller: controller.pageController,
        itemCount: controller.files.length,
        visible: controller.isUiVisible.value && !controller.isZoomedIn.value,
        child: PageView.builder(
        controller: controller.pageController,
        itemCount: controller.files.length,
        // Disable swipe when zoomed
        physics: controller.isZoomedIn.value ? const NeverScrollableScrollPhysics() : const PageScrollPhysics(),
        itemBuilder: (context, index) {
          final file = controller.files[index];
          if (fileService.isImageFile(file)) {
            // Web: the browser's own image pipeline renders the gain map -
            // an <img> over the fetched bytes (spec: the web counterpart of
            // the native platform view). No Hero (approved), and the tap
            // detector sits here because the web element claims no taps.
            if (useWebPhotoView) {
              return GestureDetector(
                onTap: controller.toggleUiVisible,
                child: HdrPhotoPageWeb(
                  fetch: () => fileService.fetchFileBytes(file.path!),
                  onToggleUi: controller.toggleUiVisible,
                  onZoomChanged: (z) => controller.isZoomedIn.value = z,
                  onResetZoom: () {
                    controller.isZoomedIn.value = false;
                    controller.transformationController.value =
                        Matrix4.identity();
                  },
                  thumbnail: Image.network(
                    fileService.getPreviewUrl(file.path!,
                        galleryThumbnailSize, galleryThumbnailSize),
                    headers: fileService.getRequestHeadersSync(),
                    fit: BoxFit.contain,
                    errorBuilder: (context, error, stackTrace) =>
                        const SizedBox.shrink(),
                  ),
                ),
              );
            }
            // Android: the native HDR platform view - the same path the
            // gallery viewer uses (spec: the file viewer's WebDAV fetch is
            // the only difference, and fetchFileBytes provides it). No
            // Hero: approved to drop - a platform view cannot serve as a
            // Hero child mid-flight anyway. Elsewhere: the unchanged
            // Flutter rendering.
            if (hdrPhotoNativeAvailable) {
              return HdrPhotoPage(
                fetch: () => fileService.fetchFileBytes(file.path!),
                onToggleUi: controller.toggleUiVisible,
                onZoomChanged: (z) => controller.isZoomedIn.value = z,
                onResetZoom: () {
                  controller.isZoomedIn.value = false;
                  controller.transformationController.value =
                      Matrix4.identity();
                },
                thumbnail: Image.network(
                  fileService.getPreviewUrl(
                      file.path!, galleryThumbnailSize, galleryThumbnailSize),
                  headers: fileService.getRequestHeadersSync(),
                  fit: BoxFit.contain,
                  errorBuilder: (context, error, stackTrace) =>
                      const SizedBox.shrink(),
                ),
              );
            }
            return Center(
              child: Hero(
                tag: "preview:${file.path}",
                child: GestureDetector(
                  onTap: controller.toggleUiVisible,
                  child: Obx(() => InteractiveViewer(
                    transformationController: controller.transformationController,
                    maxScale: 4.0,
                    // Disable pan when not zoomed
                    panEnabled: controller.isZoomedIn.value,
                    child: fileService.getImage(file.path!, (context, child, loadingProgress) =>
                      (loadingProgress == null) ? SizedBox.expand(child: child) : (index == controller.initialIndex ? previewWidget : null) ?? Container())
                  )),
                ),
              ),
            );
          } else if (fileService.isAudioFile(file)) {
            // The only page here with the mini player: it is the playback
            // control for the Play button.
            return Column(
              children: [
                Expanded(
                  child: Column(
                    mainAxisAlignment: MainAxisAlignment.center,
                    children: [
                      Text('${file.name}'),
                      const SizedBox(height: 16),
                      ElevatedButton(
                        onPressed: () {
                          controller.playAudioFile(index);
                        }, 
                        child: const Text('Play')
                      )
                    ]
                  ),
                ),
                const MediaBottomBar(),
              ],
            );
          } else if (fileService.isVideoFile(file)) {
            return Obx(() { 
              if (videoPlayerController.open.value) {
                return SafeArea(
                  child: Center(
                    child: Padding(
                      padding: const EdgeInsets.only(bottom: 8),
                      child: SizedBox.expand(
                        child: Video(
                          controller: videoPlayerController.controller,
                          controls: MaterialVideoControls,
                        ),
                      ),
                    ),
                  ),
                );
              } else {
                return Center(
                  child: Column(
                    mainAxisAlignment: MainAxisAlignment.center,
                    children: [
                      Text('${file.name}'),
                      const SizedBox(height: 16),
                      ElevatedButton(
                        onPressed: () {
                          videoPlayerController.openFile(file.path!);
                        }, 
                        child: const Text('Play')
                      )
                    ]
                  ),
                );
              }
            });
          } else {
            return Center(child: Text('File Viewer ${file.name}'));
          }
        },
      ),
      );
      }),
    ));
  }
}