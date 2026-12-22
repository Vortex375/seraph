import 'package:flutter_test/flutter_test.dart';
import 'package:integration_test/integration_test.dart';

import '../test/chat/chat_image_save_target_flow.dart';

void main() {
  IntegrationTestWidgetsFlutterBinding.ensureInitialized();

  testWidgets('WP09 quickstart section 5 Save flow on $wp09SaveTarget', (tester) async {
    await runChatImageSaveTargetFlow(tester);
  });
}
