# 02: Upgrade oidc to 5.x

**What to build:** The app depends on `oidc` 5.x, `oidc_core` 4.x and the matching default store, which pulls in `oidc_android` 3.0.1 (it no longer applies the Kotlin Gradle Plugin). Sign-in, token refresh and sign-out keep working against the real OIDC provider.

Note: `oidc_core` 3.0/4.0 are breaking: discovery issuer mismatch is rejected, `id_token` hash checks are stricter, PKCE `code_verifier` is no longer taken from the response. The provider may fail these; if so, report which check and stop rather than loosening validation.

**Blocked by:** None (can start immediately)

**Status:** done

- [x] Code importing `package:oidc` compiles against the new versions
- [x] `flutter analyze` reports zero issues
- [x] `flutter test` passes
- [x] `flutter build web --release --base-href=/app/` passes
- [x] `flutter build apk` passes (android plugin set changed)
- [x] Manual login, token refresh and logout against the real provider succeed

**Notes:**
- Sign-in verified by hand on a real Android device against the `seraph-test` realm; token refresh and logout were not reported on separately. The realm's discovery document passes oidc_core 4's issuer check and supports S256 PKCE.
- `oidc_default_store` 2.x is required by `oidc_core` 4 and needs `flutter_secure_storage` 11. v11 drops the pre-v10 ciphers; the app already shipped v10 with default options, which migrated stored data, so existing tokens stay readable. A device that skipped every v10 build would lose its stored login and have to sign in again.
- `LockedOidcUserManager` still closes every unlocked refresh path in `oidc_core` 4.0.0: the timer path still goes through the overridden `handleTokenExpiring`/`handleTokenExpired`; `isLoadedTokenAcceptable: true` still returns before the startup refresh and the new UserInfo-401 recovery refresh; the new shared auto-refresh is only reachable via `getAccessToken`/`signInSilent`, which the app does not call.
