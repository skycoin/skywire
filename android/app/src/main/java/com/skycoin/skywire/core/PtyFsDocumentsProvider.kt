package com.skycoin.skywire.core

import android.content.Context
import android.database.Cursor
import android.database.MatrixCursor
import android.os.Bundle
import android.os.CancellationSignal
import android.os.Handler
import android.os.HandlerThread
import android.os.ParcelFileDescriptor
import android.os.ProxyFileDescriptorCallback
import android.os.storage.StorageManager
import android.provider.DocumentsContract
import android.provider.DocumentsContract.Document
import android.provider.DocumentsContract.Root
import android.provider.DocumentsProvider
import android.system.ErrnoException
import android.system.OsConstants
import android.util.Log
import android.webkit.MimeTypeMap
import com.skycoin.skywire.R
import com.skycoin.skywire.api.PtyFsDocument
import com.skycoin.skywire.api.PtyFsException
import com.skycoin.skywire.api.VisorApi
import java.io.FileNotFoundException

/**
 * Shows the visor's pty fs mounts in the Files app and the system document
 * picker, one root per mount.
 *
 * The visor serves the mounts (pkg/ptyfsdocuments); every call here is one
 * request to its local API. With the visor down there are no roots. Open
 * files are proxy descriptors whose reads and writes go to the visor in
 * blocks, see [PtyFsProxyFile].
 */
class PtyFsDocumentsProvider : DocumentsProvider() {

    // ContentProvider.requireContext() is API 30; minSdk is 26.
    private val ctx: Context get() = checkNotNull(context) { "provider not attached" }
    private val api by lazy { VisorApi.get(ctx) }
    private val authority by lazy { authority(ctx) }
    private val listings = PtyFsListings()

    override fun onCreate(): Boolean = true

    override fun queryRoots(projection: Array<out String>?): Cursor {
        val cursor = MatrixCursor(projection ?: ROOT_COLUMNS)
        val roots = runCatching {
            api.ptyFsRoots().roots
        }.getOrElse {
            Log.w(TAG, "roots: $it")
            emptyList()
        }
        for (root in roots) {
            var flags = Root.FLAG_SUPPORTS_IS_CHILD
            if (root.writable) flags = flags or Root.FLAG_SUPPORTS_CREATE
            cursor.newRow()
                .add(Root.COLUMN_ROOT_ID, root.id)
                .add(Root.COLUMN_DOCUMENT_ID, root.documentId)
                .add(Root.COLUMN_TITLE, root.title)
                .add(Root.COLUMN_SUMMARY, root.summary)
                .add(Root.COLUMN_FLAGS, flags)
                .add(Root.COLUMN_ICON, R.mipmap.ic_launcher)
        }
        cursor.setNotificationUri(ctx.contentResolver, DocumentsContract.buildRootsUri(authority))
        return cursor
    }

    // The roots claim neither recents nor search, but Files may still ask.
    // An empty answer at once keeps its Recent view from waiting on a peer.
    override fun queryRecentDocuments(rootId: String, projection: Array<out String>?): Cursor =
        MatrixCursor(projection ?: DOCUMENT_COLUMNS)

    override fun querySearchDocuments(rootId: String, query: String, projection: Array<out String>?): Cursor =
        MatrixCursor(projection ?: DOCUMENT_COLUMNS)

    override fun queryDocument(documentId: String, projection: Array<out String>?): Cursor {
        val cursor = MatrixCursor(projection ?: DOCUMENT_COLUMNS)
        documentRow(cursor, call { api.ptyFsDocument(documentId) })
        return cursor
    }

    override fun queryChildDocuments(
        parentDocumentId: String,
        projection: Array<out String>?,
        sortOrder: String?,
    ): Cursor {
        val cursor = MatrixCursor(projection ?: DOCUMENT_COLUMNS)
        val listing = listings.start(parentDocumentId) { listingRun(parentDocumentId, it) }
        when (val result = listing.await(LISTING_WAIT_MS)) {
            null -> {
                // Files shows a spinner and asks again when the listing is told changed.
                cursor.extras = Bundle().apply { putBoolean(DocumentsContract.EXTRA_LOADING, true) }
            }
            else -> {
                listings.taken(parentDocumentId, listing)
                result.onSuccess { docs -> docs.forEach { documentRow(cursor, it) } }
                    .onFailure { e ->
                        // An unreachable peer or a refused whitelist: Files shows this
                        // text in place of the listing, which says more than an empty one.
                        cursor.extras = Bundle().apply { putString(DocumentsContract.EXTRA_ERROR, e.message) }
                    }
            }
        }
        cursor.setNotificationUri(
            ctx.contentResolver,
            DocumentsContract.buildChildDocumentsUri(authority, parentDocumentId),
        )
        return cursor
    }

    /**
     * Lists [parentId] off the binder thread. The visor answers "still
     * loading" for a folder that takes it over 15 s, and keeps listing, so
     * this asks again until the listing comes or [LISTING_MAX_MS] passes.
     */
    private fun listingRun(parentId: String, listing: PtyFsListing) {
        val result = runCatching { listingFetch(parentId, listing) }
        if (listing.finish(result)) childrenChanged(parentId)
    }

    private fun listingFetch(parentId: String, listing: PtyFsListing): List<PtyFsDocument> {
        val deadline = System.nanoTime() + LISTING_MAX_MS * 1_000_000
        while (true) {
            api.ptyFsChildren(parentId)?.let { return it }
            if (System.nanoTime() > deadline) {
                throw java.io.IOException("the peer did not finish listing this folder in ${LISTING_MAX_MS / 1000} s")
            }
            Thread.sleep(LISTING_POLL_MS)
        }
    }

    override fun openDocument(
        documentId: String,
        mode: String,
        signal: CancellationSignal?,
    ): ParcelFileDescriptor {
        val opened = call { api.ptyFsOpen(documentId, mode, signal) }
        val thread = HandlerThread("ptyfs-file-${opened.file}").apply { start() }
        val storage = ctx.getSystemService(StorageManager::class.java)
        return try {
            storage.openProxyFileDescriptor(
                ParcelFileDescriptor.parseMode(mode),
                PtyFsProxyFile(api, opened.file, opened.size, thread),
                Handler(thread.looper),
            )
        } catch (e: Exception) {
            thread.quitSafely()
            runCatching { api.ptyFsClose(opened.file) }
            throw FileNotFoundException("$documentId: ${e.message}")
        }
    }

    override fun createDocument(parentDocumentId: String, mimeType: String, displayName: String): String {
        val dir = mimeType == Document.MIME_TYPE_DIR
        val name = if (dir) displayName else nameWithExtension(displayName, mimeType)
        // Files asks for "a.txt" again when one exists; the next free
        // "a (1).txt" is what the platform's own providers answer.
        for (n in 0 until CREATE_ATTEMPTS) {
            val tryName = if (n == 0) name else numberedName(name, n)
            try {
                val id = call { api.ptyFsCreate(parentDocumentId, tryName, dir) }
                childrenChanged(parentDocumentId)
                return id
            } catch (e: FileNotFoundException) {
                if (e.cause !is PtyFsException || (e.cause as PtyFsException).code != HTTP_CONFLICT) throw e
            }
        }
        throw FileNotFoundException("$displayName: no free name in $parentDocumentId")
    }

    override fun deleteDocument(documentId: String) {
        call { api.ptyFsDelete(documentId) }
        revokeDocumentPermission(documentId)
        childrenChanged(parentOf(documentId))
    }

    override fun renameDocument(documentId: String, displayName: String): String {
        val id = call { api.ptyFsRename(documentId, displayName) }
        revokeDocumentPermission(documentId)
        childrenChanged(parentOf(documentId))
        return id
    }

    override fun isChildDocument(parentDocumentId: String, documentId: String): Boolean =
        runCatching { api.ptyFsChild(parentDocumentId, documentId) }.getOrDefault(false)

    private fun documentRow(cursor: MatrixCursor, doc: PtyFsDocument) {
        val top = doc.id.indexOf('/') == doc.id.length - 1
        var flags = 0
        if (doc.writable) {
            flags = if (doc.dir) Document.FLAG_DIR_SUPPORTS_CREATE else Document.FLAG_SUPPORTS_WRITE
            // The root's own directory is the mount; remove the mount instead.
            if (!top) flags = flags or Document.FLAG_SUPPORTS_DELETE or Document.FLAG_SUPPORTS_RENAME
        }
        cursor.newRow()
            .add(Document.COLUMN_DOCUMENT_ID, doc.id)
            .add(Document.COLUMN_DISPLAY_NAME, doc.name)
            .add(Document.COLUMN_MIME_TYPE, if (doc.dir) Document.MIME_TYPE_DIR else mimeOf(doc.name))
            .add(Document.COLUMN_SIZE, if (doc.dir) null else doc.size)
            .add(Document.COLUMN_LAST_MODIFIED, doc.modTimeMs.takeIf { it > 0 })
            .add(Document.COLUMN_FLAGS, flags)
    }

    private fun childrenChanged(parentId: String) {
        ctx.contentResolver.notifyChange(
            DocumentsContract.buildChildDocumentsUri(authority, parentId),
            null,
        )
    }

    /** Runs an API call, turning its failure into what the framework expects. */
    private fun <T> call(block: () -> T): T = try {
        block()
    } catch (e: PtyFsException) {
        throw FileNotFoundException(e.message).apply { initCause(e) }
    } catch (e: java.io.IOException) {
        throw FileNotFoundException("visor: ${e.message}").apply { initCause(e) }
    }

    companion object {
        private const val TAG = "PtyFsDocuments"
        private const val CREATE_ATTEMPTS = 32
        private const val HTTP_CONFLICT = 409

        // Under the Files app's 20 s provider timeout, with room for a slow phone.
        private const val LISTING_WAIT_MS = 5_000L
        private const val LISTING_POLL_MS = 1_000L
        private const val LISTING_MAX_MS = 3 * 60_000L

        private val ROOT_COLUMNS = arrayOf(
            Root.COLUMN_ROOT_ID, Root.COLUMN_DOCUMENT_ID, Root.COLUMN_TITLE,
            Root.COLUMN_SUMMARY, Root.COLUMN_FLAGS, Root.COLUMN_ICON,
        )
        private val DOCUMENT_COLUMNS = arrayOf(
            Document.COLUMN_DOCUMENT_ID, Document.COLUMN_DISPLAY_NAME, Document.COLUMN_MIME_TYPE,
            Document.COLUMN_SIZE, Document.COLUMN_LAST_MODIFIED, Document.COLUMN_FLAGS,
        )

        /** The provider's authority, as the manifest declares it. */
        fun authority(context: Context): String = "${context.packageName}.documents"

        /** Tell Files the list of roots may have changed. */
        fun rootsChanged(context: Context) {
            context.contentResolver.notifyChange(DocumentsContract.buildRootsUri(authority(context)), null)
        }

        /** "root/a/b" → "root/a"; a top-level entry's parent is the root's "root/". */
        internal fun parentOf(id: String): String {
            val parent = id.trimEnd('/').substringBeforeLast('/', "")
            return if ('/' in parent) parent else "$parent/"
        }

        internal fun mimeOf(name: String): String {
            val ext = name.substringAfterLast('.', "").lowercase()
            return MimeTypeMap.getSingleton().getMimeTypeFromExtension(ext) ?: "application/octet-stream"
        }

        internal fun nameWithExtension(name: String, mimeType: String): String {
            val ext = MimeTypeMap.getSingleton().getExtensionFromMimeType(mimeType) ?: return name
            return if (name.endsWith(".$ext", ignoreCase = true)) name else "$name.$ext"
        }

        /** "a.txt", 2 → "a (2).txt". */
        internal fun numberedName(name: String, n: Int): String {
            val dot = name.lastIndexOf('.')
            return if (dot <= 0) "$name ($n)" else "${name.substring(0, dot)} ($n)${name.substring(dot)}"
        }
    }
}

/**
 * One open document, as a proxy descriptor. The system calls these on
 * [thread], one at a time.
 *
 * The visor answers each call over loopback but reaches the peer over the
 * mesh, so a read fetches a whole [BLOCK] ahead and writes are gathered into
 * a block before they are sent. Size is tracked here from the open and the
 * writes, which is what the descriptor reports.
 */
internal class PtyFsProxyFile(
    private val api: VisorApi,
    private val file: Long,
    private var size: Long,
    private val thread: HandlerThread,
) : ProxyFileDescriptorCallback() {

    private var readOffset = 0L
    private var readData = ByteArray(0)

    /** [readData] stopped at the end of the file. */
    private var readEnd = false

    private val writeData = ByteArray(BLOCK)
    private var writeOffset = 0L
    private var writeLength = 0

    override fun onGetSize(): Long = size

    override fun onRead(offset: Long, length: Int, data: ByteArray): Int {
        flush("onRead")
        val end = readOffset + readData.size
        val held = offset >= readOffset && offset <= end && (offset + length <= end || readEnd)
        if (!held) {
            val want = maxOf(length, BLOCK)
            readData = errno("onRead") { api.ptyFsRead(file, offset, want) }
            readOffset = offset
            readEnd = readData.size < want
        }
        val start = (offset - readOffset).toInt()
        val n = minOf(length, readData.size - start).coerceAtLeast(0)
        System.arraycopy(readData, start, data, 0, n)
        return n
    }

    override fun onWrite(offset: Long, length: Int, data: ByteArray): Int {
        readData = ByteArray(0)
        readEnd = false
        val contiguous = writeLength > 0 && offset == writeOffset + writeLength
        if (!contiguous || writeLength + length > BLOCK) flush("onWrite")
        if (length > BLOCK) {
            errno("onWrite") { api.ptyFsWrite(file, offset, data, length) }
        } else {
            if (writeLength == 0) writeOffset = offset
            System.arraycopy(data, 0, writeData, writeLength, length)
            writeLength += length
        }
        size = maxOf(size, offset + length)
        return length
    }

    override fun onFsync() {
        flush("onFsync")
        errno("onFsync") { api.ptyFsSync(file) }
    }

    override fun onRelease() {
        try {
            flush("onRelease")
        } catch (e: ErrnoException) {
            Log.w(TAG, "file $file: last write lost: $e")
        }
        runCatching { api.ptyFsClose(file) }.onFailure { Log.w(TAG, "file $file: close: $it") }
        thread.quitSafely()
    }

    private fun flush(op: String) {
        if (writeLength == 0) return
        val n = writeLength
        writeLength = 0
        errno(op) { api.ptyFsWrite(file, writeOffset, writeData, n) }
    }

    private fun <T> errno(op: String, block: () -> T): T = try {
        block()
    } catch (e: PtyFsException) {
        Log.w(TAG, "file $file: $op: ${e.message}")
        throw ErrnoException(
            op,
            when (e.code) {
                404 -> OsConstants.ENOENT
                403 -> OsConstants.EACCES
                else -> OsConstants.EIO
            },
        )
    } catch (e: Exception) {
        Log.w(TAG, "file $file: $op: $e")
        throw ErrnoException(op, OsConstants.EIO)
    }

    private companion object {
        const val TAG = "PtyFsDocuments"

        // One request. Over dmsg on the emulator 1 MiB reads stalled past the call
        // timeout; 128 KiB, the size FUSE reads in, streamed.
        const val BLOCK = 128 * 1024
    }
}
