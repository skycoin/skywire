package com.skycoin.skywire.api

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

/**
 * DTOs of the visor's pty whitelist route
 * (pkg/visor/hypervisor_handlers_ptywhitelist.go), the list
 * `skywire cli pty whitelist ls` shows.
 */

/** One key allowed to use this visor's pty, sftp and remote files. */
@Serializable
data class PtyWhitelistEntry(
    @SerialName("pk") val pk: String,
    /** "whitelist", "hypervisor", "visor" or "transitive". */
    @SerialName("sources") val sources: List<String> = emptyList(),
    /** Allowed by the hypervisor config or the visor's own key, so it cannot be removed here. */
    @SerialName("implicit") val implicit: Boolean = false,
)

@Serializable
data class PtyWhitelist(
    @SerialName("entries") val entries: List<PtyWhitelistEntry> = emptyList(),
    /** pty.whitelist as configured. */
    @SerialName("whitelist") val whitelist: List<String>? = null,
)

@Serializable
internal data class PtyWhitelistEditRequest(
    @SerialName("op") val op: String,
    @SerialName("pks") val pks: List<String>,
)
