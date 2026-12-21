import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';
import 'package:seraph_app/src/share/share_controller.dart';
import 'package:seraph_app/src/share/share_view.dart';

/// A [ShareController] with settable state, as ShareView reads it.
class _FakeShareController extends GetxController
    implements ShareController {
  @override
  final RxBool shareMode = true.obs;

  @override
  final RxBool fail = false.obs;

  @override
  final RxBool ready = false.obs;

  @override
  final RxBool isDir = false.obs;

  @override
  final Rx<String?> title = Rx(null);

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

void main() {
  late _FakeShareController controller;

  setUp(() {
    Get.testMode = true;
    Get.reset();
    controller = _FakeShareController();
    Get.put<ShareController>(controller);
  });

  tearDown(Get.reset);

  Future<void> pumpView(WidgetTester tester) async {
    await tester.pumpWidget(const MaterialApp(home: ShareView()));
    await tester.pump();
  }

  testWidgets('shows the loading state until the share resolves',
      (tester) async {
    await pumpView(tester);
    expect(find.text('One moment please'), findsOneWidget);
    expect(find.text("Sorry, there's nothing here"), findsNothing);
  });

  testWidgets('a root that answers 404 shows "Sorry, there\'s nothing here" '
      '(T015)', (tester) async {
    controller.fail.value = true;
    controller.ready.value = true;
    await pumpView(tester);
    expect(find.text("Sorry, there's nothing here"), findsOneWidget);
    expect(find.byIcon(Icons.not_interested), findsOneWidget);
  });

  // The isDir branch itself (browser for true, viewer for false) is
  // unchanged code and needs the full file-browser/viewer dependencies,
  // which this unit test does not provide; it is gated on the web build and
  // the manual check instead.
}
