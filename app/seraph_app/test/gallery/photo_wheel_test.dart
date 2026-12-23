import 'package:flutter_test/flutter_test.dart';
import 'package:seraph_app/src/gallery/photo_wheel.dart';

void main() {
  test('a sideways trackpad swipe at 1x is left to the pager', () {
    expect(photoWheelAction(const Offset(-40, 3), zoomed: false),
        PhotoWheelAction.page);
  });

  test('a sideways swipe while zoomed pans the photo', () {
    expect(photoWheelAction(const Offset(40, -2), zoomed: true),
        PhotoWheelAction.pan);
  });

  test('the vertical mouse wheel zooms, zoomed or not', () {
    expect(photoWheelAction(const Offset(0, -100), zoomed: false),
        PhotoWheelAction.zoom);
    expect(photoWheelAction(const Offset(5, 100), zoomed: true),
        PhotoWheelAction.zoom);
  });
}
