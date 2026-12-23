import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';

/// Previous/next buttons over a viewer's [PageView], for web and desktop.
///
/// A horizontal swipe pages the viewers on touch screens and trackpads, but
/// a plain mouse cannot swipe, so without these there is no way to the next
/// photo. The mobile app keeps swipe only.
bool get photoPagerArrowsEnabled =>
    kIsWeb ||
    const {TargetPlatform.linux, TargetPlatform.macOS, TargetPlatform.windows}
        .contains(defaultTargetPlatform);

/// Stacks previous/next buttons on [child], the viewer's [PageView] driven
/// by [controller]. [visible] follows the viewer's chrome (hidden in
/// full-screen) and is false while zoomed, where a drag pans instead.
class PhotoPagerArrows extends StatelessWidget {
  const PhotoPagerArrows({
    super.key,
    required this.controller,
    required this.itemCount,
    required this.visible,
    required this.child,
    this.enabled,
  });

  final PageController controller;
  final int itemCount;
  final bool visible;
  final Widget child;

  /// Overrides [photoPagerArrowsEnabled]; for tests.
  final bool? enabled;

  static const _duration = Duration(milliseconds: 250);

  @override
  Widget build(BuildContext context) {
    if (!(enabled ?? photoPagerArrowsEnabled)) return child;
    return Stack(
      fit: StackFit.expand,
      children: [
        child,
        if (visible)
          ListenableBuilder(
            listenable: controller,
            builder: (context, _) {
              final page = controller.hasClients
                  ? (controller.page ?? controller.initialPage.toDouble())
                      .round()
                  : controller.initialPage;
              return Stack(
                children: [
                  if (page > 0)
                    _arrow(
                      alignment: Alignment.centerLeft,
                      icon: Icons.chevron_left,
                      tooltip: 'Previous',
                      onPressed: () => controller.previousPage(
                          duration: _duration, curve: Curves.easeOut),
                    ),
                  if (page < itemCount - 1)
                    _arrow(
                      alignment: Alignment.centerRight,
                      icon: Icons.chevron_right,
                      tooltip: 'Next',
                      onPressed: () => controller.nextPage(
                          duration: _duration, curve: Curves.easeOut),
                    ),
                ],
              );
            },
          ),
      ],
    );
  }

  Widget _arrow({
    required Alignment alignment,
    required IconData icon,
    required String tooltip,
    required VoidCallback onPressed,
  }) {
    return Align(
      alignment: alignment,
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 8),
        child: IconButton.filled(
          style: IconButton.styleFrom(
            backgroundColor: Colors.black45,
            foregroundColor: Colors.white,
          ),
          iconSize: 32,
          tooltip: tooltip,
          onPressed: onPressed,
          icon: Icon(icon),
        ),
      ),
    );
  }
}
