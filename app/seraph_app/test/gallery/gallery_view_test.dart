import 'dart:async';

import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart' hide Response;
import 'package:seraph_app/src/chat/chat_service.dart';
import 'package:seraph_app/src/file_browser/file_browser_controller.dart';
import 'package:seraph_app/src/file_browser/file_browser_view.dart';
import 'package:seraph_app/src/file_viewer/file_viewer_view.dart';
import 'package:seraph_app/src/gallery/gallery_grid_controller.dart';
import 'package:seraph_app/src/gallery/gallery_image_loader.dart';
import 'package:seraph_app/src/gallery/gallery_item_display.dart';
import 'package:seraph_app/src/gallery/gallery_models.dart';
import 'package:seraph_app/src/gallery/gallery_people_view.dart';
import 'package:seraph_app/src/gallery/gallery_photo_viewer.dart';
import 'package:seraph_app/src/gallery/gallery_search_controller.dart';
import 'package:seraph_app/src/gallery/gallery_service.dart';
import 'package:seraph_app/src/gallery/gallery_tile.dart';
import 'package:seraph_app/src/gallery/gallery_view.dart';
import 'package:seraph_app/src/gallery/local/local_image_loader.dart';
import 'package:seraph_app/src/gallery/local/local_scan_service.dart';
import 'package:seraph_app/src/gallery/local/local_source.dart';
import 'package:seraph_app/src/gallery/mirror/gallery_erase_service.dart';
import 'package:seraph_app/src/gallery/mirror/gallery_mirror.dart';
import 'package:seraph_app/src/gallery/mirror/gallery_mirror_database.dart';
import 'package:seraph_app/src/login/login_controller.dart';
import 'package:seraph_app/src/settings/settings_controller.dart';
import 'package:seraph_app/src/share/share_controller.dart';
import 'package:seraph_app/src/share/share_sheet.dart';

import 'gallery_test_support.dart';

/// Widget tests here assert *rendering* against a pre-populated mirror. What
/// the gallery shows, in what order, and how much of it, is decided by
/// [GalleryGridController] and tested at that seam in
/// `gallery_grid_controller_test.dart`.
void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  late GalleryMirrorDatabase db;
  late GalleryMirror mirror;
  late GalleryGridController controller;

  Future<void> setUpGallery(
      {int itemCount = 0,
      FakeLocalSource? localSource,
      String placeCountryCode = '',
      String placeAdmin1Code = '',
      int placeLocalityId = 0,
      String placeLocality = '',
      ShareController? shareController}) async {
    Get.testMode = true;
    Get.reset();

    db = openTestMirrorDatabase();
    mirror = GalleryMirror(db);
    if (itemCount > 0) {
      await populateMirror(
        db,
        count: itemCount,
        placeCountryCode: placeCountryCode,
        placeAdmin1Code: placeAdmin1Code,
        placeLocalityId: placeLocalityId,
        placeLocality: placeLocality,
      );
    }

    final dio = Dio();
    dio.interceptors.add(InterceptorsWrapper(onRequest: (options, handler) {
      handler.resolve(Response(requestOptions: options, data: onePixelPng));
    }));

    // get 4.7 does not replace an existing registration when a later
    // Get.put hands it a SUBTYPE instance (verified), so a test needing
    // another ShareController passes it here instead of re-putting.
    Get.put<ShareController>(shareController ?? FakeShareController());
    Get.put<SettingsController>(FakeSettingsController());
    Get.put<LoginController>(FakeLoginController());
    // The real app puts the file browser controller in initial_binding.dart;
    // the file-row test's direct viewer open resets its open-item cursor.
    Get.put(FileBrowserController());
    Get.put(GalleryImageLoader(
      Get.find<SettingsController>(),
      Get.find<LoginController>(),
      db,
      dio: dio,
    ));
    Get.put(LocalImageLoader(localSource));

    controller = GalleryGridController(
      mirror: mirror,
      eraseService: GalleryEraseService(mirror, FakeGalleryUploadBackend(), null),
      localScanService: localSource == null
          ? null
          : LocalScanService(mirror, localSource: localSource),
    );
    Get.put(controller);
    await controller.open();
  }

  tearDown(() async {
    await db.close();
    Get.reset();
    // Flutter's ImageCache is a process-wide singleton, not scoped to a
    // test: two tests using the same device-photo identity (relativePath,
    // displayName, tile size) would otherwise see the second one silently
    // reuse the first's cached decode and never call the Local Source at
    // all - exactly the false pass ticket 28's tests would produce without
    // this.
    PaintingBinding.instance.imageCache.clear();
    PaintingBinding.instance.imageCache.clearLiveImages();
    // Clear any SystemChannels.platform mock a test installed (the
    // full-screen-toggle test does) so it cannot leak into the next test.
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(SystemChannels.platform, null);
  });

  Future<void> openFilterMenu(WidgetTester tester, String item) async {
    await tester.tap(find.byTooltip('Filter'));
    await tester.pumpAndSettle();
    await tester.tap(find.text(item));
    await tester.pumpAndSettle();
  }

  /// A search controller whose server knows Anna (photos 0 and 2) and an
  /// unnamed person.
  GallerySearchController putSearch() {
    final dio = Dio();
    dio.interceptors.add(InterceptorsWrapper(onRequest: (options, handler) {
      handler.resolve(Response(
        requestOptions: options,
        statusCode: 200,
        data: options.path.endsWith('/people')
            ? {
                'people': [
                  {'id': 'p1', 'name': 'Anna', 'photoCount': 2},
                  {'id': 'p2', 'name': '', 'photoCount': 1},
                ]
              }
            : options.path.endsWith('/search')
                ? {
                    'items': [
                      for (final i in [0, 2])
                        {
                          'providerId': 'space-a',
                          'path': '/Photos/photo-$i.jpg',
                          'score': 1
                        }
                    ]
                  }
                : {
                    'analysed': 3,
                    'pending': 0,
                    'failed': 0,
                    'tags': ['pet', 'beach'],
                  },
      ));
    }));
    final search = GallerySearchController(
        GalleryService(FakeSettingsController(), FakeLoginController(),
            dio: dio),
        mirror);
    search.available.value = true;
    return Get.put(search);
  }

  Widget wrap() {
    return GetMaterialApp(
      // `initialRoute` (rather than `home:`) so the Gallery route carries
      // `settings.name == GalleryView.routeName`, which is what `Get.until`
      // in the folder-jump callback predicates on. The Gallery is still the
      // first thing on screen.
      initialRoute: GalleryView.routeName,
      getPages: [
        GetPage(
          name: GalleryView.routeName,
          page: () => const GalleryView(),
        ),
        GetPage(
          name: GalleryPhotoViewerView.routeName,
          page: () => GalleryPhotoViewerView(
            initialIndex: int.tryParse(Get.parameters['index'] ?? '') ?? 0,
          ),
        ),
        GetPage(
          name: GalleryPeopleView.routeName,
          page: () => const GalleryPeopleView(),
        ),
        // A minimal stand-in: the folder-jump test asserts the route, not the
        // file browser's contents, so the page does not stand up the real
        // FileBrowserView (which would `Get.find` controllers the test does
        // not register).
        GetPage(
          name: FileBrowserView.routeName,
          page: () => const Scaffold(body: SizedBox.shrink()),
        ),
        // The file-row test asserts the route too, so the file viewer gets the
        // same minimal stand-in.
        GetPage(
          name: FileViewerView.routeName,
          page: () => const Scaffold(body: SizedBox.shrink()),
        ),
      ],
    );
  }

  /// The grid's column count comes from the width it is actually laid out in,
  /// so a test about layout has to change the surface, not just MediaQuery.
  Future<void> useWindow(WidgetTester tester, Size size) async {
    await tester.binding.setSurfaceSize(size);
    addTearDown(() => tester.binding.setSurfaceSize(null));
  }

  testWidgets('an empty gallery explains itself and offers folder setup',
      (tester) async {
    await setUpGallery();
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    expect(
        find.textContaining('No photos in your gallery yet'), findsOneWidget);
    expect(find.text('Choose folders'), findsOneWidget);
  });

  testWidgets('the grid shows a tile per item, newest first', (tester) async {
    await setUpGallery(itemCount: 12);
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    expect(controller.totalCount.value, 12);
    // Only the on-screen tiles are built - the grid is lazy - so assert that
    // some tiles rendered and that the first one is the newest item.
    expect(find.byType(GalleryTile), findsWidgets);

    final firstTile =
        tester.widgetList<GalleryTile>(find.byType(GalleryTile)).first;
    expect(firstTile.item!.path, controller.itemAt(0)!.path);
  });

  testWidgets('a date heading says roughly where in history the user is',
      (tester) async {
    await setUpGallery(itemCount: 30);
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    final newest = controller.knownDateAt(0)!;
    final expected = '${_monthName(newest.month)} ${newest.year}';
    expect(find.text(expected), findsOneWidget);
  });

  testWidgets('a scrubber is available to jump to a point in time',
      (tester) async {
    await setUpGallery(itemCount: 60);
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    final handle = find.byKey(const Key('fast-scroll-handle'));
    expect(handle, findsOneWidget);

    final before = tester.getTopLeft(handle).dy;
    await tester.drag(handle, const Offset(0, 400));
    await tester.pumpAndSettle();

    expect(tester.getTopLeft(handle).dy, greaterThan(before),
        reason: 'dragging the scrubber must move it, and the grid with it');
  });

  testWidgets('an unsupported photo shows a placeholder with the reason',
      (tester) async {
    await setUpGallery();
    await insertMirrorItem(db,
        path: '/Photos/raw.dng', capturedAt: 1770000000, unsupported: 'format');
    await controller.reload();

    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    expect(find.text('This file format cannot be displayed'), findsOneWidget);
  });

  testWidgets('tapping a photo opens it full screen', (tester) async {
    await setUpGallery(itemCount: 6);
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    await tester.tap(find.byType(GalleryTile).first);
    await tester.pumpAndSettle();

    expect(find.byType(GalleryPhotoViewerView), findsOneWidget);
    expect(Get.currentRoute, startsWith(GalleryPhotoViewerView.routeName));
    expect(Get.parameters['index'], '0');
  });

  testWidgets('the viewer swipes through photos in the grid order',
      (tester) async {
    await setUpGallery(itemCount: 6);
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    await tester.tap(find.byType(GalleryTile).first);
    await tester.pumpAndSettle();

    // The viewer pages over the same list, so page N is grid index N.
    final page = find.byType(PageView);
    expect(page, findsOneWidget);
    expect(tester.widget<PageView>(page).controller!.initialPage, 0);

    await tester.fling(page, const Offset(-400, 0), 1000);
    await tester.pumpAndSettle();

    expect(tester.widget<PageView>(page).controller!.page!.round(), 1);
  });

  testWidgets('zooming a photo gates panning and the swipe-to-next gesture',
      (tester) async {
    await setUpGallery(itemCount: 3);
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    await tester.tap(find.byType(GalleryTile).first);
    await tester.pumpAndSettle();

    final page = find.byType(PageView);
    final photoPage = find.byType(GalleryPhotoPage).first;
    InteractiveViewer viewer() => tester.widget<InteractiveViewer>(
          find.descendant(
              of: photoPage, matching: find.byType(InteractiveViewer)),
        );

    // At 1×: the page swipes, the photo does not pan.
    expect(tester.widget<PageView>(page).physics, isA<PageScrollPhysics>(),
        reason: 'at 1× the PageView must reclaim the swipe');
    expect(viewer().panEnabled, isFalse,
        reason: 'at 1× the photo must not pan, so a drag always pages');

    // Pinch out (two fingers moving apart) to zoom in past 1×. The
    // InteractiveViewer clamps to its maxScale of 4, so a generous spread
    // is enough to cross the threshold the shared controller's listener
    // gates `_isZoomedIn` on (`getMaxScaleOnAxis() > 1.0`).
    final center = tester.getCenter(photoPage);
    final scaleStart1 = center;
    final scaleStart2 = Offset(center.dx + 10.0, center.dy);
    final scaleEnd1 = Offset(center.dx - 50.0, center.dy);
    final scaleEnd2 = Offset(center.dx + 60.0, center.dy);
    final gesture = await tester.createGesture();
    final gesture2 = await tester.createGesture();
    await gesture.down(scaleStart1);
    await gesture2.down(scaleStart2);
    await tester.pump();
    await gesture.moveTo(scaleEnd1);
    await gesture2.moveTo(scaleEnd2);
    await tester.pump();
    await gesture.up();
    await gesture2.up();
    await tester.pumpAndSettle();

    // Zoomed in: the swipe is disabled and the photo pans.
    expect(tester.widget<PageView>(page).physics,
        isA<NeverScrollableScrollPhysics>(),
        reason: 'while zoomed the PageView must not swipe');
    expect(viewer().panEnabled, isTrue,
        reason: 'while zoomed the photo must pan');

    // A horizontal fling while zoomed pans the photo, it does not page.
    await tester.fling(page, const Offset(-400, 0), 1000);
    await tester.pumpAndSettle();
    expect(tester.widget<PageView>(page).controller!.page!.round(), 0,
        reason: 'a swipe while zoomed must not change the page');

    // Pinch in (two fingers moving together) back to ~1×. The ratio is
    // relative to this gesture's own start, so starting at the zoomed
    // spread and closing the fingers scales the matrix back down; the
    // InteractiveViewer clamps at its minScale, which is below 1×, so the
    // shared flag flips back to false.
    final zoomStart1 = scaleEnd1;
    final zoomStart2 = scaleEnd2;
    final zoomEnd1 = center;
    final zoomEnd2 = Offset(center.dx + 10.0, center.dy);
    final g1 = await tester.createGesture();
    final g2 = await tester.createGesture();
    await g1.down(zoomStart1);
    await g2.down(zoomStart2);
    await tester.pump();
    await g1.moveTo(zoomEnd1);
    await g2.moveTo(zoomEnd2);
    await tester.pump();
    await g1.up();
    await g2.up();
    await tester.pumpAndSettle();

    // Back at 1×: the swipe returns and panning is disabled.
    expect(tester.widget<PageView>(page).physics, isA<PageScrollPhysics>(),
        reason: 'back at 1× the PageView must reclaim the swipe');
    expect(viewer().panEnabled, isFalse,
        reason: 'back at 1× the photo must not pan');

    // A horizontal fling now pages as before.
    await tester.fling(page, const Offset(-400, 0), 1000);
    await tester.pumpAndSettle();
    expect(tester.widget<PageView>(page).controller!.page!.round(), 1,
        reason: 'a swipe at 1× must page to the next photo');
  });

  testWidgets('tapping a photo in the viewer toggles full-screen chrome',
      (tester) async {
    await setUpGallery(itemCount: 3);
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    await tester.tap(find.byType(GalleryTile).first);
    await tester.pumpAndSettle();

    // The viewer opens with the app bar visible.
    expect(find.byType(AppBar), findsOneWidget);
    expect(find.byTooltip('Photo details'), findsOneWidget);

    // Intercept the platform channel SystemChrome.setEnabledSystemUIMode
    // drives so we can assert the system-UI mode is actually flipped, not
    // just the app bar. The mock captures every setEnabledSystemUIMode
    // call; its argument is the mode's toString() (e.g.
    // 'SystemUiMode.immersive').
    final uiModeCalls = <MethodCall>[];
    tester.binding.defaultBinaryMessenger.setMockMethodCallHandler(
      SystemChannels.platform,
      (MethodCall call) async {
        if (call.method == 'SystemChrome.setEnabledSystemUIMode') {
          uiModeCalls.add(call);
        }
        return null;
      },
    );
    // The mock is cleared in the suite tearDown (below) so it stays
    // installed through the viewer's dispose(), which itself restores
    // edge-to-edge over the same channel - clearing it here would leave
    // that restore call unhandled.

    // Tap the photo -> chrome hides and the system enters immersive.
    await tester.tap(find.byType(GalleryPhotoPage).first);
    await tester.pumpAndSettle();

    expect(find.byType(AppBar), findsNothing,
        reason: 'a tap on the photo must hide the app bar');
    expect(uiModeCalls, isNotEmpty,
        reason: 'hiding chrome must call SystemChrome.setEnabledSystemUIMode');
    final hideMode = uiModeCalls.last.arguments;
    expect(hideMode.toString(), contains('immersive'));

    // Tap again -> chrome returns and the system goes back to edge-to-edge.
    await tester.tap(find.byType(GalleryPhotoPage).first);
    await tester.pumpAndSettle();

    expect(find.byType(AppBar), findsOneWidget,
        reason: 'a second tap must bring the app bar back');
    expect(uiModeCalls.length, greaterThan(1));
    final showMode = uiModeCalls.last.arguments;
    expect(showMode.toString(), contains('edgeToEdge'));
    expect(showMode, isNot(equals(hideMode)),
        reason: 'the second tap must flip the system-UI mode');
  });

  testWidgets("a photo's details name the Seraph folder it lives in",
      (tester) async {
    await setUpGallery();
    await insertMirrorItem(db,
        providerId: 'family-space',
        path: '/Holidays/Crete/beach.jpg',
        capturedAt: 1770000000);
    await controller.reload();

    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    await tester.tap(find.byType(GalleryTile).first);
    await tester.pumpAndSettle();

    await tester.tap(find.byTooltip('Photo details'));
    await tester.pumpAndSettle();

    expect(find.text('Seraph folder'), findsOneWidget);
    expect(find.text('/family-space/Holidays/Crete'), findsOneWidget);
  });

  testWidgets('tapping the File row in details opens the file viewer on it',
      (tester) async {
    await setUpGallery();
    await insertMirrorItem(db,
        providerId: 'family-space',
        path: '/Holidays/Crete/beach.jpg',
        capturedAt: 1770000000);
    await controller.reload();

    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    await tester.tap(find.byType(GalleryTile).first);
    await tester.pumpAndSettle();

    await tester.tap(find.byTooltip('Photo details'));
    await tester.pumpAndSettle();

    final item = controller.itemAt(0)!;
    final fileRow =
        find.ancestor(of: find.text('File'), matching: find.byType(ListTile));
    await tester.tap(fileRow);
    await tester.pumpAndSettle();

    expect(Get.currentRoute,
        '${FileViewerView.routeName}?path=${item.spaceDisplayPath}',
        reason: 'tapping the File row must land in the file browser and open '
            "its viewer on the photo itself, with the Gallery left underneath");
  });

  testWidgets('tapping the Seraph folder row in details opens the folder',
      (tester) async {
    await setUpGallery();
    await insertMirrorItem(db,
        providerId: 'family-space',
        path: '/Holidays/Crete/beach.jpg',
        capturedAt: 1770000000);
    await controller.reload();

    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    await tester.tap(find.byType(GalleryTile).first);
    await tester.pumpAndSettle();

    await tester.tap(find.byTooltip('Photo details'));
    await tester.pumpAndSettle();

    final item = controller.itemAt(0)!;
    final folderRow = find.ancestor(
        of: find.text('Seraph folder'), matching: find.byType(ListTile));
    await tester.tap(folderRow);
    await tester.pumpAndSettle();

    expect(Get.currentRoute,
        '${FileBrowserView.routeName}?path=${item.folderDisplayPath}',
        reason: 'tapping the Seraph folder row must jump to the file browser '
            "at the photo's folder, with the Gallery left underneath");
  });

  testWidgets("a Device-only photo's File row is not tappable", (tester) async {
    final source = FakeLocalSource([
      localMediaItem(
          relativePath: 'DCIM/Camera/',
          displayName: 'device.jpg',
          dateTakenMillis: 1700000000000),
    ]);
    await setUpGallery(localSource: source);
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    await tester.tap(find.byType(GalleryTile).first);
    await tester.pumpAndSettle();

    await tester.tap(find.byTooltip('Photo details'));
    await tester.pumpAndSettle();

    final fileRow =
        find.ancestor(of: find.text('File'), matching: find.byType(ListTile));
    expect(tester.widget<ListTile>(fileRow).onTap, isNull,
        reason: 'a Device-only item has no Seraph copy to show in the file '
            "browser, so the File row must be a plain, non-interactive label");

    final routeBefore = Get.currentRoute;
    await tester.tap(fileRow);
    await tester.pumpAndSettle();
    expect(Get.currentRoute, routeBefore,
        reason: 'tapping a non-interactive File row must not navigate');
  });

  testWidgets('an unsupported photo full screen says why', (tester) async {
    await setUpGallery();
    await insertMirrorItem(db,
        path: '/Photos/broken.jpg',
        capturedAt: 1770000000,
        unsupported: 'corrupt');
    await controller.reload();

    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    await tester.tap(find.byType(GalleryTile).first);
    await tester.pumpAndSettle();

    expect(find.text('broken.jpg'), findsOneWidget);
    expect(find.textContaining('truncated or corrupt'), findsWidgets);
  });

  testWidgets('the gallery offers nothing to upload with', (tester) async {
    await setUpGallery(itemCount: 6);
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    // Nothing on any platform this build ships to can put a photo into
    // Seraph from Gallery Mode, so there is no control that says it can.
    expect(find.byType(FloatingActionButton), findsNothing);
    expect(find.byIcon(Icons.upload), findsNothing);
    expect(find.byIcon(Icons.backup), findsNothing);
    expect(find.byIcon(Icons.add_a_photo), findsNothing);
    expect(find.textContaining('Upload'), findsNothing);
    expect(find.textContaining('Back up'), findsNothing);
    expect(find.textContaining('Free up space'), findsNothing);
  });

  testWidgets('the same view renders at a desktop or web window size',
      (tester) async {
    await setUpGallery(itemCount: 400);
    await useWindow(tester, const Size(1400, 900));
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    expect(tester.takeException(), isNull);
    expect(find.byType(GalleryTile), findsWidgets);
    expect(find.byKey(const Key('fast-scroll-handle')), findsOneWidget);
    expect(find.byType(FloatingActionButton), findsNothing);

    // A wider window means more columns, not bigger tiles.
    final grid = tester.widget<GridView>(find.byType(GridView));
    final delegate =
        grid.gridDelegate as SliverGridDelegateWithFixedCrossAxisCount;
    expect(delegate.crossAxisCount, greaterThan(4));
  });

  group('photo-access UI (ticket 16)', () {
    testWidgets('with full access, no permission banner is shown',
        (tester) async {
      await setUpGallery(
        itemCount: 3,
        localSource: FakeLocalSource(const [], LocalPermissionStatus.granted),
      );
      await tester.pumpWidget(wrap());
      await tester.pumpAndSettle();

      expect(
          find.byKey(const Key('gallery-partial-access-banner')), findsNothing);
      expect(find.textContaining('Limited photo access'), findsNothing);
      expect(find.textContaining('everything is backed up'), findsNothing);
    });

    testWidgets('with no Local Source at all, no permission banner is shown',
        (tester) async {
      await setUpGallery(itemCount: 3);
      await tester.pumpWidget(wrap());
      await tester.pumpAndSettle();

      expect(
          find.byKey(const Key('gallery-partial-access-banner')), findsNothing);
      expect(find.textContaining('Allow access'), findsNothing);
    });

    testWidgets(
        'a partial grant shows a persistent warning that cannot be '
        'dismissed', (tester) async {
      await setUpGallery(
        itemCount: 2,
        localSource: FakeLocalSource(const [], LocalPermissionStatus.partial),
      );
      await tester.pumpWidget(wrap());
      await tester.pumpAndSettle();

      final banner = find.byKey(const Key('gallery-partial-access-banner'));
      expect(banner, findsOneWidget);
      expect(find.textContaining("don't include the"), findsOneWidget);
      // No close/dismiss affordance on the warning itself.
      expect(find.descendant(of: banner, matching: find.text('Not now')),
          findsNothing);
    });

    testWidgets(
        'a partial grant offers both extending the selection and full '
        'access', (tester) async {
      final source = FakeLocalSource(const [], LocalPermissionStatus.partial);
      await setUpGallery(itemCount: 1, localSource: source);
      await tester.pumpWidget(wrap());
      await tester.pumpAndSettle();

      await tester.tap(find.text('Choose more photos'));
      await tester.pumpAndSettle();
      expect(source.requestCount, 1);

      await tester.tap(find.text('Allow full access'));
      await tester.pumpAndSettle();
      expect(source.openSettingsCount, 1);
    });

    testWidgets(
        'a partial grant\'s summary states what it cannot see rather than '
        'implying completeness', (tester) async {
      await setUpGallery(
        itemCount: 2,
        localSource: FakeLocalSource(const [], LocalPermissionStatus.partial),
      );
      await tester.pumpWidget(wrap());
      await tester.pumpAndSettle();

      expect(
          find.textContaining("Does not count device photos outside your "
              "selection"),
          findsOneWidget);
    });

    testWidgets(
        'a denied grant explains itself before offering to request access '
        'again', (tester) async {
      await setUpGallery(
        itemCount: 2,
        localSource: FakeLocalSource(const [], LocalPermissionStatus.denied),
      );
      await tester.pumpWidget(wrap());
      await tester.pumpAndSettle();

      // The explanation is on screen before the request button is ever
      // pressed - ticket 16's "preceded by an explanation" criterion.
      expect(
          find.textContaining('back up photos on this device'), findsOneWidget);
      final requestButton = find.text('Allow access');
      expect(requestButton, findsOneWidget);

      await tester.tap(requestButton);
      await tester.pumpAndSettle();
      // The gallery is still fully usable either way.
      expect(find.byType(GalleryTile), findsWidgets);
    });

    testWidgets('dismissing the denied-access prompt hides it for this open',
        (tester) async {
      await setUpGallery(
        itemCount: 1,
        localSource: FakeLocalSource(const [], LocalPermissionStatus.denied),
      );
      await tester.pumpWidget(wrap());
      await tester.pumpAndSettle();

      expect(find.text('Allow access'), findsOneWidget);
      await tester.tap(find.text('Not now'));
      await tester.pumpAndSettle();

      expect(find.text('Allow access'), findsNothing);
      // Cloud-only gallery keeps working regardless.
      expect(find.byType(GalleryTile), findsWidgets);
    });
  });

  group('device photo previews (ticket 28)', () {
    testWidgets(
        'a Device only photo renders its actual image in the grid, not a '
        'placeholder', (tester) async {
      final source = FakeLocalSource([
        localMediaItem(
            relativePath: 'DCIM/Camera/',
            displayName: 'device.jpg',
            size: 2048,
            dateTakenMillis: 1700000000000),
      ]);
      source.setLocalBytes('DCIM/Camera/', 'device.jpg', onePixelPng);
      await setUpGallery(localSource: source);
      await tester.pumpWidget(wrap());
      await tester.pumpAndSettle();

      expect(
          controller.itemAt(0)!.availability, GalleryAvailability.deviceOnly);
      final images = tester.widgetList<Image>(find.byType(Image));
      expect(images.any((img) => img.image is LocalGalleryImage), isTrue,
          reason: 'the tile must ask the Local Source seam for pixels');
      // The availability badge is the ONLY smartphone icon on screen - the
      // placeholder's own smartphone icon would make this two.
      expect(find.byIcon(Icons.smartphone_outlined), findsOneWidget);
      expect(source.thumbnailCalls, isNotEmpty);
      final call = source.thumbnailCalls.first;
      expect(call.$1, 'DCIM/Camera/');
      expect(call.$2, 'device.jpg');
      expect(call.$3, greaterThan(0));
      expect(call.$4, call.$3,
          reason: 'a square tile requests a square thumbnail');
    });

    testWidgets(
        'a Device only photo renders its full image in the full-screen '
        'viewer', (tester) async {
      final source = FakeLocalSource([
        localMediaItem(
            relativePath: 'DCIM/Camera/',
            displayName: 'device.jpg',
            size: 2048,
            dateTakenMillis: 1700000000000),
      ]);
      source.setLocalBytes('DCIM/Camera/', 'device.jpg', onePixelPng);
      await setUpGallery(localSource: source);
      await tester.pumpWidget(wrap());
      await tester.pumpAndSettle();

      await tester.tap(find.byType(GalleryTile).first);
      await tester.pumpAndSettle();

      expect(find.text('This photo is only on this device'), findsNothing);
      final images = tester.widgetList<Image>(find.byType(Image));
      final fullRes = images.where((img) =>
          img.image is LocalGalleryImage &&
          (img.image as LocalGalleryImage).width == null);
      expect(fullRes, isNotEmpty,
          reason: 'the viewer must ask for the original, not a thumbnail');
      expect(source.originalCalls, isNotEmpty);
      expect(source.originalCalls.first, ('DCIM/Camera/', 'device.jpg'));
    });

    testWidgets(
        'a Synced photo renders from the device copy when it can be read',
        (tester) async {
      final source = FakeLocalSource();
      await setUpGallery(localSource: source);
      await insertMirrorItem(db,
          path: '/Photos/synced.jpg', capturedAt: 1770000000, size: 2048);
      await mirror.applyLocalScan([
        localMediaItem(
            relativePath: 'DCIM/Camera/',
            displayName: 'synced.jpg',
            size: 2048,
            dateTakenMillis: 1770000000 * 1000),
      ]);
      source.setLocalBytes('DCIM/Camera/', 'synced.jpg', onePixelPng);
      await controller.reload();

      await tester.pumpWidget(wrap());
      await tester.pumpAndSettle();

      expect(controller.itemAt(0)!.availability, GalleryAvailability.synced);
      expect(source.thumbnailCalls, isNotEmpty,
          reason: 'the device copy must be tried first');
      final images = tester.widgetList<Image>(find.byType(Image));
      expect(images.any((img) => img.image is LocalGalleryImage), isTrue);
    });

    testWidgets(
        'a Synced photo falls back to the cloud thumbnail when the device '
        'copy cannot be read', (tester) async {
      final source = FakeLocalSource();
      await setUpGallery(localSource: source);
      await insertMirrorItem(db,
          path: '/Photos/synced.jpg', capturedAt: 1770000000, size: 2048);
      await mirror.applyLocalScan([
        localMediaItem(
            relativePath: 'DCIM/Camera/',
            displayName: 'synced.jpg',
            size: 2048,
            dateTakenMillis: 1770000000 * 1000),
      ]);
      // Deliberately never calling setLocalBytes: the device copy cannot be
      // produced, exactly as a decode failure or a deleted file would look.
      await controller.reload();

      await tester.pumpWidget(wrap());
      await tester.pumpAndSettle();
      // The cloud fallback is a second, chained image load - kicked off
      // only once the device copy's own load has already failed - so it
      // needs a settle pass of its own rather than assuming the first one
      // caught it too.
      await tester.pumpAndSettle();

      expect(controller.itemAt(0)!.availability, GalleryAvailability.synced);
      expect(source.thumbnailCalls, isNotEmpty,
          reason: 'the device copy must be tried first');
      final images = tester.widgetList<Image>(find.byType(Image));
      // The failed Image widget's own configuration is unchanged by
      // errorBuilder (only what it renders changes), so it still appears in
      // the tree alongside whatever errorBuilder produced - what matters is
      // that the cloud image (wrapped in a ResizeImage to decode at tile
      // size, see GalleryTile._cloudThumbnail) is what actually got built.
      expect(
          images.any((img) =>
              img.image is ResizeImage &&
              (img.image as ResizeImage).imageProvider is GalleryImage),
          isTrue,
          reason: 'a failed device read must fall back to the cloud image');
      // No unsupported-format icon: this is a fallback, not a cloud-side
      // decode error.
      expect(find.byIcon(Icons.image_not_supported_outlined), findsNothing);
      expect(tester.takeException(), isNull);
    });

    testWidgets(
        'a Cloud only photo renders exactly as before this ticket - '
        'no Local Source call is ever made for it', (tester) async {
      final source = FakeLocalSource();
      await setUpGallery(itemCount: 3, localSource: source);
      await tester.pumpWidget(wrap());
      await tester.pumpAndSettle();

      expect(source.thumbnailCalls, isEmpty);
      expect(source.originalCalls, isEmpty);
      final images = tester.widgetList<Image>(find.byType(Image));
      expect(images.any((img) => img.image is LocalGalleryImage), isFalse);
    });

    testWidgets(
        'a photo that cannot be decoded falls back to the placeholder for '
        'that tile alone, leaving the rest of the grid intact', (tester) async {
      final source = FakeLocalSource([
        localMediaItem(
            relativePath: 'DCIM/Camera/',
            displayName: 'broken.jpg',
            size: 99,
            dateTakenMillis: 1700000001000),
        localMediaItem(
            relativePath: 'DCIM/Camera/',
            displayName: 'fine.jpg',
            size: 100,
            dateTakenMillis: 1700000002000),
      ]);
      // Only 'fine.jpg' can produce bytes - 'broken.jpg' simulates a corrupt
      // file the platform's own decoder rejects.
      source.setLocalBytes('DCIM/Camera/', 'fine.jpg', onePixelPng);
      await setUpGallery(localSource: source);
      await tester.pumpWidget(wrap());
      await tester.pumpAndSettle();

      expect(controller.totalCount.value, 2);
      expect(tester.takeException(), isNull);
      // The unreadable item's placeholder still carries its file name.
      expect(find.byTooltip('broken.jpg'), findsOneWidget);
    });

    testWidgets(
        'a photo deleted from the device between the scan and the render '
        'fails to the same placeholder rather than throwing', (tester) async {
      final source = FakeLocalSource([
        localMediaItem(
            relativePath: 'DCIM/Camera/',
            displayName: 'vanished.jpg',
            size: 50,
            dateTakenMillis: 1700000000000),
      ]);
      source.setLocalBytes('DCIM/Camera/', 'vanished.jpg', onePixelPng);
      // Withdrawn before the scan even applies - simulating a file gone by
      // the time anything asks to render it.
      source.forgetLocalBytes('DCIM/Camera/', 'vanished.jpg');
      await setUpGallery(localSource: source);
      await tester.pumpWidget(wrap());
      await tester.pumpAndSettle();

      expect(tester.takeException(), isNull);
      expect(find.byTooltip('vanished.jpg'), findsOneWidget);
    });

    testWidgets(
        'under a partial grant, a photo the app was given renders normally '
        'with no error shown', (tester) async {
      final source = FakeLocalSource(
        [
          localMediaItem(
              relativePath: 'DCIM/Camera/',
              displayName: 'selected.jpg',
              size: 2048,
              dateTakenMillis: 1700000000000),
        ],
        LocalPermissionStatus.partial,
      );
      source.setLocalBytes('DCIM/Camera/', 'selected.jpg', onePixelPng);
      await setUpGallery(localSource: source);
      await tester.pumpWidget(wrap());
      await tester.pumpAndSettle();

      expect(tester.takeException(), isNull);
      final images = tester.widgetList<Image>(find.byType(Image));
      expect(images.any((img) => img.image is LocalGalleryImage), isTrue);
      expect(find.byIcon(Icons.image_not_supported_outlined), findsNothing);
    });
  });

  testWidgets('long-press starts a selection; taps toggle; clear ends it',
      (tester) async {
    await setUpGallery(itemCount: 6);
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    expect(find.textContaining('selected'), findsNothing);

    await tester.longPress(find.byType(GalleryTile).first);
    await tester.pumpAndSettle();
    expect(find.text('1 selected'), findsOneWidget);
    expect(
        tester
            .widget<GalleryTile>(find.byType(GalleryTile).first)
            .selectionNumber,
        1);

    // While selecting, a tap adds to the selection instead of opening.
    await tester.tap(find.byType(GalleryTile).at(1));
    await tester.pumpAndSettle();
    expect(find.text('2 selected'), findsOneWidget);

    // Tapping a selected tile removes it.
    await tester.tap(find.byType(GalleryTile).at(1));
    await tester.pumpAndSettle();
    expect(find.text('1 selected'), findsOneWidget);

    await tester.tap(find.byTooltip('Clear selection'));
    await tester.pumpAndSettle();
    expect(find.textContaining('selected'), findsNothing);
    expect(controller.isSelecting, isFalse);
  });

  testWidgets('selected tiles are numbered in pick order and close up',
      (tester) async {
    await setUpGallery(itemCount: 6);
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();
    final tiles = find.byType(GalleryTile);
    List<int?> numbers() => [
          for (var index = 0; index < 3; index++)
            tester.widget<GalleryTile>(tiles.at(index)).selectionNumber
        ];

    await tester.longPress(tiles.at(2));
    await tester.pumpAndSettle();
    await tester.tap(tiles.at(0));
    await tester.tap(tiles.at(1));
    await tester.pumpAndSettle();
    expect(numbers(), [2, 3, 1]);
    expect([for (final item in await controller.selectedItems()) item.id], [
      for (final index in [2, 0, 1]) controller.itemAt(index)!.id
    ]);

    await tester.tap(tiles.at(0));
    await tester.pumpAndSettle();
    expect(numbers(), [null, 2, 1]);
  });

  testWidgets('Erase warns that the Seraph copy cannot be recovered, and '
      'cancelling erases nothing', (tester) async {
    await setUpGallery(itemCount: 6);
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    await tester.longPress(find.byType(GalleryTile).first);
    await tester.pumpAndSettle();
    await tester.tap(find.byTooltip('Erase'));
    await tester.pumpAndSettle();

    expect(find.textContaining('CANNOT be recovered'), findsOneWidget);
    await tester.tap(find.text('Cancel'));
    await tester.pumpAndSettle();

    expect(controller.totalCount.value, 6);
    expect(controller.selected.length, 1);
  });

  testWidgets('the selection bar refines the selected photos, numbered, and '
      'cancelling keeps the selection', (tester) async {
    await setUpGallery(itemCount: 6);
    Get.put<ChatService>(_RefiningChatService());
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    await tester.longPress(find.byType(GalleryTile).first);
    await tester.tap(find.byType(GalleryTile).at(1));
    await tester.pumpAndSettle();
    await tester.tap(find.byTooltip('Refine this image with AI'));
    await tester.pumpAndSettle();

    final dialog = find.byType(AlertDialog);
    expect(
        find.descendant(of: dialog, matching: find.byType(GalleryTile)),
        findsNWidgets(2));
    await tester.tap(find.text('Cancel'));
    await tester.pumpAndSettle();
    expect(find.text('2 selected'), findsOneWidget);
  });

  testWidgets('the selection bar offers Share; it opens the sheet for the '
      'selected Gallery Items (T044, FR-016)', (tester) async {
    recordOpenedSheets = true;
    openedSheets.clear();
    addTearDown(() {
      recordOpenedSheets = false;
      openedSheets.clear();
    });
    await setUpGallery(itemCount: 6);
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    await tester.longPress(find.byType(GalleryTile).first);
    await tester.tap(find.byType(GalleryTile).at(1));
    await tester.pumpAndSettle();
    expect(find.text('2 selected'), findsOneWidget);

    await tester.tap(find.byTooltip('Share'));
    await tester.pumpAndSettle();

    // Both selected items reached the sheet as targets, built as in T023:
    // the server original's path from spaceDisplayPath.
    final targets = openedSheets.single;
    expect(targets, hasLength(2));
    expect(
        targets.map((t) => t.serverPath).toSet(),
        {
          '/space-a/Photos/photo-0.jpg',
          '/space-a/Photos/photo-1.jpg'
        });
    expect(targets.every((t) => t.mimeType == 'image/jpeg'), isTrue);
    expect(targets.every((t) => !t.isDir), isTrue);

    // Two files: Send + Share link, no Open with (US5-AS1).
    expect(find.text('Send 2 files'), findsOneWidget);
    expect(find.text('Create share link'), findsOneWidget);
    expect(find.text('Open with…'), findsNothing);
  });

  testWidgets('a single Gallery selection keeps FR-015: an existing share '
      'shows instead of creating another', (tester) async {
    recordOpenedSheets = true;
    openedSheets.clear();
    addTearDown(() {
      recordOpenedSheets = false;
      openedSheets.clear();
    });
    // A ShareController that answers getShareFor over its sharedPaths, so
    // the placement's FR-015 lookup resolves like the real one.
    final shareController = _ShareControllerWithShares()
      ..sharedPaths['/space-a/Photos/photo-0.jpg'] = 'share7';
    await setUpGallery(itemCount: 6, shareController: shareController);
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    await tester.longPress(find.byType(GalleryTile).first);
    await tester.pumpAndSettle();
    expect(find.text('1 selected'), findsOneWidget);

    await tester.tap(find.byTooltip('Share'));
    await tester.pumpAndSettle();

    expect(openedSheets.single, hasLength(1));
    expect(openedSheets.single.single.serverPath,
        '/space-a/Photos/photo-0.jpg');
    expect(find.text('Show share link'), findsOneWidget);
  });

  testWidgets('the Gallery viewer keeps FR-015\'s label: a single '
      'already-shared item reads "Show share link" (FR-001)',
      (tester) async {
    recordOpenedSheets = true;
    openedSheets.clear();
    addTearDown(() {
      recordOpenedSheets = false;
      openedSheets.clear();
    });
    final shareController = _ShareControllerWithShares()
      ..sharedPaths['/space-a/Photos/photo-0.jpg'] = 'share7';
    await setUpGallery(itemCount: 6, shareController: shareController);
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    // Open the viewer on photo-0 (the tile tap the grid test above uses)
    // and share from its app bar.
    await tester.tap(find.byType(GalleryTile).first);
    await tester.pumpAndSettle();
    expect(find.byType(GalleryPhotoViewerView), findsOneWidget);

    await tester.tap(find.byTooltip('Share'));
    await tester.pumpAndSettle();

    expect(openedSheets.single, hasLength(1));
    expect(openedSheets.single.single.serverPath,
        '/space-a/Photos/photo-0.jpg');
    expect(find.text('Show share link'), findsOneWidget);
  });

  testWidgets('a narrow phone window keeps a usable column count',
      (tester) async {
    await setUpGallery(itemCount: 20);
    await useWindow(tester, const Size(360, 800));
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    final grid = tester.widget<GridView>(find.byType(GridView));
    final delegate =
        grid.gridDelegate as SliverGridDelegateWithFixedCrossAxisCount;
    expect(delegate.crossAxisCount, inInclusiveRange(2, 4));
  });

  testWidgets('the date dialog jumps to a chosen year and picks a whole '
      'month in one tap', (tester) async {
    await setUpGallery(itemCount: 6);
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    await openFilterMenu(tester, 'Date…');
    expect(find.text('Filter by capture date'), findsOneWidget);

    // Jump straight to 2024 via the year dropdown...
    await tester.tap(find.byType(DropdownButton<int>));
    await tester.pumpAndSettle();
    await tester.tap(find.text('2024').last);
    await tester.pumpAndSettle();

    // ...then one tap on May filters to the whole month.
    await tester.tap(find.text('May'));
    await tester.pumpAndSettle();

    expect(controller.filter.value.capturedFrom, DateTime(2024, 5, 1));
    expect(controller.filter.value.capturedTo, DateTime(2024, 5, 31));
    expect(find.byType(Chip), findsOneWidget);
    // Nothing photographed in May 2024 - the filtered-empty state shows.
    expect(find.text('No photos match this filter.'), findsOneWidget);
  });

  testWidgets(
      'an active date range shows a removable chip; removing it '
      'restores the unfiltered gallery', (tester) async {
    await setUpGallery(itemCount: 6);
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    // populateMirror dates cluster around 2026; a wide range covers them all.
    await controller.setDateRange(
      DateTime.utc(2020, 1, 1),
      DateTime.utc(2030, 12, 31),
    );
    await tester.pumpAndSettle();

    expect(find.byType(Chip), findsOneWidget,
        reason: 'the active range shows as one chip above the grid');
    expect(controller.filter.value.isActive, isTrue);

    await tester.tap(find.byIcon(Icons.cancel));
    await tester.pumpAndSettle();

    expect(find.byType(Chip), findsNothing);
    expect(controller.filter.value.isActive, isFalse);
    expect(controller.totalCount.value, 6);
  });

  testWidgets(
      'the place search suggests the user\'s own places and picking '
      'one sets a removable Place chip', (tester) async {
    await setUpGallery();
    await insertMirrorItem(db,
        path: '/Photos/lisbon.jpg',
        capturedAt: 1700000000,
        placeCountryCode: 'PT',
        placeCountry: 'Portugal',
        placeAdmin1Code: 'PT.11',
        placeAdmin1: 'Lisbon',
        placeLocalityId: 2267057,
        placeLocality: 'Lisbon');
    await controller.reload();

    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    await openFilterMenu(tester, 'Place…');

    await tester.enterText(find.byType(TextField), 'por');
    await tester.pumpAndSettle();

    expect(find.text('Portugal'), findsWidgets);
    expect(find.text('Germany'), findsNothing);

    await tester.tap(find.text('Portugal').first);
    await tester.pumpAndSettle();

    expect(controller.filter.value.place?.countryCode, 'PT');
    expect(find.byType(Chip), findsOneWidget,
        reason: 'the picked place shows as a removable chip above the grid');

    await tester.tap(find.byIcon(Icons.cancel));
    await tester.pumpAndSettle();
    expect(controller.filter.value.place, isNull);
    expect(find.byType(Chip), findsNothing);
  });

  testWidgets('the filter menu badge counts the active filters and offers '
      'Clear filters only when one is on', (tester) async {
    await setUpGallery(itemCount: 3);
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    expect(tester.widget<Badge>(find.byType(Badge)).isLabelVisible, isFalse);
    await tester.tap(find.byTooltip('Filter'));
    await tester.pumpAndSettle();
    expect(find.text('Clear filters'), findsNothing);
    expect(find.text('People…'), findsNothing, reason: 'no AI, no people');
    await tester.tapAt(Offset.zero);
    await tester.pumpAndSettle();

    await controller.setAvailability(GalleryAvailabilityFilter.cloudOnly);
    await controller.setDateRange(
        DateTime.utc(2020, 1, 1), DateTime.utc(2030, 12, 31));
    await tester.pumpAndSettle();

    expect(tester.widget<Badge>(find.byType(Badge)).isLabelVisible, isTrue);
    expect(find.descendant(of: find.byType(Badge), matching: find.text('2')),
        findsOneWidget);

    await openFilterMenu(tester, 'Clear filters');
    expect(controller.filter.value.isActive, isFalse);
  });

  testWidgets('the app bar keeps Search, Filter and the overflow menu',
      (tester) async {
    await setUpGallery(itemCount: 3);
    putSearch();
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    expect(find.byTooltip('Search photos'), findsOneWidget);
    expect(find.byTooltip('Filter'), findsOneWidget);
    await tester.tap(find.byTooltip('More'));
    await tester.pumpAndSettle();
    expect(find.text('Check for new photos'), findsOneWidget);
    expect(find.text('Gallery folders'), findsOneWidget);
    expect(find.text('Manage people'), findsOneWidget);
  });

  testWidgets('People... filters the grid to the picked person, shows a '
      'removable chip, and combines with another filter', (tester) async {
    await setUpGallery(itemCount: 3);
    putSearch();
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    await openFilterMenu(tester, 'People…');
    expect(find.text('Unnamed'), findsOneWidget);
    await tester.tap(find.text('Anna'));
    await tester.pumpAndSettle();

    expect(controller.filter.value.ai?.persons.map((p) => p.id), ['p1']);
    expect(controller.totalCount.value, 2);
    expect(find.widgetWithText(Chip, 'Anna'), findsOneWidget);

    await controller.setAvailability(GalleryAvailabilityFilter.notBackedUp);
    await tester.pumpAndSettle();
    expect(controller.totalCount.value, 0, reason: 'person AND availability');
    await controller.setAvailability(GalleryAvailabilityFilter.all);
    await tester.pumpAndSettle();

    await tester.tap(find.descendant(
        of: find.widgetWithText(Chip, 'Anna'),
        matching: find.byIcon(Icons.cancel)));
    await tester.pumpAndSettle();
    expect(controller.filter.value.ai, isNull);
    expect(controller.totalCount.value, 3);
  });

  Future<void> searchFor(WidgetTester tester, String text) async {
    await tester.tap(find.byTooltip('Search photos'));
    await tester.pumpAndSettle();
    await tester.enterText(find.byType(TextField), text);
    await tester.testTextInput.receiveAction(TextInputAction.search);
    await tester.pumpAndSettle();
  }

  testWidgets(
      'the search field filters the grid to a text pill that can be removed',
      (tester) async {
    await setUpGallery(itemCount: 3);
    putSearch();
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    await searchFor(tester, ' sunrise ');

    expect(find.byType(TextField), findsNothing, reason: 'field closes');
    expect(controller.filter.value.ai?.text, 'sunrise');
    expect(controller.totalCount.value, 2);
    expect(find.widgetWithText(InputChip, 'sunrise'), findsOneWidget);

    await tester.tap(find.widgetWithText(InputChip, 'sunrise'));
    await tester.pumpAndSettle();
    expect(find.byType(TextField), findsOneWidget);
    expect(tester.widget<TextField>(find.byType(TextField)).controller!.text,
        'sunrise');
    await tester.enterText(find.byType(TextField), 'sunrise');
    await tester.testTextInput.receiveAction(TextInputAction.search);
    await tester.pumpAndSettle();

    await tester.tap(find.descendant(
        of: find.widgetWithText(InputChip, 'sunrise'),
        matching: find.byTooltip('Delete')));
    await tester.pumpAndSettle();
    expect(controller.filter.value.ai, isNull);
    expect(controller.totalCount.value, 3);
  });

  testWidgets(
      'the sort-order pill toggles relevance order and goes with the text',
      (tester) async {
    await setUpGallery(itemCount: 3);
    putSearch();
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();
    expect(find.widgetWithText(ActionChip, 'Newest first'), findsNothing);

    await searchFor(tester, 'sunrise');
    expect(find.widgetWithText(ActionChip, 'Newest first'), findsOneWidget);
    expect(controller.filter.value.ranked, false);

    await tester.tap(find.widgetWithText(ActionChip, 'Newest first'));
    await tester.pumpAndSettle();
    expect(find.widgetWithText(ActionChip, 'Best match'), findsOneWidget);
    expect(controller.filter.value.ranked, true);

    await tester.tap(find.widgetWithText(ActionChip, 'Best match'));
    await tester.pumpAndSettle();
    expect(controller.filter.value.ranked, false);
    await tester.tap(find.widgetWithText(ActionChip, 'Newest first'));
    await tester.pumpAndSettle();
    expect(controller.filter.value.ranked, true);

    await tester.tap(find.descendant(
        of: find.widgetWithText(InputChip, 'sunrise'),
        matching: find.byTooltip('Delete')));
    await tester.pumpAndSettle();
    expect(find.byType(ActionChip), findsNothing);
    expect(controller.filter.value.ranked, false);
  });

  testWidgets('Tag... is not offered without AI', (tester) async {
    await setUpGallery(itemCount: 3);
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();
    await tester.tap(find.byTooltip('Filter'));
    await tester.pumpAndSettle();

    expect(find.text('Place…'), findsOneWidget);
    expect(find.text('Tag…'), findsNothing);
  });

  testWidgets('Tag... filters by tag and keeps the text', (tester) async {
    await setUpGallery(itemCount: 3);
    putSearch();
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();
    await searchFor(tester, 'sunrise');
    await openFilterMenu(tester, 'Tag…');
    await tester.tap(find.text('beach'));
    await tester.pumpAndSettle();

    expect(controller.filter.value.ai?.text, 'sunrise');
    expect(controller.filter.value.ai?.tag, 'beach');
    expect(find.widgetWithText(Chip, 'beach'), findsOneWidget);

    await tester.tap(find.descendant(
        of: find.widgetWithText(Chip, 'beach'),
        matching: find.byTooltip('Delete')));
    await tester.pumpAndSettle();
    expect(controller.filter.value.ai?.tag, isNull);
    expect(controller.filter.value.ai?.text, 'sunrise');
  });

  testWidgets('AI becoming unavailable clears the AI filter',
      (tester) async {
    await setUpGallery(itemCount: 3);
    final search = putSearch();
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();
    await controller.setFilter(const GalleryFilter(
        ai: GalleryAiFilter(
            persons: [GalleryPerson(id: 'p1', name: 'Anna', photoCount: 2)],
            keys: [('space-a', '/Photos/photo-0.jpg')])));
    expect(controller.totalCount.value, 1);

    search.available.value = false;
    await tester.pumpAndSettle();

    expect(controller.filter.value.ai, isNull);
    expect(controller.totalCount.value, 3);
  });

  testWidgets('tapping a person on the People screen filters the grid and '
      'returns to it', (tester) async {
    await setUpGallery(itemCount: 3);
    putSearch();
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    await tester.tap(find.byTooltip('More'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Manage people'));
    await tester.pumpAndSettle();
    expect(find.byType(GalleryPeopleView), findsOneWidget);

    await tester.tap(find.text('Anna'));
    await tester.pumpAndSettle();

    expect(find.byType(GalleryPeopleView), findsNothing);
    expect(find.byType(GalleryView), findsOneWidget);
    expect(controller.filter.value.ai?.persons.map((p) => p.id), ['p1']);
    expect(controller.totalCount.value, 2);
  });

  /// A search controller on a [FakeGalleryService]: the test answers the
  /// parse and the search itself, so these tests are about what the search
  /// bar does with the answer (US1) rather than about the wire.
  FakeGalleryService putAskSearch() {
    final service = FakeGalleryService();
    Get.put(GallerySearchController(service, mirror)..available.value = true);
    return service;
  }

  testWidgets('a typed query becomes its pills, and the field shows the query '
      'again', (tester) async {
    await setUpGallery(
      itemCount: 5,
      placeCountryCode: 'PT',
      placeAdmin1Code: '14',
      placeLocalityId: 2267057,
      placeLocality: 'Lisbon',
    );
    final service = putAskSearch();
    service.parseAnswer = GalleryParsedQuery(
      text: 'beach',
      persons: [GalleryPerson(id: 'p1', name: 'Anna', photoCount: 2)],
      place: GalleryPlaceFilter.locality(2267057, label: 'Lisbon, Portugal'),
      // The whole year the mirror's photos fall in, so the range narrows
      // nothing here and the count is about the Place and the hits.
      capturedFrom: DateTime.utc(2026, 1, 1),
      capturedTo: DateTime.utc(2026, 12, 31),
    );
    service.hits = ['/Photos/photo-0.jpg', '/Photos/photo-2.jpg'];
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    await searchFor(tester, 'Anna at the beach in Lisbon');

    expect(find.widgetWithText(InputChip, 'beach'), findsOneWidget);
    expect(find.widgetWithText(Chip, 'Lisbon, Portugal'), findsOneWidget);
    expect(find.text('Searched as plain text'), findsNothing);
    expect(controller.filter.value.ai!.persons.map((p) => p.id), ['p1']);
    expect(controller.totalCount.value, 2);

    // The pill bar scrolls, and on a phone-width surface the person pill is
    // past the fold: scroll it into view rather than assume it is laid out.
    expect(find.widgetWithText(Chip, 'Anna'), findsNothing);
    await tester.drag(find.byType(ListView), const Offset(-400, 0));
    await tester.pumpAndSettle();
    expect(find.widgetWithText(Chip, 'Anna'), findsOneWidget);

    // FR-014: tapping the text pill reopens the field on the typed query.
    await tester.tap(find.widgetWithText(InputChip, 'beach'));
    await tester.pumpAndSettle();
    expect(find.byType(TextField), findsOneWidget);
    expect(tester.widget<TextField>(find.byType(TextField)).controller!.text,
        'Anna at the beach in Lisbon');
  });

  testWidgets('the app bar shows that a query is being understood while it '
      'waits', (tester) async {
    await setUpGallery(itemCount: 3);
    final service = putAskSearch();
    final parse = Completer<GalleryParsedQuery>();
    service.parseAnswer = parse.future;
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    await tester.tap(find.byTooltip('Search photos'));
    await tester.pumpAndSettle();
    await tester.enterText(find.byType(TextField), 'dog in the snow');
    await tester.testTextInput.receiveAction(TextInputAction.search);
    // One frame, not a settle: the spinner animates for as long as the query
    // waits, so pumpAndSettle here would never come back.
    await tester.pump();
    expect(
        find.descendant(
            of: find.byType(AppBar),
            matching: find.byType(CircularProgressIndicator)),
        findsOneWidget,
        reason: 'FR-016');

    parse.complete(GalleryParsedQuery(text: 'dog'));
    service.hits = ['/Photos/photo-0.jpg'];
    await tester.pumpAndSettle();

    expect(find.byType(CircularProgressIndicator), findsNothing);
    expect(controller.filter.value.ai!.text, 'dog');
    expect(find.byType(TextField), findsNothing, reason: 'the field closes');
  });

  testWidgets('a query that cannot be understood is searched as plain text, '
      'and the user is told so', (tester) async {
    await setUpGallery(itemCount: 3);
    final service = putAskSearch();
    service.parseAnswer = TimeoutException('no answer in time');
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    await searchFor(tester, 'dog in the snow');

    expect(find.text('Searched as plain text'), findsOneWidget);
    expect(find.widgetWithText(InputChip, 'dog in the snow'), findsOneWidget);
    expect(controller.filter.value.ai!.text, 'dog in the snow');
    expect(controller.filter.value.ai!.persons, isEmpty);
    expect(service.lastSearch.q, 'dog in the snow');
  });

  // US4 (FR-002): the rest of the search still applies while the unknown
  // names are told back - never dropped in silence.
  testWidgets('an unresolved person is reported while the resolved Place '
      'pill still applies', (tester) async {
    await setUpGallery(
      itemCount: 5,
      placeCountryCode: 'PT',
      placeAdmin1Code: '14',
      placeLocalityId: 2267057,
      placeLocality: 'Lisbon',
    );
    final service = putAskSearch();
    service.parseAnswer = GalleryParsedQuery(
      place: GalleryPlaceFilter.locality(2267057, label: 'Lisbon, Portugal'),
      unresolvedPeople: const ['Zoe'],
    );
    service.hits = ['/Photos/photo-0.jpg'];
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    await searchFor(tester, 'Zoe in Lisbon');

    // US4 scenario 1: the Paris/Lisbon pill is applied even though the
    // person could not be resolved...
    expect(find.widgetWithText(Chip, 'Lisbon, Portugal'), findsOneWidget);
    expect(controller.filter.value.place, isNotNull);
    // ...and the user is told which name was not found, by the name typed.
    expect(find.text('No person called "Zoe"'), findsOneWidget);
    expect(find.byType(SnackBar), findsOneWidget);
  });

  testWidgets('an unresolved place is reported by name', (tester) async {
    await setUpGallery(itemCount: 3);
    final service = putAskSearch();
    service.parseAnswer = GalleryParsedQuery(
      text: 'beach',
      unresolvedPlace: 'Atlantis',
    );
    service.hits = ['/Photos/photo-0.jpg'];
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    await searchFor(tester, 'beach in Atlantis');

    // US4 scenario 2: the text pill is applied and the place is named back.
    expect(find.widgetWithText(InputChip, 'beach'), findsOneWidget);
    expect(find.text('No photos taken in a place called "Atlantis"'),
        findsOneWidget);
    expect(find.byType(SnackBar), findsOneWidget);
  });

  testWidgets('an unresolved person and place together are told in one '
      'combined message', (tester) async {
    await setUpGallery(
      itemCount: 5,
      placeCountryCode: 'PT',
      placeAdmin1Code: '14',
      placeLocalityId: 2267057,
      placeLocality: 'Lisbon',
    );
    final service = putAskSearch();
    service.parseAnswer = GalleryParsedQuery(
      place: GalleryPlaceFilter.locality(2267057, label: 'Lisbon, Portugal'),
      unresolvedPeople: const ['Zoe'],
      unresolvedPlace: 'Atlantis',
    );
    service.hits = ['/Photos/photo-0.jpg'];
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    await searchFor(tester, 'Zoe in Atlantis in Lisbon');

    // The resolved Place still applies, and BOTH unknowns arrive in ONE
    // snackbar - not two, and not dropped.
    expect(find.widgetWithText(Chip, 'Lisbon, Portugal'), findsOneWidget);
    expect(
        find.text(
            'No person called "Zoe" and no photos taken in a place called "Atlantis"'),
        findsOneWidget);
    expect(find.byType(SnackBar), findsOneWidget);
  });

  // FR-002 / US4 scenario 3: a typed name that matched more than one
  // Person gets every match applied as a pill, and the warning names the
  // typed name and the Persons it matched.
  testWidgets('an ambiguous person name applies every match and warns once',
      (tester) async {
    await setUpGallery(itemCount: 3);
    final service = putAskSearch();
    service.parseAnswer = GalleryParsedQuery(
      text: 'beach',
      persons: const [
        GalleryPerson(id: 'a1', name: 'Anna Smith', photoCount: 0),
        GalleryPerson(id: 'a2', name: 'Anna Jones', photoCount: 0),
      ],
      ambiguousPeople: const [
        (name: 'Anna', persons: ['Anna Smith', 'Anna Jones']),
      ],
    );
    service.hits = ['/Photos/photo-0.jpg'];
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    await searchFor(tester, 'Anna at the beach');

    // US4 scenario 3: BOTH matches are applied as required people...
    expect(
        controller.filter.value.ai!.persons.map((p) => p.id), ['a1', 'a2']);
    // ...and the warning is shown after the pills are applied.
    expect(find.text('"Anna" matched Anna Smith and Anna Jones'),
        findsOneWidget);
    expect(find.byType(SnackBar), findsOneWidget);
  });

  testWidgets('an ambiguous name and an unresolved name arrive in one '
      'combined snackbar', (tester) async {
    await setUpGallery(itemCount: 3);
    final service = putAskSearch();
    service.parseAnswer = GalleryParsedQuery(
      persons: const [
        GalleryPerson(id: 'a1', name: 'Anna Smith', photoCount: 0),
        GalleryPerson(id: 'a2', name: 'Anna Jones', photoCount: 0),
      ],
      ambiguousPeople: const [
        (name: 'Anna', persons: ['Anna Smith', 'Anna Jones']),
      ],
      unresolvedPeople: const ['Zoe'],
    );
    service.hits = ['/Photos/photo-0.jpg'];
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    await searchFor(tester, 'Anna and Zoe at the beach');

    // The matched Persons still apply as pills...
    expect(
        controller.filter.value.ai!.persons.map((p) => p.id), ['a1', 'a2']);
    // ...and both unknowns arrive in ONE snackbar, not two, never dropped.
    expect(
        find.text(
            'No person called "Zoe" and "Anna" matched Anna Smith and '
            'Anna Jones'),
        findsOneWidget);
    expect(find.byType(SnackBar), findsOneWidget);
  });

  testWidgets('a person with no ambiguous match raises no warning',
      (tester) async {
    // US4/AC3 (missing): a name matching exactly one Person - the answer
    // carries no `ambiguous` - shows nothing new.
    await setUpGallery(itemCount: 3);
    final service = putAskSearch();
    service.parseAnswer = GalleryParsedQuery(
      text: 'beach',
      persons: const [
        GalleryPerson(id: 'a1', name: 'Anna Smith', photoCount: 0),
      ],
    );
    service.hits = ['/Photos/photo-0.jpg'];
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    await searchFor(tester, 'Anna at the beach');

    expect(find.byType(SnackBar), findsNothing);
    expect(
        controller.filter.value.ai!.persons.map((p) => p.id), ['a1']);
  });

  testWidgets('removing the Place pill searches again without it',
      (tester) async {
    await setUpGallery(
      itemCount: 5,
      placeCountryCode: 'PT',
      placeAdmin1Code: '14',
      placeLocalityId: 2267057,
      placeLocality: 'Lisbon',
    );
    final service = putAskSearch();
    service.parseAnswer = GalleryParsedQuery(
      text: 'beach',
      place: GalleryPlaceFilter.locality(2267057, label: 'Lisbon, Portugal'),
    );
    service.hits = ['/Photos/photo-0.jpg', '/Photos/photo-2.jpg'];
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();
    await searchFor(tester, 'beach in Lisbon');
    expect(controller.filter.value.place, isNotNull);
    service.searches.clear();

    await tester.tap(find.descendant(
        of: find.widgetWithText(Chip, 'Lisbon, Portugal'),
        matching: find.byTooltip('Delete')));
    await tester.pumpAndSettle();

    expect(controller.filter.value.place, isNull);
    // The server is asked again with the parts that are left, and without
    // the Place, so the hit list is the intersection of those alone.
    expect(service.lastSearch.q, 'beach');
    expect(service.lastSearch.locality, isNull);
    expect(controller.totalCount.value, 2);
  });

  /// A [GallerySearchController] whose server knows exactly Anna and Ben -
  /// two distinct named people, so the People… dialog offers two picks (US2).
  /// Every search it makes is recorded by the base class.
  TwoNamedPeopleService putTwoPersonSearch() {
    final service = TwoNamedPeopleService();
    Get.put(GallerySearchController(service, mirror)
      ..available.value = true);
    return service;
  }

  Future<void> pickPerson(WidgetTester tester, String name) async {
    await openFilterMenu(tester, 'People…');
    // The chosen person may also be a pill behind the dialog by now, so
    // scope the tap to the dialog itself.
    await tester.tap(find.descendant(
        of: find.byType(AlertDialog), matching: find.text(name)));
    await tester.pumpAndSettle();
  }

  testWidgets('a parse result naming two persons shows two person pills and '
      'sends both ids', (tester) async {
    await setUpGallery(itemCount: 5);
    final service = putAskSearch();
    service.parseAnswer = GalleryParsedQuery(persons: const [
      GalleryPerson(id: 'p1', name: 'Anna', photoCount: 2),
      GalleryPerson(id: 'p2', name: 'Ben', photoCount: 1),
    ]);
    service.hits = ['/Photos/photo-0.jpg'];
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    await searchFor(tester, 'Anna and Ben');

    expect(controller.filter.value.ai!.persons.map((p) => p.id), ['p1', 'p2']);
    // One search carries every chosen person; all of them are required.
    expect(service.lastSearch.personIds, ['p1', 'p2']);
    expect(find.widgetWithText(Chip, 'Anna'), findsOneWidget);
    expect(find.widgetWithText(Chip, 'Ben'), findsOneWidget);

    // US2 scenario 2: removing one pill removes only that person and the
    // search runs again with the other.
    await tester.tap(find.descendant(
        of: find.widgetWithText(Chip, 'Ben'),
        matching: find.byIcon(Icons.cancel)));
    await tester.pumpAndSettle();
    expect(controller.filter.value.ai!.persons.map((p) => p.id), ['p1']);
    expect(service.lastSearch.personIds, ['p1']);
    expect(find.widgetWithText(Chip, 'Anna'), findsOneWidget);
    expect(find.widgetWithText(Chip, 'Ben'), findsNothing);
  });

  testWidgets('picking a second person from People… adds to the required '
      'set instead of replacing it', (tester) async {
    await setUpGallery(itemCount: 5);
    final service = putTwoPersonSearch();
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();

    await pickPerson(tester, 'Anna');
    expect(controller.filter.value.ai?.persons.map((p) => p.id), ['p1']);
    expect(service.lastSearch.personIds, ['p1']);

    // US2 scenario 3: picking a second person while one is already chosen
    // requires BOTH, the same as a typed query naming both.
    await pickPerson(tester, 'Ben');
    expect(controller.filter.value.ai?.persons.map((p) => p.id), ['p1', 'p2'],
        reason: 'People… adds to persons instead of replacing');
    expect(service.lastSearch.personIds, ['p1', 'p2']);
    expect(find.widgetWithText(Chip, 'Anna'), findsOneWidget);
    expect(find.widgetWithText(Chip, 'Ben'), findsOneWidget);

    // Picking an already-chosen person changes nothing: no duplicate pill,
    // no re-search.
    await pickPerson(tester, 'Anna');
    expect(controller.filter.value.ai?.persons.map((p) => p.id), ['p1', 'p2']);
    expect(service.searches.length, 2, reason: 'nothing changed, no request');
  });

  testWidgets('removing the date pill searches again without the range',
      (tester) async {
    await setUpGallery(itemCount: 5);
    final service = putAskSearch();
    service.parseAnswer = GalleryParsedQuery(
      text: 'sunset',
      capturedFrom: DateTime.utc(2026, 6, 1),
      capturedTo: DateTime.utc(2026, 8, 31),
    );
    service.hits = ['/Photos/photo-0.jpg'];
    await tester.pumpWidget(wrap());
    await tester.pumpAndSettle();
    await searchFor(tester, 'sunset over the sea in 2026');
    expect(controller.filter.value.capturedFrom, isNotNull);
    service.searches.clear();

    // The chips run Availability, date range, Place, text, sort, tag, people:
    // with none of the first three set, the date range is the first Chip.
    await tester.tap(find.descendant(
        of: find.byType(Chip).first, matching: find.byTooltip('Delete')));
    await tester.pumpAndSettle();

    expect(controller.filter.value.capturedFrom, isNull);
    expect(controller.filter.value.capturedTo, isNull);
    expect(service.lastSearch.from, isNull);
    expect(service.lastSearch.to, isNull);
    expect(service.lastSearch.q, 'sunset');
  });
}

/// A fake gallery service that knows exactly two NAMED people (US2 needs
/// two distinct picks in the People… dialog). The analysis status answers
/// synchronously so [loadChips] reaches [people] - loadChips bails out of
/// the whole call when the status throws, which the inherited wire version
/// would do under the test binding.
class TwoNamedPeopleService extends FakeGalleryService {
  @override
  Future<GalleryAnalysisStatus> analysisStatus() async =>
      const GalleryAnalysisStatus();

  @override
  Future<List<GalleryPerson>> people() async => const [
        GalleryPerson(id: 'p1', name: 'Anna', photoCount: 2),
        GalleryPerson(id: 'p2', name: 'Ben', photoCount: 1),
      ];
}

/// [FakeShareController] plus the `getShareFor` answer the selection bar's
/// Share asks for on a single selection (FR-015); the fake's inherited
/// noSuchMethod would throw on it otherwise.
class _ShareControllerWithShares extends FakeShareController {
  @override
  String? getShareFor(String path) =>
      sharedPaths[path.startsWith('/') ? path : '/$path'];
}

String _monthName(int month) => const [
      'January',
      'February',
      'March',
      'April',
      'May',
      'June',
      'July',
      'August',
      'September',
      'October',
      'November',
      'December',
    ][month - 1];

class _RefiningChatService extends ChatService {
  _RefiningChatService()
      : super(FakeSettingsController(), FakeLoginController());

  @override
  Future<bool> canRefineImages() async => true;
}
