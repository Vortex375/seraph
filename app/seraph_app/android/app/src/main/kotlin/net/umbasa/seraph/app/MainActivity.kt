package net.umbasa.seraph.app

import android.content.ContentUris
import android.content.Intent
import android.content.pm.PackageManager
import android.content.pm.ResolveInfo
import android.net.Uri
import android.os.Handler
import android.os.Looper
import android.os.StatFs
import android.provider.MediaStore
import androidx.core.content.FileProvider
import com.ryanheise.audioservice.AudioServiceActivity
import io.flutter.embedding.engine.FlutterEngine
import io.flutter.plugin.common.MethodCall
import io.flutter.plugin.common.MethodChannel
import java.io.File
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean

/**
 * The app's launcher Activity. Extends [AudioServiceActivity] rather than
 * `FlutterActivity` directly: audio_service keeps its own long-lived
 * `FlutterEngine` (via `AudioServicePlugin.getFlutterEngine`) so playback
 * survives the Activity being destroyed, and [AudioServiceActivity] is the
 * plugin's documented seam for supplying that engine. AndroidManifest.xml's
 * launcher activity must be this class (`.MainActivity`), not
 * `com.ryanheise.audioservice.AudioServiceActivity` directly, so this file
 * remains the type the manifest names.
 *
 * Gallery Mode's `seraph/local_media` channel handler used to live here, but
 * has moved to the `seraph_local_media` FlutterPlugin
 * (`plugins/seraph_local_media/android/.../SeraphLocalMediaPlugin.kt`). That
 * plugin is auto-registered on EVERY FlutterEngine by
 * `GeneratedPluginRegistrant` - including the separate engines
 * `flutter_foreground_task` and `workmanager` create for headless background
 * backup, which never ran `MainActivity.configureFlutterEngine` and
 * therefore had no handler for `loadOriginal` (the cause of every backup
 * upload reporting "could not read this photo from the device" even though
 * the photo was perfectly readable from the UI). `FlutterActivity`'s own
 * configureFlutterEngine runs the generated registrant (and thus this
 * plugin) on MainActivity's engine, so the channel is registered here too
 * with no override needed - which is why this class had no override before.
 *
 * The `seraph/share` channel added for consistent sharing (specs/006,
 * contracts/android-platform-channel.md) lives here and NOT in a plugin: it
 * serves this Activity's engine only, and one caller (the Dart share layer)
 * does not justify plugin packaging. Its Dart client is
 * `lib/src/share/android_share_bridge.dart`.
 */
class MainActivity : AudioServiceActivity() {

    companion object {
        /** Contract name of the Dart<->native share channel. */
        const val SHARE_CHANNEL = "seraph/share"

        /** Native->Dart method: the relay's credential callback (contract). */
        const val AUTH_HEADERS_METHOD = "authHeaders"

        /** How long the relay waits for Dart to answer `authHeaders`. */
        private const val AUTH_HEADERS_TIMEOUT_SECONDS = 10L

        @Volatile
        private var shareChannel: MethodChannel? = null

        /**
         * The contract's native->Dart `authHeaders`: called from the relay's
         * handler thread, posted to the main looper (where the Dart handler
         * lives), and waited on at most 10 s. A timeout or a missing engine
         * returns null, which fails the read with EIO - the credential path
         * dies with the process (FR-007b), and the token itself is only ever
         * held inside this process, never handed to another app (FR-005).
         */
        fun requestAuthHeaders(force: Boolean): Map<String, String>? {
            val channel = shareChannel ?: return null
            val latch = CountDownLatch(1)
            val outcome = arrayOfNulls<Any>(1)
            val failure = AtomicBoolean(false)
            Handler(Looper.getMainLooper()).post {
                channel.invokeMethod(
                    AUTH_HEADERS_METHOD,
                    mapOf("force" to force),
                    object : MethodChannel.Result {
                        override fun success(result: Any?) {
                            outcome[0] = result
                            latch.countDown()
                        }

                        override fun error(
                            errorCode: String,
                            errorMessage: String?,
                            errorDetails: Any?,
                        ) {
                            failure.set(true)
                            latch.countDown()
                        }

                        override fun notImplemented() {
                            failure.set(true)
                            latch.countDown()
                        }
                    },
                )
            }
            if (!latch.await(AUTH_HEADERS_TIMEOUT_SECONDS, TimeUnit.SECONDS)) {
                return null
            }
            if (failure.get()) {
                return null
            }
            @Suppress("UNCHECKED_CAST")
            return outcome[0] as? Map<String, String>
        }
    }

    override fun configureFlutterEngine(flutterEngine: FlutterEngine) {
        super.configureFlutterEngine(flutterEngine)
        val channel = MethodChannel(flutterEngine.dartExecutor.binaryMessenger, SHARE_CHANNEL)
        channel.setMethodCallHandler { call, result ->
            try {
                handleShareCall(call, result)
            } catch (e: ShareChannelException) {
                // The contract's error codes, shaped for Dart by result.error.
                result.error(e.code, e.message, null)
            } catch (e: Exception) {
                result.error("INTERNAL", e.message, null)
            }
        }
        shareChannel = channel
    }

    /**
     * The `seraph/share` handler, exactly per
     * contracts/android-platform-channel.md: `openWith`, `openDeviceCopy`,
     * `send`, `sendText` and `freeSpace`.
     */
    private fun handleShareCall(call: MethodCall, result: MethodChannel.Result) {
        when (call.method) {
            "openWith" -> handleOpenWith(call, result)
            "openDeviceCopy" -> handleOpenDeviceCopy(call, result)
            "send" -> handleSend(call, result)
            "sendText" -> handleSendText(call, result)
            "freeSpace" -> handleFreeSpace(call, result)
            else -> result.notImplemented()
        }
    }

    /**
     * The free bytes on the volume holding [path], for the Send
     * free-space check (research.md R3): the app compares a selection's
     * total size against this before downloading anything into the cache.
     * A path that cannot be stat'ed fails with INTERNAL, which Dart reads
     * as "cannot report" and does not refuse on.
     */
    private fun handleFreeSpace(call: MethodCall, result: MethodChannel.Result) {
        val path = call.argument<String>("path")
            ?: throw IllegalArgumentException("freeSpace needs a path")
        val stats = StatFs(File(path).canonicalPath)
        result.success(stats.availableBytes)
    }

    /**
     * Registers a [RelayEntry] for the file and starts ACTION_VIEW on its
     * `content://<appId>.relay/<id>/<name>` URI with a per-URI read grant
     * through a chooser. Returns false when no installed app handles the
     * type (contract); the credentials stay behind [RelayProvider].
     */
    private fun handleOpenWith(call: MethodCall, result: MethodChannel.Result) {
        val url = call.argument<String>("url")
            ?: throw IllegalArgumentException("openWith needs a url")
        val name = call.argument<String>("name")
            ?: throw IllegalArgumentException("openWith needs a name")
        val mimeType = call.argument<String>("mimeType")
            ?: throw IllegalArgumentException("openWith needs a mimeType")
        val size = (call.argument<Any>("size") as? Number)?.toLong() ?: 0L
        val id = RelayRegistry.register(url, name, mimeType, size)
        val uri = Uri.parse("content://${packageName}.${RelayProvider.AUTHORITY_SUFFIX}/$id/${Uri.encode(name)}")
        val intent = Intent(Intent.ACTION_VIEW)
            .setDataAndType(uri, mimeType)
            .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
        if (!resolves(intent)) {
            result.success(false)
            return
        }
        startActivity(Intent.createChooser(intent, null))
        result.success(true)
    }

    /**
     * Resolves a device copy's MediaStore URI by relativePath + displayName
     * (the same identity pair Gallery Mode's mirror persists, research.md
     * R3/R4) and starts ACTION_VIEW on it, read-only granted. A missing copy
     * fails with NOT_FOUND, per the contract.
     */
    private fun handleOpenDeviceCopy(call: MethodCall, result: MethodChannel.Result) {
        val relativePath = call.argument<String>("relativePath") ?: ""
        val displayName = call.argument<String>("displayName") ?: ""
        val mimeType = call.argument<String>("mimeType")
        val uri = resolveMediaStoreUri(relativePath, displayName)
            ?: throw ShareChannelException("NOT_FOUND", "No device copy at $relativePath/$displayName")
        val type = mimeType ?: contentResolver.getType(uri) ?: "*/*"
        val intent = Intent(Intent.ACTION_VIEW)
            .setDataAndType(uri, type)
            .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
        if (!resolves(intent)) {
            result.success(false)
            return
        }
        startActivity(Intent.createChooser(intent, null))
        result.success(true)
    }

    /**
     * ACTION_SEND (one file) or ACTION_SEND_MULTIPLE (many), through a
     * chooser with a read grant. A `path` is a cache file under
     * `<cacheDir>/send/` shared through the FileProvider; a `relativePath`
     * is a device copy shared as its MediaStore URI with no copy made
     * (research.md R3). FR-009: original names and types - the FileProvider
     * path keeps the file name, each stream's own type travels with its URI,
     * and the intent type is the shared type when all files agree, else
     * the all-matching wildcard, so a mixed multi-send presents no file
     * under another's type.
     */
    private fun handleSend(call: MethodCall, result: MethodChannel.Result) {
        @Suppress("UNCHECKED_CAST")
        val files = call.argument<List<Map<String, Any?>>>("files")
            ?: throw IllegalArgumentException("send needs a files list")
        if (files.isEmpty()) {
            throw IllegalArgumentException("send needs at least one file")
        }
        val uris = ArrayList<Uri>(files.size)
        var sharedMimeType: String? = null
        var allShareOneType = true
        for (file in files) {
            val path = file["path"] as? String
            val relativePath = file["relativePath"] as? String
            val displayName = file["displayName"] as? String
            val mimeType = file["mimeType"] as? String
            val uri = when {
                path != null ->
                    FileProvider.getUriForFile(this, "$packageName.files", File(path))
                relativePath != null && displayName != null ->
                    resolveMediaStoreUri(relativePath, displayName)
                        ?: throw ShareChannelException(
                            "NOT_FOUND",
                            "No device copy at $relativePath/$displayName",
                        )
                else ->
                    throw IllegalArgumentException(
                        "each send file needs a path or a relativePath + displayName",
                    )
            }
            uris.add(uri)
            if (sharedMimeType == null) sharedMimeType = mimeType
            if (mimeType != sharedMimeType) allShareOneType = false
        }
        // FR-009: every stream keeps its own type - the FileProvider path
        // carries the name and each URI answers getType with the file's own
        // MIME type. The intent type only filters the chooser: the shared
        // type when all files agree (single file included), "*/*" for a
        // mixed-type multi-send, so no stream is presented under another
        // file's type (research.md R3: send(paths, mimeTypes) plural).
        val intentType =
            if (allShareOneType && sharedMimeType != null) sharedMimeType else "*/*"
        val intent = if (uris.size == 1) {
            Intent(Intent.ACTION_SEND)
                .setType(intentType)
                .putExtra(Intent.EXTRA_STREAM, uris[0])
        } else {
            Intent(Intent.ACTION_SEND_MULTIPLE)
                .setType(intentType)
                .putParcelableArrayListExtra(Intent.EXTRA_STREAM, uris)
        }
        intent.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
        if (!resolves(intent)) {
            throw ShareChannelException("NO_ACTIVITY", "No app can handle this share")
        }
        startActivity(Intent.createChooser(intent, null))
        result.success(null)
    }

    /** ACTION_SEND text/plain through a chooser - Send link (research.md R3). */
    private fun handleSendText(call: MethodCall, result: MethodChannel.Result) {
        val text = call.argument<String>("text")
            ?: throw IllegalArgumentException("sendText needs a text")
        val intent = Intent(Intent.ACTION_SEND)
            .setType("text/plain")
            .putExtra(Intent.EXTRA_TEXT, text)
        if (!resolves(intent)) {
            throw ShareChannelException("NO_ACTIVITY", "No app can handle text/plain")
        }
        startActivity(Intent.createChooser(intent, null))
        result.success(null)
    }

    /** Package-visibility check for [intent]; the manifest's <queries> make the installed handlers visible. */
    private fun resolves(intent: Intent): Boolean {
        val info: ResolveInfo? = packageManager.resolveActivity(intent, PackageManager.MATCH_DEFAULT_ONLY)
        return info != null
    }

    /**
     * The device copy's MediaStore URI by (relativePath, displayName) - the
     * same identity pair `loadOriginal` resolves in the local-media plugin -
     * over [MediaStore.Files] so photos and videos both resolve. Null when no
     * row matches, never throws.
     */
    private fun resolveMediaStoreUri(relativePath: String, displayName: String): Uri? {
        val collection = MediaStore.Files.getContentUri("external")
        val projection = arrayOf(MediaStore.Files.FileColumns._ID)
        val selection = "${MediaStore.Files.FileColumns.RELATIVE_PATH} = ? AND " +
            "${MediaStore.Files.FileColumns.DISPLAY_NAME} = ?"
        val selectionArgs = arrayOf(relativePath, displayName)
        contentResolver.query(collection, projection, selection, selectionArgs, null)?.use { cursor ->
            if (cursor.moveToFirst()) {
                val id = cursor.getLong(cursor.getColumnIndexOrThrow(MediaStore.Files.FileColumns._ID))
                return ContentUris.withAppendedId(collection, id)
            }
        }
        return null
    }
}


/**
 * The errors contracts/android-platform-channel.md defines for the share
 * channel (`NOT_FOUND`, `NO_ACTIVITY`); the channel handler turns it into a
 * `PlatformException` on the Dart side via `result.error`. This embedding
 * version has no `io.flutter.plugin.common.PlatformException` to throw.
 */
class ShareChannelException(val code: String, message: String) : Exception(message)
