# 03: Switch the Android build to built-in Kotlin

**What to build:** `android.builtInKotlin=true`, with the Kotlin Gradle Plugin removed from the app module (plugin line and settings entry) and from the `seraph_local_media` plugin (plugin line and KGP classpath). Keep the `kotlin { compilerOptions }` blocks. `workmanager_android` already handles this and needs no change. Replace the stale "blocked upstream" comments in the Gradle files with the current state.

**Blocked by:** 02: Upgrade oidc to 5.x (AGP 9 fails the build while any module applies `kotlin-android` with the flag true)

**Status:** done

- [x] `flutter build apk` succeeds with no Kotlin Gradle Plugin warnings, except the `workmanager_android` false positive (see notes)
- [x] `flutter build web --release --base-href=/app/` passes
- [x] `flutter analyze` reports zero issues
- [x] No remaining `kotlin-android` application in the app or `seraph_local_media`; comments updated

**Notes:**
- The settings entry for `org.jetbrains.kotlin.android` 2.4.0 (`apply false`) has to stay: without it AGP 9.1's built-in Kotlin uses its bundled KGP 2.2.10, and Flutter refuses anything below 2.2.20. It is never applied, only put on the classpath.
- `workmanager_android` 0.10.9 is still listed in the plugin warning. Flutter finds KGP plugins by a regex scan of each build script, and workmanager keeps an `apply plugin: 'kotlin-android'` line inside an `if (!builtInKotlin)` branch. With the flag true that branch does not run (AGP 9 would fail the build if it did). It clears only when workmanager drops that line upstream: tracked in fluttercommunity/flutter_workmanager#743 (fix PR #744 closed unmerged). Decision: wait for upstream rather than vendor a patched copy. flutter/flutter#189770 says a future Flutter will fail the build on this pattern, so if a Flutter upgrade turns the warning into an error first, vendor `workmanager_android` with the guarded block removed.
- The `seraph_local_media` JVM unit tests (8) pass under built-in Kotlin.
