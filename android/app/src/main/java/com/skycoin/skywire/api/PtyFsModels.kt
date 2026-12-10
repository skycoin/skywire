package com.skycoin.skywire.api

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import java.io.IOException

/**
 * DTOs of the visor's pty fs routes (pkg/visor/hypervisor_handlers_ptyfs.go):
 * the saved mounts, and the documents the visor serves for each.
 */

/** One saved mount, as `pty_fs_mounts` holds it. */
@Serializable
data class PtyFsMount(
    @SerialName("pk") val pk: String,
    /** Names the mount; only its last element is shown. */
    @SerialName("dir") val dir: String,
    /** Empty means the peer's `/`. */
    @SerialName("remote_root") val remoteRoot: String = "",
    @SerialName("read_only") val readOnly: Boolean = false,
    /** Empty means auto: skynet, then dmsg. */
    @SerialName("transport") val transport: String = "",
)

/** A saved mount and whether the visor serves its root right now. */
@Serializable
data class PtyFsMountState(
    @SerialName("pk") val pk: String,
    @SerialName("dir") val dir: String,
    @SerialName("remote_root") val remoteRoot: String = "",
    @SerialName("read_only") val readOnly: Boolean = false,
    @SerialName("transport") val transport: String = "",
    @SerialName("root_id") val rootId: String = "",
    @SerialName("served") val served: Boolean = false,
)

@Serializable
data class PtyFsStatus(
    /** The visor serves its mounts as documents (an Android build). */
    @SerialName("documents") val documents: Boolean = false,
    /** What the remote visor runs to let this one mount it. */
    @SerialName("whitelist_command") val whitelistCommand: String = "",
)

@Serializable
data class PtyFsRoot(
    @SerialName("id") val id: String,
    @SerialName("document_id") val documentId: String,
    @SerialName("title") val title: String,
    @SerialName("summary") val summary: String = "",
    @SerialName("writable") val writable: Boolean = false,
)

@Serializable
data class PtyFsRoots(
    /** Changes whenever a root comes or goes. */
    @SerialName("generation") val generation: Long = 0,
    @SerialName("roots") val roots: List<PtyFsRoot> = emptyList(),
)

@Serializable
data class PtyFsDocument(
    @SerialName("id") val id: String,
    @SerialName("name") val name: String,
    @SerialName("dir") val dir: Boolean = false,
    @SerialName("size") val size: Long = 0,
    @SerialName("mod_time_ms") val modTimeMs: Long = 0,
    @SerialName("writable") val writable: Boolean = false,
)

@Serializable
internal data class PtyFsCreateRequest(
    @SerialName("parent_id") val parentId: String,
    @SerialName("name") val name: String,
    @SerialName("dir") val dir: Boolean,
)

@Serializable
internal data class PtyFsRenameRequest(
    @SerialName("id") val id: String,
    @SerialName("name") val name: String,
)

@Serializable
internal data class PtyFsIdRequest(@SerialName("id") val id: String)

@Serializable
internal data class PtyFsOpenRequest(
    @SerialName("id") val id: String,
    @SerialName("mode") val mode: String,
)

@Serializable
data class PtyFsOpenReply(
    /** The number later reads and writes name the open file by. */
    @SerialName("file") val file: Long,
    @SerialName("size") val size: Long = 0,
    @SerialName("writable") val writable: Boolean = false,
)

@Serializable
internal data class PtyFsIdReply(@SerialName("id") val id: String)

@Serializable
internal data class PtyFsSizeReply(@SerialName("size") val size: Long)

/** A pty fs route refused; [code] is the HTTP status, 404 for a missing document. */
class PtyFsException(val code: Int, message: String) : IOException(message)
