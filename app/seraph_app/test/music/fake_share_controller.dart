import 'package:get/get.dart';
import 'package:seraph_app/src/share/share_controller.dart';

/// A [ShareController] outside share mode, as `seraphAppBar` needs one.
class FakeShareController extends GetxController implements ShareController {
  @override
  final RxBool shareMode = false.obs;

  @override
  final Rx<String?> title = Rx(null);

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}
