# 01: Silence the Gradle native-access warning

**What to build:** `flutter build apk` no longer prints the `System::load` / `--enable-native-access` warnings. The fix is a JVM flag for the Gradle daemon, with the shell-level `JAVA_TOOL_OPTIONS` as fallback if the client JVM still warns.

**Blocked by:** None (can start immediately)

**Status:** ready-for-agent

- [ ] `flutter build apk` output contains none of the four native-access warning lines
- [ ] The APK build still succeeds
