import 'package:flutter_test/flutter_test.dart';
import 'package:get/get.dart';
import 'package:oidc/oidc.dart';
import 'package:seraph_app/src/login/login_controller.dart';

void main() {
  test('refreshes an about-to-expire token before building the header',
      () async {
    final login = _FakeLoginController(_FakeUser('old', expiring: true));

    expect(await login.authHeaders(), {'Authorization': 'Bearer new'});
    expect(login.refreshes, 1);
  });

  test('uses a fresh token as-is', () async {
    final login = _FakeLoginController(_FakeUser('old', expiring: false));

    expect(await login.authHeaders(), {'Authorization': 'Bearer old'});
    expect(login.refreshes, 0);
  });

  test('sends no header without a user', () async {
    expect(await _FakeLoginController(null).authHeaders(), isEmpty);
  });
}

class _FakeLoginController extends GetxController implements LoginController {
  _FakeLoginController(OidcUser? user) : _currentUser = Rx<OidcUser?>(user);

  final Rx<OidcUser?> _currentUser;
  final Rx<bool> _isInitialized = true.obs;
  int refreshes = 0;

  @override
  Rx<bool> get isInitialized => _isInitialized;

  @override
  Rx<OidcUser?> get currentUser => _currentUser;

  @override
  Future<void> refreshTokenIfNeeded({bool force = false}) async {
    refreshes++;
    _currentUser.value = _FakeUser('new', expiring: false);
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

class _FakeUser implements OidcUser {
  _FakeUser(String accessToken, {required bool expiring})
      : token = _FakeToken(accessToken, expiring);

  @override
  final OidcToken token;

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

class _FakeToken implements OidcToken {
  _FakeToken(this.accessToken, this._expiring);

  @override
  final String accessToken;
  final bool _expiring;

  @override
  Duration? get expiresIn => const Duration(minutes: 5);

  @override
  bool isAccessTokenAboutToExpire({
    DateTime? now,
    DateTime? overrideCreationTime,
    Duration tolerance = const Duration(minutes: 1),
  }) =>
      _expiring;

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}
