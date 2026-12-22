import 'package:flutter/foundation.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:integration_test/integration_test.dart';

import 'chat_image_save_target_flow.dart';

void main() {
  IntegrationTestWidgetsFlutterBinding.ensureInitialized();

  testWidgets('WP09 real-stack quickstart section 5 on $wp09SaveTarget', (tester) async {
    try {
      await runChatImageSaveTargetFlow(tester);
    } catch (error, stack) {
      final priorError = tester.takeException();
      IntegrationTestWidgetsFlutterBinding.instance.reportData = {
        'wp09Error': '$error',
        'wp09PriorError': '$priorError',
        'wp09Stack': '$stack',
      };
      debugPrint('[WP09-DEBUG] flow error: $error\n$stack');
      rethrow;
    }
  }, timeout: const Timeout(Duration(minutes: 3)));
}
