
import 'package:flutter/material.dart';
import 'package:get/get.dart';
import 'package:path/path.dart' as p;
import 'package:seraph_app/src/search/search_controller.dart';
import 'package:seraph_app/src/widgets/fast_scroll.dart';
import 'package:seraph_app/src/media_player/media_bottom_bar.dart';

class SearchView extends StatelessWidget {
  
  static const routeName = '/search';

  const SearchView({super.key});

  @override
  Widget build(BuildContext context) {
    final MySearchController controller = Get.find();

    return Obx(() => Scaffold(
      bottomNavigationBar: const MediaBottomBar(),
      appBar: AppBar(
        title: TextField(
          controller: controller.queryTextController,
          focusNode: controller.searchFieldFocusNode,
          onChanged: controller.queryText.call,
          decoration: const InputDecoration(
            hintText: 'Search...',
            border: InputBorder.none,
          ),
        ),
        actions: [
          if (controller.queryText.isNotEmpty)
            IconButton(
              icon: const Icon(Icons.clear),
              onPressed: controller.clearSearch,
            ),
        ],
      ),
      body: controller.empty.value
          ? const Center(
              child: Column(
                spacing: 8,
                children: [
                  Icon(Icons.not_interested, size: 48),
                  Text('no results'),
                ],
              ),
            )
          : FastScroll(
            builder: (context, scroll) => ListView.builder(
              controller: scroll,
              itemCount: controller.fileResults.length,
              itemBuilder: (BuildContext context, int index) {
                final item = controller.fileResults[index];
                final filePath = item.path;
                final folderPath =
                    filePath != null ? p.dirname(filePath) : '';
                final folderName =
                    folderPath.isNotEmpty ? p.basename(folderPath) : '';
                final hasPath = filePath != null && filePath.isNotEmpty;

                return ListTile(
                  title: Text(
                    item.name ?? '',
                    overflow: TextOverflow.ellipsis,
                  ),
                  subtitle: folderName.isNotEmpty
                      ? Text(
                          folderName,
                          overflow: TextOverflow.ellipsis,
                        )
                      : null,
                  onTap: hasPath ? () => controller.openResultFile(item) : null,
                  trailing: hasPath && folderPath.isNotEmpty
                      ? IconButton(
                          icon: const Icon(Icons.folder_open),
                          tooltip: 'Open folder',
                          onPressed: () =>
                              controller.openResultFolder(folderPath),
                        )
                      : null,
                );
              },
            ),
          ),
    ));
  }

}