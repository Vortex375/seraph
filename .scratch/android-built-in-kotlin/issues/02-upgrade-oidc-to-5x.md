# 02: Upgrade oidc to 5.x

**What to build:** The app depends on `oidc` 5.x, `oidc_core` 4.x and the matching default store, which pulls in `oidc_android` 3.0.1 (it no longer applies the Kotlin Gradle Plugin). Sign-in, token refresh and sign-out keep working against the real OIDC provider.

Note: `oidc_core` 3.0/4.0 are breaking: discovery issuer mismatch is rejected, `id_token` hash checks are stricter, PKCE `code_verifier` is no longer taken from the response. The provider may fail these; if so, report which check and stop rather than loosening validation.

**Blocked by:** None (can start immediately)

**Status:** ready-for-agent

- [ ] Code importing `package:oidc` compiles against the new versions
- [ ] `flutter analyze` reports zero issues
- [ ] `flutter test` passes
- [ ] `flutter build web --release --base-href=/app/` passes
- [ ] `flutter build apk` passes (android plugin set changed)
- [ ] Manual login, token refresh and logout against the real provider succeed
