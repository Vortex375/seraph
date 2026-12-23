import 'dart:ui';

/// What one mouse-wheel or trackpad scroll over a full-screen photo does.
enum PhotoWheelAction {
  /// Leave the event to the viewer's pager: a horizontal trackpad swipe at 1x
  /// pages to the neighbouring photo, as it does over the thumbnail.
  page,

  /// Zoom about the pointer (the vertical mouse wheel).
  zoom,

  /// Move the zoomed photo sideways; paging is off while zoomed.
  pan,
}

/// Decides by the dominant axis of the scroll [delta]: a mouse wheel scrolls
/// vertically, a sideways trackpad swipe horizontally.
PhotoWheelAction photoWheelAction(Offset delta, {required bool zoomed}) {
  if (delta.dx.abs() <= delta.dy.abs()) return PhotoWheelAction.zoom;
  return zoomed ? PhotoWheelAction.pan : PhotoWheelAction.page;
}
