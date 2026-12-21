package net.umbasa.seraph.app

import android.content.ContentProvider
import android.content.ContentValues
import android.database.Cursor
import android.database.MatrixCursor
import android.net.Uri
import android.os.Handler
import android.os.HandlerThread
import android.os.ParcelFileDescriptor
import android.os.ProxyFileDescriptorCallback
import android.os.storage.StorageManager
import android.provider.OpenableColumns
import android.system.ErrnoException
import android.system.OsConstants
import android.util.Base64
import java.io.FileNotFoundException
import java.io.IOException
import java.net.HttpURLConnection
import java.net.URL
import java.security.SecureRandom
import kotlin.math.min

/**
 * A file the user explicitly opened with another app, registered by
 * [MainActivity]'s `openWith` for the lifetime of the process. Lives only in
 * memory (data-model.md RelayEntry): the id is 128 bits from [SecureRandom],
 * the entries vanish with the process, and [RelayRegistry] evicts the oldest
 * entry beyond [MAX_ENTRIES] - so the relay never outlives the user's intent
 * to open a file, nor the app itself (FR-007b).
 */
data class RelayEntry(
    val id: String,
    val url: String,
    val displayName: String,
    val mimeType: String,
    val size: Long,
)

/**
 * The process-memory registry of [RelayEntry]s behind [RelayProvider]. Keys
 * are unguessable 128-bit ids; the map is insertion-ordered so eviction can
 * drop the oldest entry once [MAX_ENTRIES] are held.
 */
object RelayRegistry {
    const val MAX_ENTRIES = 64

    private val lock = Any()
    private val entries = LinkedHashMap<String, RelayEntry>()
    private val random = SecureRandom()

    /** Registers [url] under a fresh 128-bit id and returns that id. */
    fun register(url: String, displayName: String, mimeType: String, size: Long): String {
        val bytes = ByteArray(16)
        random.nextBytes(bytes)
        val id = Base64.encodeToString(bytes, Base64.URL_SAFE or Base64.NO_WRAP or Base64.NO_PADDING)
        synchronized(lock) {
            entries[id] = RelayEntry(id, url, displayName, mimeType, size)
            while (entries.size > MAX_ENTRIES) {
                val oldest = entries.keys.iterator()
                if (!oldest.hasNext()) break
                entries.remove(oldest.next())
            }
        }
        return id
    }

    fun get(id: String): RelayEntry? = synchronized(lock) { entries[id] }
}

/**
 * The local relay for "Open with" (research.md R1, contract
 * android-platform-channel.md): a `content://<appId>.relay/<id>/<name>` URI
 * whose [openFile] streams the file to the receiving app through
 * [StorageManager.openProxyFileDescriptor], fetching bytes with Range GETs
 * and the user's credentials - which never leave this process. The provider
 * is not exported and URIs are granted per intent, so only the app the user
 * picked can read an entry (FR-005, FR-007b). It streams and seeks: [onRead]
 * gets arbitrary offsets, so large media starts without the whole file
 * (FR-007a).
 */
class RelayProvider : ContentProvider() {

    companion object {
        /** Read-ahead window of every Range GET, per the contract. */
        const val READ_AHEAD_BYTES = 1024 * 1024

        /** The manifest authority (`${applicationId}.relay`), for both sides. */
        fun authority(packageName: String?) = "$packageName.relay"
    }

    private lateinit var authority: String

    override fun onCreate(): Boolean {
        authority = authority(context?.packageName)
        return true
    }

    private fun entryOrThrow(uri: Uri): RelayEntry {
        if (uri.authority != authority) {
            throw FileNotFoundException("Not a relay URI: $uri")
        }
        val id = uri.pathSegments.firstOrNull()
        val entry = id?.let { RelayRegistry.get(it) }
            ?: throw FileNotFoundException("No relay entry for $uri")
        return entry
    }

    override fun getType(uri: Uri): String = entryOrThrow(uri).mimeType

    override fun query(
        uri: Uri,
        projection: Array<out String>?,
        selection: String?,
        selectionArgs: Array<out String>?,
        sortOrder: String?,
    ): Cursor {
        val entry = entryOrThrow(uri)
        val cursor = MatrixCursor(arrayOf(OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE))
        cursor.addRow(arrayOf<Any>(entry.displayName, entry.size))
        return cursor
    }

    override fun openFile(uri: Uri, mode: String): ParcelFileDescriptor {
        // The relay serves read-only, full stop: any write mode is refused
        // (contract android-platform-channel.md).
        if (mode != "r") {
            throw SecurityException("The relay serves read-only access (mode: $mode)")
        }
        val entry = entryOrThrow(uri)
        val storageManager = context?.getSystemService(StorageManager::class.java)
            ?: throw FileNotFoundException("No StorageManager for $uri")
        val handlerThread = HandlerThread("seraph-relay-${entry.id}").apply { start() }
        val callback = RelayCallback(entry, handlerThread)
        return storageManager.openProxyFileDescriptor(
            ParcelFileDescriptor.MODE_READ_ONLY,
            callback,
            Handler(handlerThread.looper),
        )
    }

    override fun insert(uri: Uri, values: ContentValues?): Uri? =
        throw UnsupportedOperationException("The relay is read-only")

    override fun delete(uri: Uri, selection: String?, selectionArgs: Array<out String>?): Int =
        throw UnsupportedOperationException("The relay is read-only")

    override fun update(
        uri: Uri,
        values: ContentValues?,
        selection: String?,
        selectionArgs: Array<out String>?,
    ): Int = throw UnsupportedOperationException("The relay is read-only")

    /**
     * Answers the receiving app's reads from [entry]: [onGetSize] from the
     * size the app already knows, [onRead] from a 1 MiB read-ahead window of
     * Range GETs. A 401/403 asks Dart for fresh credentials
     * ([MainActivity.requestAuthHeaders] with `force: true`) and retries once;
     * any other failure fails the read with EIO. One window per open file
     * descriptor; [onRelease] drops it.
     */
    private class RelayCallback(
        private val entry: RelayEntry,
        private val handlerThread: HandlerThread,
    ) : ProxyFileDescriptorCallback() {

        private var windowStart = -1L
        private var windowData: ByteArray? = null

        override fun onGetSize(): Long = entry.size

        override fun onRead(offset: Long, size: Int, buf: ByteArray): Int {
            val cached = windowData
            val start = windowStart
            if (cached != null && offset >= start && offset + size <= start + cached.size) {
                System.arraycopy(cached, (offset - start).toInt(), buf, 0, size)
                return size
            }
            return fetchWindow(offset, size, buf)
        }

        override fun onRelease() {
            windowData = null
            windowStart = -1L
            handlerThread.quitSafely()
        }

        /**
         * Fetches the window starting at [offset] (1 MiB, per the contract)
         * with the cached auth headers, and copies up to [size] bytes into
         * [buf]. 401/403 → fresh credentials (force) and one retry; every
         * other failure throws [ErrnoException] with EIO.
         */
        private fun fetchWindow(offset: Long, size: Int, buf: ByteArray): Int {
            var headers = MainActivity.requestAuthHeaders(force = false)
                ?: throw ErrnoException("relay", OsConstants.EIO)
            var retried = false
            while (true) {
                var conn: HttpURLConnection? = null
                try {
                    conn = (URL(entry.url).openConnection() as HttpURLConnection).apply {
                        requestMethod = "GET"
                        connectTimeout = 15_000
                        readTimeout = 60_000
                        setRequestProperty(
                            "Range",
                            "bytes=$offset-${offset + READ_AHEAD_BYTES - 1}",
                        )
                        for ((name, value) in headers) {
                            setRequestProperty(name, value)
                        }
                    }
                    val code = conn.responseCode
                    if ((code == 401 || code == 403) && !retried) {
                        retried = true
                        conn.disconnect()
                        conn = null
                        headers = MainActivity.requestAuthHeaders(force = true)
                            ?: throw ErrnoException("relay", OsConstants.EIO)
                        continue
                    }
                    if (code == 416) {
                        // The range starts at or past the end of the file:
                        // that is EOF, not a failure - answer zero bytes.
                        return 0
                    }
                    if (code !in 200..299) {
                        throw ErrnoException("relay HTTP $code", OsConstants.EIO)
                    }
                    // Read at most one window's worth even if the server
                    // ignores the Range header and answers 200 with the whole
                    // file: the stream is cut off after READ_AHEAD_BYTES.
                    val data = ByteArray(READ_AHEAD_BYTES)
                    var filled = 0
                    conn.inputStream.use { input ->
                        while (filled < READ_AHEAD_BYTES) {
                            val n = input.read(data, filled, READ_AHEAD_BYTES - filled)
                            if (n <= 0) break
                            filled += n
                        }
                    }
                    val chunk = if (filled == READ_AHEAD_BYTES) data else data.copyOf(filled)
                    // A 206 body starts at [offset] and becomes the window;
                    // a 200 (server ignoring Range) is the whole file from
                    // byte 0, so it is cached from 0 and read from [offset].
                    val from: Int
                    if (code == 206) {
                        windowStart = offset
                        windowData = chunk
                        from = 0
                    } else {
                        windowStart = 0
                        windowData = chunk
                        if (offset < 0 || offset >= chunk.size) {
                            throw ErrnoException("relay: Range ignored", OsConstants.EIO)
                        }
                        from = offset.toInt()
                    }
                    val n = min(min(size, chunk.size - from), buf.size)
                    System.arraycopy(chunk, from, buf, 0, n)
                    return n
                } catch (e: ErrnoException) {
                    throw e
                } catch (e: IOException) {
                    throw ErrnoException("relay fetch", OsConstants.EIO)
                } finally {
                    conn?.disconnect()
                }
            }
        }
    }
}