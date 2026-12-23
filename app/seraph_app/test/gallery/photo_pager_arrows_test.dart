import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:seraph_app/src/gallery/photo_pager_arrows.dart';

void main() {
  late PageController controller;

  setUp(() => controller = PageController());
  tearDown(() => controller.dispose());

  Widget viewer({bool visible = true, bool enabled = true, int count = 3}) =>
      MaterialApp(
        home: Scaffold(
          body: PhotoPagerArrows(
            controller: controller,
            itemCount: count,
            visible: visible,
            enabled: enabled,
            child: PageView.builder(
              controller: controller,
              itemCount: count,
              itemBuilder: (context, index) => Center(child: Text('photo $index')),
            ),
          ),
        ),
      );

  testWidgets('next and previous page through the photos and stop at the ends',
      (tester) async {
    await tester.pumpWidget(viewer());
    expect(find.byTooltip('Previous'), findsNothing);
    expect(find.byTooltip('Next'), findsOneWidget);

    await tester.tap(find.byTooltip('Next'));
    await tester.pumpAndSettle();
    expect(find.text('photo 1'), findsOneWidget);
    expect(find.byTooltip('Previous'), findsOneWidget);

    await tester.tap(find.byTooltip('Next'));
    await tester.pumpAndSettle();
    expect(find.text('photo 2'), findsOneWidget);
    expect(find.byTooltip('Next'), findsNothing);

    await tester.tap(find.byTooltip('Previous'));
    await tester.pumpAndSettle();
    expect(find.text('photo 1'), findsOneWidget);
  });

  testWidgets('hidden with the chrome, while zoomed, and in the mobile app',
      (tester) async {
    await tester.pumpWidget(viewer(visible: false));
    expect(find.byType(IconButton), findsNothing);

    await tester.pumpWidget(viewer(enabled: false));
    expect(find.byType(IconButton), findsNothing);
  });

  testWidgets('a single photo shows no buttons', (tester) async {
    await tester.pumpWidget(viewer(count: 1));
    expect(find.byType(IconButton), findsNothing);
  });
}
