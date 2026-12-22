import 'package:flutter_test/flutter_test.dart';
import 'package:integration_test/integration_test.dart';

import 'chat_image_save_target_flow.dart';

/// Explicit web entry point: this filename intentionally has no `_test.dart`
/// suffix, so the default VM suite does not require the local WP09 server.
/// Run with `flutter test --platform chrome test/chat/chat_image_save_web.dart`.
void main() {
  IntegrationTestWidgetsFlutterBinding.ensureInitialized();

  testWidgets('WP09 quickstart section 5 Save flow on $wp09SaveTarget', (tester) async {
    await runChatImageSaveTargetFlow(tester);
  });
}
