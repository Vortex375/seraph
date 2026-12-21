# Contract: Android platform channel `seraph/share` and the relay provider

The channel lives in the app module (`app/seraph_app/android/app/src/main/kotlin/.../MainActivity.kt`
plus a `RelayProvider.kt` next to it). It is not a plugin: one caller and one platform. Calls are made only
when `!kIsWeb && Platform.isAndroid`.

## Dart → native

| Method | Arguments | Result | Behaviour |
|--------|-----------|--------|-----------|
| `openWith` | `{url: String, name: String, mimeType: String, size: int}` | `bool` (`false`: no app handles the type) | Registers a RelayEntry and starts `ACTION_VIEW` on `content://<appId>.relay/<id>/<name>` with `FLAG_GRANT_READ_URI_PERMISSION` and `Intent.createChooser`. |
| `openDeviceCopy` | `{relativePath, displayName, mimeType}` | `bool` | Resolves the MediaStore URI and starts `ACTION_VIEW` on it, granted read-only. |
| `send` | `{files: [{path?: String, relativePath?: String, displayName: String, mimeType: String}]}` | `void` | `ACTION_SEND` (one file) or `ACTION_SEND_MULTIPLE`. A `path` is a cache file shared through `FileProvider` (`<appId>.files`, root `cache/send/`). A `relativePath` is a device copy shared as its MediaStore URI. `EXTRA_STREAM` is granted read-only. |
| `sendText` | `{text: String}` | `void` | `ACTION_SEND` `text/plain`, through a chooser (Share link → Send link). |
| `freeSpace` | `{path: String}` | `long`: free bytes on the volume holding `path` | The Send free-space check (research.md R3): the app compares a selection's total size against this before downloading anything into `cache/send/`. A path that cannot be stat'ed fails with `INTERNAL`. |

Errors: a `PlatformException` with code `NOT_FOUND` (device copy missing) or `NO_ACTIVITY`.

## Native → Dart

| Method | Arguments | Result |
|--------|-----------|--------|
| `authHeaders` | `{force: bool}` | `Map<String,String>`: the same headers `FileService.getRequestHeaders()` returns. With `force: true` the token is refreshed first. |

It is called from the relay's handler thread by posting to the main looper and waiting at most 10 s. A
timeout or a missing engine fails the read with `EIO`.

## `RelayProvider` (`<provider android:authorities="${applicationId}.relay" android:exported="false" android:grantUriPermissions="true">`)

| Call | Answer |
|------|--------|
| `getType(uri)` | the entry's `mimeType` |
| `query(uri, …)` | one row: `DISPLAY_NAME`, `SIZE` |
| `openFile(uri, "r")` | `StorageManager.openProxyFileDescriptor(MODE_READ_ONLY, callback, handlerThread)` |
| `openFile(uri, mode≠"r")` | `SecurityException` |
| unknown `id` | `FileNotFoundException` |

The callback works as follows:
- `onGetSize` returns `size`.
- `onRead(offset, len, buf)` serves from a 1 MiB read-ahead window. On a miss it issues
  `GET url` with `Range: bytes=offset-(offset+window-1)` and the cached auth headers.
  - On a `401` or `403` it calls `authHeaders(force: true)` and retries once.
  - Any other failure throws `ErrnoException(EIO)`.
- `onRelease` drops the window.

Security (FR-007b):
- The provider is not exported. Only URIs granted per intent are readable.
- The `id` is 128 bits from `SecureRandom`.
- Entries exist only in process memory.
