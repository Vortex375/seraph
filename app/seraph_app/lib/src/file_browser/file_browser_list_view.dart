
import 'package:flutter/material.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/file_browser/file_browser_controller.dart';
import 'package:seraph_app/src/file_browser/file_service.dart';
import 'package:seraph_app/src/file_browser/selection_controller.dart';
import 'package:seraph_app/src/share/share_controller.dart';
import 'package:seraph_app/src/share/share_sheet.dart';
import 'package:webdav_client/webdav_client.dart';
import 'package:seraph_app/src/widgets/fast_scroll.dart';

class FileBrowserListView extends StatelessWidget{

  final SelectionController selectionController;
  final FileService fileService;
  final List<File> items;

  const FileBrowserListView({
    super.key, 
    required this.selectionController, 
    required this.fileService,
    required this.items,
  });

  @override
  Widget build(BuildContext context) {
    ShareController shareController = Get.find();
    
    return FastScroll(
      controller: Get.find<FileBrowserController>().scrollController,
      label: FastScroll.letter([for (final f in items) f.name ?? '']),
      builder: (context, scroll) => ListView.builder(
        controller: scroll,
        itemCount: items.length,
        itemBuilder: (BuildContext context, int index) {
          final item = items[index];
          final selected = selectionController.isSelected(item.path);
    
          final bool hasPreview = fileService.isImageFile(item);
          final Widget icon;
          if (item.isDir ?? false) {
            // icon = const SizedBox(height: 64, width: 64);
            icon = const Icon(Icons.folder, size: 24);
          } else if (hasPreview) {
            icon = fileService.getPreviewImage(item.path!, 64, 64);
          } else {
            icon = const Icon(Icons.description, size: 24);
          }
    
          return ListTile(
              contentPadding: const EdgeInsets.symmetric(horizontal: 16.0, vertical: 4.0),
              title: Text('${item.name}', overflow: TextOverflow.ellipsis),
              leading: Row(
                mainAxisSize: MainAxisSize.min,
                children: [
                  if (selectionController.isSelecting.value) Checkbox(
                    value: selected, 
                    onChanged: (v) => selectItem(item, v ?? false)
                  ),
                  if (selectionController.isSelecting.value) const SizedBox(width: 4),
                  if (hasPreview) Hero(tag: "preview:${item.path}", child: icon) else icon,
                ],
              ),
              trailing: Obx(() {
                final shared = shareController.isShared(item.path!);
                final canQueue =
                    (item.isDir ?? false) || fileService.isAudioFile(item);
                final canShareItem = canShare([shareTargetForFile(item)]);
                return Row(mainAxisSize: MainAxisSize.min, children: [
                  if (shared)
                    // The shared-item badge opens the Share Sheet too: the
                    // item already has a share, so the sheet reads "Show
                    // share link" (FR-015).
                    IconButton(
                      icon: const Icon(Icons.share),
                      onPressed: () => _openShareSheet(context, item),
                    ),
                  if ((!shared && canShareItem) || canQueue)
                    PopupMenuButton(
                      itemBuilder: (builder) => [
                        if (!shared && canShareItem)
                          PopupMenuItem(
                            onTap: () => _openShareSheet(context, item),
                            child: const Row(
                              children: [
                                Icon(Icons.share),
                                Expanded(child: Text('Share')),
                              ],
                            ),
                          ),
                        if (canQueue) ...[
                          PopupMenuItem(
                            onTap: () => Get.find<FileBrowserController>()
                                .enqueue([item], playNext: true),
                            child: const Row(
                              children: [
                                Icon(Icons.playlist_play),
                                Expanded(child: Text('Play next')),
                              ],
                            ),
                          ),
                          PopupMenuItem(
                            onTap: () => Get.find<FileBrowserController>()
                                .enqueue([item], playNext: false),
                            child: const Row(
                              children: [
                                Icon(Icons.queue_music),
                                Expanded(child: Text('Add to queue')),
                              ],
                            ),
                          ),
                        ],
                      ],
                    ),
                ]);
              }),
              onTap: () {
                final FileBrowserController controller = Get.find();
                if (hasPreview) {
                  controller.setPreviewWidgetFactory(() => fileService.getPreviewImage(item.path!, 64, 64));
                } else {
                  controller.setPreviewWidgetFactory(null);
                }
                controller.openItem(item);
              },
              onLongPress: () => selectItem(item, ! selected),
            );
        },
      ),
    );
  }

  /// The per-item Share (FR-002): the Share Sheet for this one item, with
  /// the share mode and any existing share of exactly it (FR-015, FR-024).
  void _openShareSheet(BuildContext context, File item) {
    showShareSheet(context, [shareTargetForFile(item)]);
  }

  void selectItem(File item, bool selected) {
    final path = item.path;
    if (selected && path != null) {
      selectionController.add(path);
    } else if (path != null) {
      selectionController.remove(path);
    }
  }

}