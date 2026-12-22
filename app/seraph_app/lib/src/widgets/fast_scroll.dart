import 'package:flutter/material.dart';

/// The app's draggable scroll handle for long lists and grids.
///
/// Only the handle itself reacts to drags: touches elsewhere along the right
/// edge fall through to the list, so the Android back gesture does not move it.
/// The handle shows once the content is more than two viewports long, and
/// while it is dragged [label] is shown at the top.
///
/// [builder] must hand the given controller to its scroll view.
class FastScroll extends StatefulWidget {
  const FastScroll({
    super.key,
    this.controller,
    required this.builder,
    this.label,
  });

  /// The scroll view's controller, when the caller needs one of its own.
  final ScrollController? controller;

  final Widget Function(BuildContext context, ScrollController controller)
      builder;

  /// What is at [fraction] (0..1) of the list; see [at] and [letter].
  final String? Function(double fraction)? label;

  /// The item [fraction] of the way through [items], which must not be empty.
  static T at<T>(List<T> items, double fraction) =>
      items[(fraction.clamp(0.0, 1.0) * (items.length - 1)).round()];

  /// A label showing the first letter of the name at the dragged position.
  /// [names] must be in the list's own order.
  static String? Function(double) letter(List<String> names) => (fraction) {
        if (names.isEmpty) return null;
        final name = at(names, fraction).trim();
        if (name.isEmpty) return null;
        return String.fromCharCode(name.runes.first).toUpperCase();
      };

  @override
  State<FastScroll> createState() => _FastScrollState();
}

class _FastScrollState extends State<FastScroll> {
  static const double _handleWidth = 24;
  static const double _handleHeight = 48;

  ScrollController? _ownController;
  ScrollController get _controller =>
      widget.controller ?? (_ownController ??= ScrollController());

  double _fraction = 0;
  bool _long = false;
  bool _dragging = false;

  @override
  void dispose() {
    _ownController?.dispose();
    super.dispose();
  }

  bool _onMetrics(ScrollMetrics metrics, int depth) {
    if (depth != 0 || metrics.axis != Axis.vertical || _dragging) {
      return false;
    }
    final max = metrics.maxScrollExtent;
    final long = max > metrics.viewportDimension;
    final fraction = max <= 0 ? 0.0 : (metrics.pixels / max).clamp(0.0, 1.0);
    if (long != _long || fraction != _fraction) {
      setState(() {
        _long = long;
        _fraction = fraction;
      });
    }
    return false;
  }

  void _drag(double delta, double travel) {
    if (travel <= 0) return;
    setState(() => _fraction = (_fraction + delta / travel).clamp(0.0, 1.0));
    // a shared controller can briefly have two lists during a route change
    for (final position in _controller.positions) {
      position.jumpTo(_fraction * position.maxScrollExtent);
    }
  }

  void _endDrag() => setState(() => _dragging = false);

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return LayoutBuilder(builder: (context, constraints) {
      final travel = constraints.maxHeight - _handleHeight;
      final label = _dragging ? widget.label?.call(_fraction) : null;
      return Stack(
        children: [
          // the handle replaces the desktop platforms' own scrollbar
          ScrollConfiguration(
            behavior:
                ScrollConfiguration.of(context).copyWith(scrollbars: false),
            child: NotificationListener<ScrollMetricsNotification>(
              onNotification: (n) => _onMetrics(n.metrics, n.depth),
              child: NotificationListener<ScrollUpdateNotification>(
                onNotification: (n) => _onMetrics(n.metrics, n.depth),
                child: widget.builder(context, _controller),
              ),
            ),
          ),
          if (_long && travel > 0)
            Positioned(
              top: _fraction * travel,
              right: 2,
              child: GestureDetector(
                behavior: HitTestBehavior.opaque,
                onVerticalDragStart: (_) => setState(() => _dragging = true),
                onVerticalDragUpdate: (d) => _drag(d.delta.dy, travel),
                onVerticalDragEnd: (_) => _endDrag(),
                onVerticalDragCancel: _endDrag,
                child: Semantics(
                  label: 'Scroll handle',
                  child: Container(
                    key: const Key('fast-scroll-handle'),
                    width: _handleWidth,
                    height: _handleHeight,
                    decoration: BoxDecoration(
                      color: theme.colorScheme.secondaryContainer,
                      borderRadius: BorderRadius.circular(12),
                    ),
                    child: Icon(
                      Icons.unfold_more,
                      size: 18,
                      color: theme.colorScheme.onSecondaryContainer,
                    ),
                  ),
                ),
              ),
            ),
          if (label != null)
            Positioned(
              top: 8,
              left: 0,
              right: 0,
              child: IgnorePointer(
                child: Center(
                  child: Container(
                    padding:
                        const EdgeInsets.symmetric(horizontal: 20, vertical: 8),
                    decoration: BoxDecoration(
                      color: theme.colorScheme.inverseSurface,
                      borderRadius: BorderRadius.circular(20),
                    ),
                    child: Text(
                      label,
                      style: theme.textTheme.titleLarge
                          ?.copyWith(color: theme.colorScheme.onInverseSurface),
                    ),
                  ),
                ),
              ),
            ),
        ],
      );
    });
  }
}
