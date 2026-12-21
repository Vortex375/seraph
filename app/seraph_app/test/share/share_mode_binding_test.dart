// T052 walkthrough finding: the share-mode `/share` route binding registered
// only the tagged FileViewerController, while ShareView's single-file branch
// (FileViewerView) unconditionally `Get.find()`s a VideoPlayerController -
// opening any single-file share link crashed the recipient view ("not found.
// You need to call Get.put(...)"). The binding now registers both; this test
// runs the real share-mode route bindings and asserts the viewer's
// dependencies exist afterwards.

import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart' hide Response;
import 'package:seraph_app/src/app.dart';
import 'package:seraph_app/src/file_browser/file_browser_controller.dart';
import 'package:seraph_app/src/file_browser/file_service.dart';
import 'package:seraph_app/src/file_viewer/file_viewer_controller.dart';
import 'package:seraph_app/src/file_viewer/file_viewer_view.dart';
import 'package:seraph_app/src/login/login_controller.dart';
import 'package:seraph_app/src/media_player/video_player_controller.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';
import 'package:seraph_app/src/share/share_controller.dart';

import '../gallery/gallery_test_support.dart';

/// A [FileService] that never touches the network; the controllers' onInit
/// only register it.
class _StubFileService extends FileService {
  _StubFileService(super.settings, super.login, super.share);
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  setUp(() {
    Get.testMode = true;
    Get.reset();
  });

  tearDown(Get.reset);

  // The controllers' onInit reads, minus the VideoPlayerController under
  // test: registering it here would mask the missing binding put.
  void registerViewerDependencies() {
    Get.put<SettingsController>(FakeSettingsController());
    Get.put<LoginController>(FakeLoginController());
    Get.put<ShareController>(FakeShareController());
    Get.put(FileBrowserController());
    Get.put<FileService>(_StubFileService(Get.find(), Get.find(), Get.find()));
  }

  test('the share-mode /share binding registers the single-file viewer deps',
      () {
    registerViewerDependencies();

    final sharePage = shareModePages()
        .firstWhere((page) => page.name == ShareController.routeName);
    sharePage.binding!.dependencies();

    expect(Get.isRegistered<FileViewerController>(tag: 'shareview'), isTrue);
    expect(Get.isRegistered<VideoPlayerController>(), isTrue,
        reason: 'FileViewerView (ShareView\'s isDir=false branch) '
            'Get.find()s a VideoPlayerController unconditionally');
  });

  test('the share-mode /view binding registers the viewer deps too', () {
    registerViewerDependencies();

    final viewPage = shareModePages()
        .firstWhere((page) => page.name == FileViewerView.routeName);
    viewPage.binding!.dependencies();

    expect(Get.isRegistered<FileViewerController>(), isTrue);
    expect(Get.isRegistered<VideoPlayerController>(), isTrue);
  });
}