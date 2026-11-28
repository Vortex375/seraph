# 03: Switch the Android build to built-in Kotlin

**What to build:** `android.builtInKotlin=true`, with the Kotlin Gradle Plugin removed from the app module (plugin line and settings entry) and from the `seraph_local_media` plugin (plugin line and KGP classpath). Keep the `kotlin { compilerOptions }` blocks. `workmanager_android` already handles this and needs no change. Replace the stale "blocked upstream" comments in the Gradle files with the current state.

**Blocked by:** 02: Upgrade oidc to 5.x (AGP 9 fails the build while any module applies `kotlin-android` with the flag true)

**Status:** ready-for-agent

- [ ] `flutter build apk` succeeds with no Kotlin Gradle Plugin warnings
- [ ] `flutter build web --release --base-href=/app/` passes
- [ ] `flutter analyze` reports zero issues
- [ ] No remaining `kotlin-android` application in the app or `seraph_local_media`; comments updated
