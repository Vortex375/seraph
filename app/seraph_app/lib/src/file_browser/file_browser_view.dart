
import 'package:flutter/material.dart';
import 'package:flutter_breadcrumb/flutter_breadcrumb.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/app_bar/app_bar.dart';
import 'package:seraph_app/src/file_browser/file_browser_controller.dart';
import 'package:seraph_app/src/file_browser/file_browser_grid_view.dart';
import 'package:seraph_app/src/file_browser/file_browser_list_view.dart';
import 'package:seraph_app/src/file_browser/file_service.dart';
import 'package:seraph_app/src/file_browser/selection_controller.dart';
import 'package:seraph_app/src/media_player/media_bottom_bar.dart';
import 'package:seraph_app/src/search/search_view.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';
import 'package:seraph_app/src/share/share_controller.dart';
import 'package:seraph_app/src/share/share_sheet.dart';
import 'package:webdav_client/webdav_client.dart';

class FileBrowserView extends StatelessWidget {

  static const routeName = '/files';

  // Breadcrumb row and progress line under the app bar. The bar's
  // preferredSize must match their real height, or the toolbar gets squeezed.
  static const double _breadCrumbHeight = 40;
  static const double _bottomHeight = _breadCrumbHeight + 4;
  
  const FileBrowserView({super.key});

  List<File> _selectedFiles(
      FileBrowserController controller, SelectionController selectionController) {
    return controller.files.value
        .where((f) => selectionController.isSelected(f.path))
        .toList();
  }

  Future<void> _enqueueSelected(
      FileBrowserController controller,
      SelectionController selectionController,
      {required bool playNext}) async {
    final files = _selectedFiles(controller, selectionController);
    await controller.enqueue(files, playNext: playNext);
    selectionController.clearSelection();
  }

  /// The selection bar's Share (T043, FR-016): the Share Sheet for every
  /// selected item, targets built like the list/grid item menus'. A single
  /// selection keeps FR-015's existing-share behaviour; share mode passes
  /// through like every other placement (FR-024). The selection survives
  /// the sheet - sharing does not consume it.
  void _shareSelection(BuildContext context,
      FileBrowserController controller, SelectionController selectionController) {
    final targets = _selectedFiles(controller, selectionController)
        .map(shareTargetForFile)
        .toList();
    showShareSheet(context, targets);
  }

  List<BreadCrumbItem> _breadCrumbItems(String path) {    final ShareController shareController = Get.find();

    if (!path.startsWith("/")) {
      path = "/$path";
    }

    var split = path.split("/");
    List<BreadCrumbItem> ret = [];
    final start = shareController.shareMode.value ? 1 : 0;
    for (var i = start; i < split.length; i++) {
      if (i != start && split[i] == '') {
        continue;
      }
      final index = i;
      ret.add(BreadCrumbItem(
        content: Padding(
          padding: const EdgeInsets.all(8),
          child: i == start ? const Icon(Icons.home) : Text(split[i])
        ), 
        onTap: () {
          var newPath = split.sublist(0, index + 1).join('/');
          if (newPath == '') {
            newPath = '/';
          }
          Get.find<FileBrowserController>().navigateTo(newPath);
        }
      ));
    }

    if (ret.isEmpty) {
      ret.add(BreadCrumbItem(content: Container()));
    }

    return ret;
  }
  
  @override
  Widget build(BuildContext context) {
    SettingsController settings = Get.find();
    FileBrowserController controller = Get.find();
    SelectionController selectionController = Get.find();
    ShareController shareController = Get.find();

    final List<Widget> bottoms = [];
    bottoms.add(Obx(() => SizedBox(
      width: double.infinity,
      height: _breadCrumbHeight,
      child: Align(
        alignment: Alignment.centerLeft,
        child: BreadCrumb(
          items: _breadCrumbItems(controller.path.value),
          divider: const Icon(Icons.chevron_right),
          overflow: ScrollableOverflow(
            reverse: true
          ),
        ),
      ),
    )));

    bottoms.add(Obx(() {
      if (controller.status.value.isLoading) {
        return const LinearProgressIndicator();
      } else {
        return const SizedBox(height: 4);
      }
    }));
    
    return PopScope(
      canPop: false,
      //TODO: replace with goBack()
      onPopInvokedWithResult: (didPop, result) => controller.goUp(),
      child: Obx(() => Scaffold(
        appBar: selectionController.isSelecting.value
          ? AppBar(
            backgroundColor: Theme.of(context).primaryColor,
            foregroundColor: Theme.of(context).colorScheme.onPrimary,
            title: Text('${selectionController.numSelected} Selected'),
            leading: IconButton(onPressed: selectionController.clearSelection, icon: const Icon(Icons.cancel)),
            actions: [
              Obx(() {
                final fileService = Get.find<FileService>();
                final selected = _selectedFiles(controller, selectionController);
                final hasAudio = selected.any(
                    (f) => (f.isDir ?? false) || fileService.isAudioFile(f));
                return Row(children: [
                  IconButton(
                    icon: const Icon(Icons.playlist_play),
                    tooltip: 'Play next',
                    onPressed: hasAudio
                        ? () => _enqueueSelected(controller, selectionController,
                            playNext: true)
                        : null,
                  ),
                  IconButton(
                    icon: const Icon(Icons.queue_music),
                    tooltip: 'Add to queue',
                    onPressed: hasAudio
                        ? () => _enqueueSelected(controller, selectionController,
                            playNext: false)
                        : null,
                  ),
                  if (canShare(selected.map(shareTargetForFile).toList()))
                    IconButton(
                      icon: const Icon(Icons.share),
                      tooltip: 'Share',
                      onPressed: () => _shareSelection(context, controller,
                          selectionController),
                    ),
                ]);
              }),
            ],
            bottom: PreferredSize(
              preferredSize: const Size.fromHeight(_bottomHeight),
              child: Column(
                mainAxisAlignment: MainAxisAlignment.start,
                mainAxisSize: MainAxisSize.max,
                crossAxisAlignment: CrossAxisAlignment.start,
                children: bottoms,
              ),
            ),
          )
          : seraphAppBar(context, 
            name: 'Cloud Files', 
            routeName: FileBrowserView.routeName, 
            actions: [
              if (!shareController.shareMode.value) IconButton(
                icon: const Icon(Icons.search),
                tooltip: 'Search',
                onPressed: () {
                  Get.toNamed(SearchView.routeName);
                },
              ),
              Obx(() => IconButton(
                icon: Icon(settings.fileBrowserViewMode.value == 'grid' ? Icons.list : Icons.grid_view),
                tooltip: settings.fileBrowserViewMode.value == 'grid' ? 'List View' : 'Grid View',
                onPressed: () {
                  settings.setFileBrowserViewMode(settings.fileBrowserViewMode.value == 'grid' ? 'list' : 'grid');
                },
              )),
              PopupMenuButton(
                itemBuilder: (builder) => [
                  PopupMenuItem(
                    onTap: controller.loadFiles,
                    child: const Row(
                      children: [
                        Icon(Icons.refresh),
                        Expanded(child: Text('Refresh')),
                      ],
                    )
                  ),
                  PopupMenuItem(
                    onTap: controller.download,
                    child: const Row(
                      children: [
                        Icon(Icons.download),
                        Expanded(child: Text('Download')),
                      ],
                    )
                  )
                ]
              )
            ],
            bottom: PreferredSize(
              preferredSize: const Size.fromHeight(_bottomHeight),
              child: Column(
                mainAxisAlignment: MainAxisAlignment.start,
                mainAxisSize: MainAxisSize.max,
                children: bottoms,
              ),
            )
          ),

        bottomNavigationBar: const MediaBottomBar(),
        
        body: Obx(() => controller.isMissing.value
            // FR-009: the linked folder is gone - a message, not an error.
            ? Center(
                child: Text(shareController.shareMode.value
                    ? kNothingHere
                    : kNoLongerAvailable))
            : settings.fileBrowserViewMode.value == 'grid'
          ? GestureDetector(
            behavior: HitTestBehavior.translucent,
            onScaleStart: (details) {
              controller.gridViewSizeInitial = controller.gridViewSize.value;
            },
            onScaleUpdate: (details) {
              var size = controller.gridViewSizeInitial * details.scale;
              if (size < 50) {
                size = 50;
              }
              if (size > 500) {
                size = 500;
              }
              controller.gridViewSize(size);
            },
            child: FileBrowserGridView(
              fileService: Get.find(),
              selectionController: selectionController,
              items: controller.files.value,
              gridSize: controller.gridViewSize.value,
            ),
          )
          : FileBrowserListView(
            fileService: Get.find(),
            selectionController: selectionController,
            items: controller.files.value,
          ),
        )
      ))
    );
  }

}