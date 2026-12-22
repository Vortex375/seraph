import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:seraph_app/src/widgets/fast_scroll.dart';

void main() {
  const handle = Key('fast-scroll-handle');
  final names = [
    for (var i = 0; i < 26 * 4; i++) '${'abcdefghijklmnopqrstuvwxyz'[i ~/ 4]}$i'
  ];

  Widget app(List<String> items, ScrollController controller) => MaterialApp(
        home: Scaffold(
          body: FastScroll(
            controller: controller,
            label: FastScroll.letter(items),
            builder: (context, scroll) => ListView.builder(
              controller: scroll,
              itemExtent: 56,
              itemCount: items.length,
              itemBuilder: (context, i) => Text(items[i]),
            ),
          ),
        ),
      );

  testWidgets('dragging the handle scrolls and shows the letter',
      (tester) async {
    final controller = ScrollController();
    await tester.pumpWidget(app(names, controller));
    await tester.pumpAndSettle();

    final gesture =
        await tester.startGesture(tester.getCenter(find.byKey(handle)));
    await gesture.moveBy(const Offset(0, 30));
    await gesture.moveBy(const Offset(0, 1000));
    await tester.pump();
    expect(controller.offset, controller.position.maxScrollExtent);
    expect(find.text('Z'), findsOneWidget);

    await gesture.up();
    await tester.pump();
    expect(find.text('Z'), findsNothing);
  });

  testWidgets('the right edge away from the handle only scrolls normally',
      (tester) async {
    final controller = ScrollController();
    await tester.pumpWidget(app(names, controller));
    await tester.pumpAndSettle();

    final size = tester.getSize(find.byType(FastScroll));
    await tester.dragFrom(
        Offset(size.width - 4, size.height / 2), const Offset(0, 100));
    await tester.pumpAndSettle();
    // a handle drag downwards would have jumped down the list
    expect(controller.offset, 0);
  });

  testWidgets('a short list has no handle', (tester) async {
    await tester.pumpWidget(app(names.sublist(0, 12), ScrollController()));
    await tester.pumpAndSettle();
    expect(find.byKey(handle), findsNothing);
  });
}
