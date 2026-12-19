package com.skycoin.skywire.wallet

import android.content.Context
import androidx.datastore.preferences.core.MutablePreferences
import androidx.datastore.preferences.core.Preferences
import androidx.datastore.preferences.core.edit
import androidx.datastore.preferences.core.stringPreferencesKey
import com.skycoin.skywire.R
import com.skycoin.wallet.AddressBook
import com.skycoin.wallet.Derivation
import com.skycoin.wallet.ExtendedPublicKeys
import com.skycoin.wallet.FeeLevel
import com.skycoin.wallet.KeySource
import com.skycoin.wallet.NodeInfo
import com.skycoin.wallet.NodeProblem
import com.skycoin.wallet.Recipient
import com.skycoin.wallet.SignedTx
import com.skycoin.wallet.TxPlan
import com.skycoin.wallet.UtxoRecord
import com.skycoin.wallet.WalletCore
import com.skycoin.wallet.btc.BtcWalletCore
import com.skycoin.wallet.eth.EthCrypto
import com.skycoin.wallet.eth.EthWalletCore
import com.skycoin.wallet.skycoin.ChainInfo
import com.skycoin.wallet.skycoin.PeerInfo
import com.skycoin.wallet.skycoin.PendingInfo
import com.skycoin.wallet.skycoin.SkyFiberWalletCore
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.withContext
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.builtins.MapSerializer
import kotlinx.serialization.builtins.serializer
import kotlinx.serialization.json.Json
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull
import okhttp3.OkHttpClient
import java.io.File
import java.io.IOException
import java.math.BigDecimal
import java.util.UUID
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.TimeUnit

/**
 * Everything the wallet screens need, behind one door: the coin list, the
 * wallets and their sealed seeds, cached chain views, and the send path.
 * Network work delegates to [WalletCore] implementations; nothing above this
 * class ever touches key material or node URLs.
 */
class WalletRepository private constructor(private val context: Context) {

    private val seeds = WalletSeedStore(context)
    private val json = Json { ignoreUnknownKeys = true }

    /** Wallet id → when a failed address scan may be tried again. See discoverAddresses. */
    private val scanRetryAfter = ConcurrentHashMap<String, Long>()

    /** Wallet id → when it last looked past its addresses for used ones. */
    private val discoveredAt = ConcurrentHashMap<String, Long>()

    // connect and read bound the ways a call can STALL; nothing bounds how
    // long a call that is making progress may take, because nothing bounds
    // how big the answer is. A Skycoin node's /api/v1/transactions has no
    // pagination — it returns every transaction every address has ever been
    // in — and one ordinary address measured 8.5 MB, another 19 MB and still
    // arriving. The old 30-second callTimeout cut those off mid-download on
    // any link that was not fast, which is why a wallet with real history
    // would not sync at all on a throttled connection while a fresh one-
    // address wallet synced instantly: the difference was payload size, not
    // the network being up.
    //
    // readTimeout is the real guard and is an IDLE timeout — it fires when
    // 20 seconds pass with no bytes at all, so a slow but progressing
    // download survives and a dead socket still fails. callTimeout stays
    // only as a backstop against a server dripping bytes forever, at a value
    // that can actually accommodate the payload. Same shape as the fix for
    // skychat's large file transfers: an idle deadline does the work, the
    // absolute one is a last resort.
    private val client = OkHttpClient.Builder()
        .proxySelector(WalletMesh.proxySelector)
        .connectTimeout(10, TimeUnit.SECONDS)
        .readTimeout(20, TimeUnit.SECONDS)
        .callTimeout(BULK_CALL_BACKSTOP_MINUTES, TimeUnit.MINUTES)
        .build()

    // --- coins ---

    /**
     * Every coin, as it is actually reached — the user's own node address
     * applied on top of the shipped one where they have set it.
     *
     * Applied here rather than at each call site so there is one answer to
     * "which node is this coin on": [coreFor] builds its client from what
     * comes out of here, and the screen that shows the address reads the same
     * value the network calls use.
     */
    fun coins(): Flow<List<CoinSpec>> = seeds.store.data.map { prefs ->
        val nodes = nodeListsOf(prefs, KEY_NODE_URLS)
        val indexers = urlsOf(prefs, KEY_INDEXER_URLS)
        shippedCoins(prefs).map { it.withNodeOverride(nodes, indexers) }
    }

    /** Each coin before any override, by id — what "use the default" restores. */
    fun defaultCoins(): Flow<Map<String, CoinSpec>> = seeds.store.data.map { prefs ->
        shippedCoins(prefs).associateBy { it.id }
    }

    /** The user's node addresses, by coin id, in their priority order. */
    fun nodeUrls(): Flow<Map<String, List<String>>> =
        seeds.store.data.map { nodeListsOf(it, KEY_NODE_URLS) }

    /** A stored list: newline-joined, so a value from the single-node era is a
     *  list of one and no migration is owed. */
    private fun nodeListsOf(prefs: Preferences, key: Preferences.Key<String>): Map<String, List<String>> =
        prefs[key]?.let {
            runCatching {
                json.decodeFromString(MapSerializer(String.serializer(), String.serializer()), it)
            }.getOrNull()
        }?.mapValues { (_, joined) ->
            joined.split('\n').map(String::trim).filter(String::isNotEmpty)
        } ?: emptyMap()

    private fun urlsOf(prefs: Preferences, key: Preferences.Key<String>): Map<String, String> =
        prefs[key]?.let {
            runCatching {
                json.decodeFromString(MapSerializer(String.serializer(), String.serializer()), it)
            }.getOrNull()
        } ?: emptyMap()

    private fun shippedCoins(prefs: Preferences): List<CoinSpec> {
        // One stored list for everything user-added; the key predates
        // tokens and is not worth a migration to rename.
        val user = prefs[KEY_FIBER_COINS]?.let {
            runCatching { json.decodeFromString(ListSerializer(CoinSpec.serializer()), it) }.getOrNull()
        } ?: emptyList()
        // SKY first, user Fibercoins in the order added, then the other
        // built-ins, then user tokens in the order added.
        return listOf(CoinSpec.SKY) +
            user.filter { it.kind == CoinKind.SKY_FIBER } +
            listOf(CoinSpec.BTC, CoinSpec.ETH, CoinSpec.USDT) +
            user.filter { it.kind == CoinKind.ERC20 }
    }

    /**
     * Point a coin at a different node, or hand it back to the shipped one
     * with a blank [url]. [indexerUrl] does the same for the Ethereum family's
     * history indexer; null leaves it as it is.
     *
     * This is the way out of a node that cannot be reached from where the
     * user is — a blocked host, a throttled one, or simply a preference for
     * their own. It is also the only way to correct the address of a coin
     * they added themselves, which until now was fixed at the moment it was
     * created.
     *
     * Any address scan waiting on a back-off is released: the whole point of
     * changing the node is that the old one was not answering, and making
     * someone wait out a timer set against it would be answering the wrong
     * question.
     */
    /**
     * Set a coin's node addresses, in priority order — the first is asked
     * first. An empty list hands the coin back to its shipped address.
     * [indexerUrl] does the same for the Ethereum family's history indexer;
     * null leaves it as it is.
     *
     * Any address scan waiting on a back-off is released: the whole point of
     * changing the node is that the old one was not answering, and making
     * someone wait out a timer set against it would be answering the wrong
     * question.
     */
    suspend fun setNodeUrls(coinId: String, urls: List<String>, indexerUrl: String? = null) {
        val cleaned = urls.map(::checkedUrl)
        val indexer = indexerUrl?.let(::checkedUrl)
        seeds.store.edit { prefs ->
            // The shipped address is stored as nothing, so a later release that
            // ships another one is not held to this one.
            val shipped = shippedCoins(prefs).firstOrNull { it.id == coinId }
            putNodeList(
                prefs,
                KEY_NODE_URLS,
                coinId,
                cleaned.filterNot { it == shipped?.nodeUrl || it.isEmpty() },
            )
            if (indexer != null) {
                putUrl(prefs, KEY_INDEXER_URLS, coinId, indexer.takeUnless { it == shipped?.indexerUrl }.orEmpty())
            }
        }
        wallets().first().filter { it.coinId == coinId }.forEach { scanRetryAfter.remove(it.id) }
    }

    /** [url] trimmed for storage; blank stays blank, which means the shipped one. */
    private fun checkedUrl(url: String): String {
        val trimmed = WalletMesh.normalize(url).removeSuffix("/")
        require(trimmed.isEmpty() || trimmed.toHttpUrlOrNull() != null) {
            context.getString(R.string.wallet_add_coin_node_invalid)
        }
        return trimmed
    }

    private fun putUrl(prefs: MutablePreferences, key: Preferences.Key<String>, coinId: String, url: String) {
        val next = urlsOf(prefs, key).toMutableMap()
        if (url.isEmpty()) next.remove(coinId) else next[coinId] = url
        prefs[key] = json.encodeToString(MapSerializer(String.serializer(), String.serializer()), next)
    }

    /** Stores a coin's ordered list, newline-joined inside the same map. */
    private fun putNodeList(prefs: MutablePreferences, key: Preferences.Key<String>, coinId: String, urls: List<String>) {
        val next = nodeListsOf(prefs, key).toMutableMap()
        if (urls.isEmpty()) next.remove(coinId) else next[coinId] = urls
        if (next.isEmpty()) {
            prefs.remove(key)
        } else {
            prefs[key] = json.encodeToString(
                MapSerializer(String.serializer(), String.serializer()),
                next.mapValues { (_, v) -> v.joinToString("\n") },
            )
        }
    }

    suspend fun coin(coinId: String): CoinSpec? = coins().first().firstOrNull { it.id == coinId }

    /**
     * Adds a fiber coin once its node has answered, as skycoin-web does. A
     * blank name or ticker is taken from what the node says about its coin,
     * and so is the block explorer the coin's transactions link to.
     */
    suspend fun addFiberCoin(name: String, ticker: String, nodeUrl: String, icon: String? = null): CoinSpec {
        val url = WalletMesh.normalize(nodeUrl).removeSuffix("/")
        require(url.toHttpUrlOrNull() != null) {
            context.getString(R.string.wallet_add_coin_node_invalid)
        }
        val info = try {
            checkNode(CoinSpec("", "", "", CoinKind.SKY_FIBER, url), url)
        } catch (e: IOException) {
            throw IOException(context.getString(R.string.wallet_node_unreachable), e)
        }
        val coinName = name.trim().ifEmpty { info.coinName.orEmpty() }
        val coinTicker = ticker.trim().ifEmpty { info.ticker.orEmpty() }.uppercase()
        require(coinName.isNotEmpty()) { context.getString(R.string.wallet_add_coin_name_required) }
        require(coinTicker.isNotEmpty()) { context.getString(R.string.wallet_add_coin_ticker_required) }
        val spec = CoinSpec(
            id = "fiber-${UUID.randomUUID().toString().take(8)}",
            name = coinName,
            ticker = coinTicker,
            kind = CoinKind.SKY_FIBER,
            nodeUrl = url,
            // The Skycoin explorer's transaction page; fiber coins run the same explorer.
            explorerTxUrl = info.explorerUrl?.let { "$it/app/transaction/%s" },
            icon = icon,
        )
        storeUserCoin(spec)
        return spec
    }

    /**
     * Add an ERC-20 token on Ethereum mainnet: same chain plumbing as USDT,
     * different contract and decimals. The contract must be checksum-valid;
     * decimals must match the contract's own or amounts will be off by
     * powers of ten.
     */
    suspend fun addErc20Token(name: String, ticker: String, contract: String, decimals: Int, icon: String? = null): CoinSpec {
        require(EthCrypto.isValidAddress(contract.trim())) {
            context.getString(R.string.wallet_add_token_contract_invalid)
        }
        require(decimals in 0..36) { context.getString(R.string.wallet_add_token_decimals_range) }
        val spec = CoinSpec(
            id = "erc20-${UUID.randomUUID().toString().take(8)}",
            name = name.trim(),
            ticker = ticker.trim().uppercase(),
            kind = CoinKind.ERC20,
            nodeUrl = CoinSpec.ETH_NODE,
            explorerTxUrl = "${CoinSpec.ETH_INDEXER}/tx/%s",
            contract = contract.trim(),
            tokenDecimals = decimals,
            indexerUrl = CoinSpec.ETH_INDEXER,
            icon = icon,
        )
        storeUserCoin(spec)
        // The account this token lives in may already be set up under ETH or
        // another token; if so it arrives holding it, rather than asking for
        // a phrase the user has already given.
        adoptEthFamilyWallets(spec)
        return spec
    }

    /**
     * Drop a user-added coin from the list, returning the spec that went so a
     * caller can name it and clear up its icon file — icon storage belongs to
     * the UI layer that put the file there.
     *
     * Refuses while any wallet still holds the coin, rather than cascading
     * into [removeWallet]. That is not caution for its own sake: removeWallet
     * erases a sealed seed that exists nowhere else, and a phrase written down
     * nowhere else is gone with it. Tidying a list is not a moment where a
     * user is braced for that, so the two stay separate acts — delete the
     * wallets, having read what deleting a wallet means, and then the coin.
     *
     * Built-ins are not removable. They are the wallet's floor: SKY is what
     * the selection falls back TO, and the other three have no add path to
     * restore them from.
     */
    suspend fun removeUserCoin(coinId: String): CoinSpec? {
        val spec = coin(coinId) ?: return null
        require(!spec.builtIn) { context.getString(R.string.wallet_coin_remove_builtin, spec.name) }
        val held = wallets().first().count { it.coinId == coinId }
        require(held == 0) {
            context.resources.getQuantityString(
                R.plurals.wallet_coin_remove_blocked_count, held, held,
            )
        }
        seeds.store.edit { prefs ->
            val current = prefs[KEY_FIBER_COINS]?.let {
                runCatching { json.decodeFromString(ListSerializer(CoinSpec.serializer()), it) }.getOrNull()
            } ?: emptyList()
            prefs[KEY_FIBER_COINS] = json.encodeToString(
                ListSerializer(CoinSpec.serializer()), current.filter { it.id != coinId },
            )
            // The active-wallet pointer for a coin with no wallets is already
            // meaningless, but leaving it would resurrect a stale id if a coin
            // with the same generated id ever came back.
            prefs.remove(stringPreferencesKey("active_$coinId"))
            // Selection has to move or the wallet tab opens on a coin that is
            // no longer in its own list.
            if (prefs[KEY_SELECTED_COIN] == coinId) prefs[KEY_SELECTED_COIN] = CoinSpec.SKY.id
        }
        return spec
    }

    private suspend fun storeUserCoin(spec: CoinSpec) {
        seeds.store.edit { prefs ->
            val current = prefs[KEY_FIBER_COINS]?.let {
                runCatching { json.decodeFromString(ListSerializer(CoinSpec.serializer()), it) }.getOrNull()
            } ?: emptyList()
            prefs[KEY_FIBER_COINS] = json.encodeToString(
                ListSerializer(CoinSpec.serializer()), current + spec,
            )
        }
    }

    /**
     * Asks [url] about itself as a node for [coin], alone, with none of the
     * coin's other nodes behind it. A node the wallet must not use is refused
     * with the reason, an unreachable one with IOException.
     */
    suspend fun checkNode(coin: CoinSpec, url: String): NodeInfo = withContext(Dispatchers.IO) {
        val info = coreFor(coin.copy(nodeUrl = WalletMesh.normalize(url).removeSuffix("/"), nodeUrls = emptyList())).nodeInfo()
        when (info.problem) {
            NodeProblem.TOO_OLD -> throw IllegalArgumentException(context.getString(R.string.wallet_node_too_old))
            NodeProblem.WRONG_CHAIN -> throw IllegalArgumentException(context.getString(R.string.wallet_node_wrong_chain))
            null -> info
        }
    }

    private fun fiber(coin: CoinSpec): SkyFiberWalletCore =
        coreFor(coin) as? SkyFiberWalletCore ?: error("node details are for fiber coins")

    suspend fun chainInfo(coin: CoinSpec): ChainInfo = withContext(Dispatchers.IO) { fiber(coin).chainInfo() }

    suspend fun peers(coin: CoinSpec): List<PeerInfo> = withContext(Dispatchers.IO) { fiber(coin).peers() }

    suspend fun pending(walletId: String): List<PendingInfo> = withContext(Dispatchers.IO) {
        val meta = wallet(walletId) ?: error("unknown wallet")
        val spec = coin(meta.coinId) ?: error("unknown coin")
        fiber(spec).pending(AddressBook(meta.receiveAddresses, meta.changeAddresses))
    }

    suspend fun deletePending(coin: CoinSpec, txid: String) = withContext(Dispatchers.IO) { fiber(coin).deletePending(txid) }

    /** What the coin's node, through its usual list, says about itself now. */
    suspend fun nodeStatus(coin: CoinSpec): NodeInfo = withContext(Dispatchers.IO) { coreFor(coin).nodeInfo() }

    fun coreFor(spec: CoinSpec): WalletCore {
        // More than one address to ask: the client walks them in the stored
        // order, which is what the screen means by priority.
        val nodes = spec.tryNodes
        val http = if (nodes.size > 1) {
            client.newBuilder().addInterceptor(NodeFailover(nodes)).build()
        } else {
            client
        }
        return when (spec.kind) {
            CoinKind.SKY_FIBER -> SkyFiberWalletCore(spec.nodeUrl, http)
            CoinKind.BTC -> BtcWalletCore(spec.nodeUrl, http)
            CoinKind.ETH -> EthWalletCore(spec.nodeUrl, spec.indexerUrl, http)
            CoinKind.ERC20 -> EthWalletCore(
                spec.nodeUrl,
                spec.indexerUrl,
                http,
                EthWalletCore.Erc20Token(
                    contract = spec.contract ?: error("token ${spec.id} has no contract address"),
                    decimals = spec.tokenDecimals ?: CoinSpec.DEFAULT_TOKEN_DECIMALS,
                ),
            )
        }
    }

    // --- selection ---

    fun selectedCoinId(): Flow<String> =
        seeds.store.data.map { it[KEY_SELECTED_COIN] ?: CoinSpec.SKY.id }

    suspend fun setSelectedCoin(coinId: String) {
        seeds.store.edit { it[KEY_SELECTED_COIN] = coinId }
    }

    fun activeWalletId(coinId: String): Flow<String?> =
        seeds.store.data.map { it[stringPreferencesKey("active_$coinId")] }

    suspend fun setActiveWallet(coinId: String, walletId: String) {
        seeds.store.edit { it[stringPreferencesKey("active_$coinId")] = walletId }
    }

    // --- wallets ---

    fun wallets(): Flow<List<WalletMeta>> = seeds.store.data.map { prefs ->
        prefs[KEY_WALLETS]?.let {
            runCatching { json.decodeFromString(ListSerializer(WalletMeta.serializer()), it) }.getOrNull()
        } ?: emptyList()
    }

    suspend fun wallet(id: String): WalletMeta? = wallets().first().firstOrNull { it.id == id }

    private suspend fun putWallets(all: List<WalletMeta>) {
        seeds.store.edit {
            it[KEY_WALLETS] = json.encodeToString(ListSerializer(WalletMeta.serializer()), all)
        }
    }

    /**
     * Create (fresh phrase, already quiz-verified) or restore. Restores probe
     * the network for used addresses; a dead node degrades to one address
     * rather than failing the restore — but now says so, in
     * [WalletMeta.addressScanAtMs], so the probe is retried until it lands
     * instead of leaving the wallet permanently short of its own addresses.
     */
    suspend fun addWallet(
        spec: CoinSpec,
        name: String,
        mnemonic: String,
        restored: Boolean,
        legacy: Boolean = false,
        derivation: Derivation = Derivation.STANDARD,
        passphrase: String = "",
        exact: Boolean = false,
        allowDuplicate: Boolean = false,
    ): WalletMeta =
        withContext(Dispatchers.IO) {
            val core = coreFor(spec)
            // A non-standard seed is its exact text: case and spacing are part of what is hashed.
            val seed = if (exact) mnemonic else normalizeSeed(mnemonic)
            val anyText = exact && seed.isNotEmpty() && derivation == Derivation.STANDARD && core.takesAnySeed()
            require(core.validateSeed(seed) || (legacy && core.acceptsLegacySeed(seed)) || anyText) {
                context.getString(R.string.wallet_seed_invalid)
            }

            // The same phrase under two different coins signs the same
            // addresses on two chains, and a node lying for one coin can
            // then show the other's outputs. Reusing a phrase in the app is
            // therefore a confirmed choice, not an accident (security
            // review of mobile 0.0.16, L3). Same-coin restores are handled
            // below by adopting the existing wallet instead.
            if (!allowDuplicate) {
                duplicatePhraseWallet(seed, spec)?.let { throw DuplicateSeedException(it) }
            }

            // null means the question could not be put, which is different
            // from "the answer is one address" — a fresh phrase genuinely has
            // one and is settled, a restore that could not reach the node is
            // not.
            // The classic fiber wallet hashes the phrase itself; a passphrase has no part in it.
            val pass = passphrase.takeUnless { spec.kind == CoinKind.SKY_FIBER && derivation == Derivation.STANDARD }.orEmpty()
            val keys = KeySource(seed, pass, derivation)
            val scan = if (restored) {
                runCatching { core.scanUsed(keys) }.getOrNull()
            } else {
                1 to 0
            }
            val (receiveCount, changeCount) = scan ?: (1 to 0)
            val scannedAt = if (scan != null) System.currentTimeMillis() else 0
            val book = core.deriveAddresses(keys, receiveCount, changeCount)

            // This coin may already hold this exact account — most likely
            // because mirroring put it there, and the user restored the phrase
            // under the sibling anyway out of habit, which is the very habit
            // this is meant to retire. Two entries for one address would show
            // the same balance twice and let the same coins be spent from
            // either, so the existing one is adopted instead of duplicated.
            val head = book.receive.firstOrNull()
            val already = wallets().first().firstOrNull {
                it.coinId == spec.id && head != null && it.receiveAddresses.firstOrNull() == head &&
                    it.derivation == derivation
            }
            if (already != null) {
                // A restore that scanned further than the mirror knew about is
                // the one thing worth carrying over.
                val longer = book.receive.size > already.receiveAddresses.size
                val settles = scannedAt > 0 && already.addressScanPending
                val grown = if (longer || settles) {
                    already.copy(
                        receiveAddresses = if (longer) book.receive else already.receiveAddresses,
                        changeAddresses = if (longer) book.change else already.changeAddresses,
                        addressScanAtMs = maxOf(already.addressScanAtMs, scannedAt),
                    ).also { putWallets(wallets().first().map { w -> if (w.id == it.id) it else w }) }
                } else {
                    already
                }
                setActiveWallet(spec.id, grown.id)
                return@withContext grown
            }

            val meta = WalletMeta(
                id = "w-${UUID.randomUUID().toString().take(12)}",
                coinId = spec.id,
                name = name.trim().ifEmpty { spec.ticker },
                createdAtMs = System.currentTimeMillis(),
                receiveAddresses = book.receive,
                changeAddresses = book.change,
                addressScanAtMs = scannedAt,
                derivation = derivation,
            )
            seeds.putSeed(meta.id, seed)
            seeds.putPassphrase(meta.id, pass)
            putWallets(wallets().first() + meta)
            setActiveWallet(spec.id, meta.id)
            if (spec.isEthFamily) mirrorIntoEthFamily(meta, seed, pass, book, exceptCoin = spec.id)
            meta
        }

    /**
     * The wallet already holding [seed] under a different coin, if any. The
     * stored phrases are decrypted to compare, which a handful of wallets
     * makes cheap.
     */
    private suspend fun duplicatePhraseWallet(seed: String, spec: CoinSpec): WalletMeta? =
        wallets().first().firstOrNull { meta ->
            meta.coinId != spec.id && seeds.seed(meta.id) == seed
        }

    /**
     * Give every other Ethereum-family coin the same wallet.
     *
     * ETH and every ERC-20 are one account on one chain — the same key, the
     * same address, differing only in which asset you are looking at. The
     * store keys a wallet by coin, so without this a user who has entered
     * their phrase for ETH is asked for the very same phrase again to see the
     * USDT sitting at the address they just added, and again for each token
     * after that.
     *
     * [book] is passed rather than re-derived: EthWalletCore.deriveAddresses
     * reads only the seed, so this is the same computation, and reusing it
     * makes "the mirror has identical addresses" true by construction rather
     * than by agreement between two call sites.
     */
    private suspend fun mirrorIntoEthFamily(
        source: WalletMeta,
        seed: String,
        passphrase: String,
        book: AddressBook,
        exceptCoin: String,
    ) {
        coins().first()
            .filter { it.isEthFamily && it.id != exceptCoin }
            .forEach { sibling ->
                mirrorWallet(
                    sibling, source.name, source.createdAtMs, seed, passphrase, book, source.addressScanAtMs,
                )
            }
    }

    /**
     * One mirrored wallet, or nothing if [coin] already has this account.
     *
     * Matching on the first receive address rather than on a stored link:
     * an address IS the account here, so this stays right for wallets that
     * predate mirroring — including the pair someone made by entering the
     * same phrase twice, which is what this feature exists to stop.
     */
    private suspend fun mirrorWallet(
        coin: CoinSpec,
        name: String,
        createdAtMs: Long,
        seed: String,
        passphrase: String,
        book: AddressBook,
        // The mirror is the same account with the same addresses, so the
        // source's answer about them is the mirror's answer too. Carrying it
        // is what keeps a mirror from re-asking a question already settled,
        // and from wearing "addresses unconfirmed" for a scan it never needed.
        addressScanAtMs: Long,
    ): WalletMeta? {
        val head = book.receive.firstOrNull() ?: return null
        val existing = wallets().first().filter { it.coinId == coin.id }
        if (existing.any { it.receiveAddresses.firstOrNull() == head }) return null

        val meta = WalletMeta(
            id = "w-${UUID.randomUUID().toString().take(12)}",
            coinId = coin.id,
            name = name,
            createdAtMs = createdAtMs,
            receiveAddresses = book.receive,
            changeAddresses = book.change,
            addressScanAtMs = addressScanAtMs,
        )
        // A second sealed copy of a phrase already on this device, under the
        // same keystore key — no new exposure, and the alternative (one seed
        // shared by reference) makes deleting any one wallet able to strand
        // the others.
        seeds.putSeed(meta.id, seed)
        seeds.putPassphrase(meta.id, passphrase)
        putWallets(wallets().first() + meta)
        // Only if that coin has nothing selected yet: arriving at a coin the
        // user was already using must not move them off their own choice.
        if (activeWalletId(coin.id).first() == null) setActiveWallet(coin.id, meta.id)
        return meta
    }

    /**
     * Give a newly added ERC-20 the Ethereum wallets that already exist, so a
     * token added today reaches the account the user set up months ago
     * without them typing the phrase again — the same rule as
     * [mirrorIntoEthFamily], applied when the coin arrives after the wallet
     * instead of before it.
     *
     * One wallet per distinct account: several ETH-family coins already hold
     * a copy each, and they must not become several copies here.
     */
    private suspend fun adoptEthFamilyWallets(token: CoinSpec) {
        val ethCoinIds = coins().first().filter { it.isEthFamily && it.id != token.id }.map { it.id }.toSet()
        val seen = mutableSetOf<String>()
        wallets().first()
            .filter { it.coinId in ethCoinIds }
            .forEach { existing ->
                val head = existing.receiveAddresses.firstOrNull() ?: return@forEach
                if (!seen.add(head)) return@forEach
                // Unreadable seed: keystore rotated under the store, or the
                // wallet predates sealing. Nothing to copy, and the user can
                // still restore the token's wallet by hand.
                val seed = seeds.seed(existing.id) ?: return@forEach
                mirrorWallet(
                    token,
                    existing.name,
                    existing.createdAtMs,
                    seed,
                    seeds.passphrase(existing.id),
                    AddressBook(existing.receiveAddresses, existing.changeAddresses),
                    existing.addressScanAtMs,
                )
            }
    }

    private fun normalizeSeed(mnemonic: String): String =
        mnemonic.trim().lowercase().split(Regex("\\s+")).joinToString(" ")

    suspend fun renameWallet(id: String, name: String) {
        putWallets(wallets().first().map { if (it.id == id) it.copy(name = name.trim()) else it })
    }

    /** Deletes the sealed seed, the metadata and the cache. Irreversible. */
    suspend fun removeWallet(id: String) {
        val all = wallets().first()
        val gone = all.firstOrNull { it.id == id } ?: return
        putWallets(all.filter { it.id != id })
        seeds.deleteSeed(id)
        cacheFile(id).delete()
        val remaining = all.filter { it.id != id && it.coinId == gone.coinId }
        seeds.store.edit { prefs ->
            val key = stringPreferencesKey("active_${gone.coinId}")
            if (prefs[key] == id) {
                val next = remaining.firstOrNull()?.id
                if (next == null) prefs.remove(key) else prefs[key] = next
            }
        }
    }

    /** What the wallet's keys come from, unsealed; null when the seed cannot be read. */
    private suspend fun keys(meta: WalletMeta): KeySource? =
        seeds.seed(meta.id)?.let { KeySource(it, seeds.passphrase(meta.id), meta.derivation) }

    /** The wallet's xpubs, for a watch-only view; null where the wallet has none. */
    suspend fun extendedPublicKeys(walletId: String): ExtendedPublicKeys? = withContext(Dispatchers.IO) {
        val meta = wallet(walletId) ?: return@withContext null
        val spec = coin(meta.coinId) ?: return@withContext null
        keys(meta)?.let { coreFor(spec).extendedPublicKeys(it) }
    }

    /** The phrase in the clear — callers gate this behind the biometric confirm. */
    suspend fun revealSeed(id: String): String? = seeds.seed(id)

    /** The passphrase in the clear, empty when there is none — gated like [revealSeed]. */
    suspend fun revealPassphrase(id: String): String = seeds.passphrase(id)

    suspend fun newReceiveAddress(walletId: String): String {
        val meta = wallet(walletId) ?: error("unknown wallet")
        val spec = coin(meta.coinId) ?: error("unknown coin")
        val seed = keys(meta) ?: error(context.getString(R.string.wallet_seed_unavailable))
        val book = coreFor(spec).deriveAddresses(
            seed, meta.receiveAddresses.size + 1, meta.changeAddresses.size,
        )
        putWallets(wallets().first().map {
            if (it.id == walletId) it.copy(receiveAddresses = book.receive) else it
        })
        return book.receive.last()
    }

    // --- chain view & cache ---

    private fun cacheDir(): File = File(context.filesDir, "wallet-cache").apply { mkdirs() }
    private fun cacheFile(walletId: String): File = File(cacheDir(), "$walletId.json")

    fun cachedSnapshot(walletId: String): WalletSnapshot? = runCatching {
        val f = cacheFile(walletId)
        if (!f.exists()) return null
        json.decodeFromString(WalletSnapshot.serializer(), f.readText())
    }.getOrNull()

    /**
     * Fetch balance and history; persist and return the fresh snapshot.
     *
     * The two halves fail independently, because they cost wildly different
     * amounts. The balance is one small fixed-size answer — 268 bytes for a
     * whole address book — and it is the half everything depends on: the
     * screen's numbers, and whether Send is allowed at all. The history is
     * unbounded and routinely megabytes (see the client above).
     *
     * Fetching them together meant one slow history download took the
     * balance with it, and a wallet with enough history to be worth having
     * would sit at "not synced yet" with sending disabled, forever, however
     * many times it was reloaded. So the history is allowed to miss: the
     * balance lands, the last history we did get is kept, and the snapshot
     * records when that was. A balance that will not fetch is still fatal —
     * at 268 bytes, that is the network being down.
     */
    suspend fun refresh(walletId: String): WalletSnapshot = withContext(Dispatchers.IO) {
        val found = wallet(walletId) ?: error("unknown wallet")
        val spec = coin(found.coinId) ?: error("unknown coin")
        val core = coreFor(spec)
        // A balance read from half a wallet's addresses is a wrong number, not a stale one.
        val meta = discoverAddresses(found, core)
        val book = AddressBook(meta.receiveAddresses, meta.changeAddresses)
        val balance = core.balance(book)
        val previous = cachedSnapshot(walletId)
        val history = runCatching { core.history(book) }.getOrNull()
        val snapshot = mergeSnapshot(balance, history, previous, System.currentTimeMillis())
        cacheFile(walletId).writeText(json.encodeToString(WalletSnapshot.serializer(), snapshot))
        if (spec.kind == CoinKind.SKY_FIBER && meta.derivation == Derivation.BIP44) keepFreshReceive(meta, core, snapshot)
        snapshot
    }

    /**
     * Grows the wallet to the used addresses past the ones it holds: a pending restore on every
     * refresh, a fiber wallet every [DISCOVERY_INTERVAL_MS] as rewards pay an xpub's next address.
     */
    private suspend fun discoverAddresses(meta: WalletMeta, core: WalletCore): WalletMeta {
        val now = System.currentTimeMillis()
        if (now < (scanRetryAfter[meta.id] ?: 0L)) return meta
        if (!meta.addressScanPending && now - (discoveredAt[meta.id] ?: 0L) < DISCOVERY_INTERVAL_MS) return meta
        val seed = keys(meta) ?: return meta
        val scanned = runCatching {
            core.scanPast(seed, meta.receiveAddresses.size, meta.changeAddresses.size)
                ?: if (meta.addressScanPending) core.scanUsed(seed) else return meta.also { discoveredAt[it.id] = now }
        }.getOrNull()
        if (scanned == null) {
            scanRetryAfter[meta.id] = now + SCAN_RETRY_BACKOFF_MS
            return meta
        }
        scanRetryAfter.remove(meta.id)
        discoveredAt[meta.id] = now
        val (receiveCount, changeCount) = scanned
        val grows = receiveCount > meta.receiveAddresses.size || changeCount > meta.changeAddresses.size
        if (!grows && !meta.addressScanPending) return meta
        val book = core.deriveAddresses(
            seed,
            maxOf(receiveCount, meta.receiveAddresses.size),
            maxOf(changeCount, meta.changeAddresses.size),
        )
        val settled = settledAddresses(meta, book, System.currentTimeMillis())
        putWallets(wallets().first().map { if (it.id == settled.id) settled else it })
        return settled
    }

    /** A BIP 44 wallet whose last receive address has been paid gets the next one, so there is always a fresh one to give out. */
    private suspend fun keepFreshReceive(meta: WalletMeta, core: WalletCore, snapshot: WalletSnapshot) {
        val last = meta.receiveAddresses.lastOrNull() ?: return
        if (!addressUsed(last, snapshot)) return
        val seed = keys(meta) ?: return
        val book = core.deriveAddresses(seed, meta.receiveAddresses.size + 1, meta.changeAddresses.size)
        putWallets(wallets().first().map {
            if (it.id == meta.id && it.receiveAddresses == meta.receiveAddresses) it.copy(receiveAddresses = book.receive) else it
        })
    }

    // --- send ---

    suspend fun plan(
        walletId: String,
        toAddress: String,
        amount: ULong,
        feeRate: Int?,
        sendMax: Boolean,
        fromAddress: String? = null,
        inputs: Set<String> = emptySet(),
        hoursTo: ULong? = null,
        more: List<Recipient> = emptyList(),
        changeAddress: String? = null,
        shareFactor: BigDecimal? = null,
        feeLevel: FeeLevel? = null,
    ): TxPlan = withContext(Dispatchers.IO) {
        val meta = wallet(walletId) ?: error("unknown wallet")
        val spec = coin(meta.coinId) ?: error("unknown coin")
        val seed = keys(meta) ?: error(context.getString(R.string.wallet_seed_unavailable))
        coreFor(spec).buildTx(
            seed = seed,
            book = AddressBook(meta.receiveAddresses, meta.changeAddresses),
            toAddress = toAddress.trim(),
            amount = amount,
            feeRate = feeRate,
            sendMax = sendMax,
            fromAddress = fromAddress?.trim()?.takeIf { it.isNotEmpty() },
            inputs = inputs.takeIf { it.isNotEmpty() },
            hoursTo = hoursTo,
            more = more.map { Recipient(it.address.trim(), it.amount, it.hours) },
            changeAddress = changeAddress?.trim()?.takeIf { it.isNotEmpty() },
            shareFactor = shareFactor,
            feeLevel = feeLevel,
        )
    }

    /** The wallet's unspent outputs for a coin picker. Fiber chains only. */
    suspend fun utxos(walletId: String): List<UtxoRecord> = withContext(Dispatchers.IO) {
        val meta = wallet(walletId) ?: error("unknown wallet")
        val spec = coin(meta.coinId) ?: error("unknown coin")
        coreFor(spec).utxos(AddressBook(meta.receiveAddresses, meta.changeAddresses))
    }

    /** Sign locally and broadcast; returns the network's txid. */
    suspend fun signAndBroadcast(walletId: String, plan: TxPlan): String = withContext(Dispatchers.IO) {
        val meta = wallet(walletId) ?: error("unknown wallet")
        val spec = coin(meta.coinId) ?: error("unknown coin")
        val core = coreFor(spec)
        val seed = keys(meta) ?: error(context.getString(R.string.wallet_seed_unavailable))
        val signed: SignedTx = core.signTx(seed, plan)
        val txid = core.broadcast(signed)

        // A fresh change address the plan sent change to is the wallet's next
        // one on its change chain; it holds coins now, so the wallet keeps it.
        plan.changeAddress?.takeIf { it !in meta.receiveAddresses && it !in meta.changeAddresses }?.let { change ->
            val grown = core.deriveAddresses(seed, meta.receiveAddresses.size, meta.changeAddresses.size + 1)
            if (grown.change.lastOrNull() == change) {
                putWallets(wallets().first().map { if (it.id == walletId) it.copy(changeAddresses = grown.change) else it })
            }
        }

        // A Bitcoin plan that paid change to a fresh chain address makes that
        // address part of the wallet the moment the transaction exists.
        if (core is BtcWalletCore) {
            val idx = core.consumedChangeIndex(signed)
            if (idx >= 0 && idx == meta.changeAddresses.size) {
                val book = core.deriveAddresses(seed, meta.receiveAddresses.size, idx + 1)
                putWallets(wallets().first().map {
                    if (it.id == walletId) it.copy(changeAddresses = book.change) else it
                })
            }
        }
        txid
    }

    /** The plan's transaction unsigned, for signing on another device. */
    suspend fun unsignedHex(walletId: String, plan: TxPlan): String? {
        val meta = wallet(walletId) ?: error("unknown wallet")
        val spec = coin(meta.coinId) ?: error("unknown coin")
        return coreFor(spec).unsignedHex(plan)
    }

    /** Signs a raw transaction made elsewhere with this wallet's keys. Nothing is broadcast. */
    suspend fun signRaw(walletId: String, rawHex: String): SignedTx = withContext(Dispatchers.IO) {
        val meta = wallet(walletId) ?: error("unknown wallet")
        val spec = coin(meta.coinId) ?: error("unknown coin")
        val seed = keys(meta) ?: error(context.getString(R.string.wallet_seed_unavailable))
        coreFor(spec).signRaw(seed, AddressBook(meta.receiveAddresses, meta.changeAddresses), rawHex)
    }

    /** Broadcasts a raw signed transaction through the wallet's coin node. */
    suspend fun broadcastRaw(walletId: String, rawHex: String): String = withContext(Dispatchers.IO) {
        val meta = wallet(walletId) ?: error("unknown wallet")
        val spec = coin(meta.coinId) ?: error("unknown coin")
        coreFor(spec).broadcastRaw(rawHex)
    }

    companion object {
        /**
         * Last resort, not a budget: a node that keeps sending is allowed to
         * finish. Sized so the largest history the endpoint can hand back
         * still arrives over a genuinely slow link — 19 MB at 100 KB/s is
         * about three minutes — while a server that drips forever eventually
         * lets go.
         */
        private const val BULK_CALL_BACKSTOP_MINUTES = 5L

        /** Long enough that a scan the link cannot carry is not retried in a loop. */
        private val SCAN_RETRY_BACKOFF_MS = TimeUnit.MINUTES.toMillis(5)

        /** How often a settled fiber wallet looks past its addresses; the first refresh after a start always does. */
        private val DISCOVERY_INTERVAL_MS = TimeUnit.MINUTES.toMillis(2)

        private val KEY_WALLETS = stringPreferencesKey("wallets")
        private val KEY_NODE_URLS = stringPreferencesKey("node_urls")
        private val KEY_INDEXER_URLS = stringPreferencesKey("indexer_urls")
        private val KEY_FIBER_COINS = stringPreferencesKey("fiber_coins")
        private val KEY_SELECTED_COIN = stringPreferencesKey("selected_coin")

        @Volatile private var instance: WalletRepository? = null
        fun get(context: Context): WalletRepository =
            instance ?: synchronized(this) {
                instance ?: WalletRepository(context.applicationContext).also { instance = it }
            }
    }
}

/**
 * Walks a coin's node addresses in their stored order: earlier is higher
 * priority, and a transport failure, a 429 or a 5xx hands the request to the
 * next one. A node that just failed is skipped for [SKIP_MS] — a dead first
 * choice costs one connect timeout, not one per request — and a success puts
 * it back in rotation.
 *
 * Only requests addressed to the first node are moved: the Ethereum family's
 * indexer rides the same client at its own address and must stay there.
 */
internal class NodeFailover(bases: List<String>) : okhttp3.Interceptor {

    private val parsed = bases.mapNotNull { it.toHttpUrlOrNull() }
    private val primary = parsed.firstOrNull()

    override fun intercept(chain: okhttp3.Interceptor.Chain): okhttp3.Response {
        val request = chain.request()
        val primary = primary
        if (parsed.size < 2 || primary == null || request.url.host != primary.host) {
            return chain.proceed(request)
        }
        // The request was built on the first node's base path; each node gets its own.
        val segments = request.url.encodedPathSegments
        val prefix = primary.baseSegments()
        val tail = if (segments.take(prefix.size) == prefix) segments.drop(prefix.size) else segments
        val now = System.currentTimeMillis()
        val live = parsed.filter { (now - failures.getOrDefault(it.toString(), 0L)) > SKIP_MS }
            .ifEmpty { parsed }
        var last: IOException? = null
        live.forEachIndexed { i, base ->
            val url = base.newBuilder()
                .encodedPath("/")
                .apply { (base.baseSegments() + tail).forEach { addEncodedPathSegment(it) } }
                .encodedQuery(request.url.encodedQuery)
                .build()
            try {
                val response = chain.proceed(request.newBuilder().url(url).build())
                // A throttled or failing node is as unusable as a dead one, unless it is the last.
                if ((response.code == 429 || response.code >= 500) && i < live.lastIndex) {
                    response.close()
                    failures[base.toString()] = System.currentTimeMillis()
                    return@forEachIndexed
                }
                failures.remove(base.toString())
                return response
            } catch (e: IOException) {
                failures[base.toString()] = System.currentTimeMillis()
                last = e
            }
        }
        throw last ?: IOException("no node of the ${parsed.size} answered")
    }

    private fun okhttp3.HttpUrl.baseSegments() = encodedPathSegments.filter { it.isNotEmpty() }

    private companion object {
        /** How long a node that just failed is skipped for. */
        const val SKIP_MS = 30_000L

        /** Shared across interceptor instances: [WalletRepository.coreFor]
         *  builds one per call, and a node's death should outlive that. */
        val failures = java.util.concurrent.ConcurrentHashMap<String, Long>()
    }
}

/**
 * The phrase the user entered is already in use by another wallet of the
 * app, under a different coin. The restore screen asks for confirmation
 * before the phrase is reused — see [WalletRepository.addWallet].
 */
class DuplicateSeedException(val existing: WalletMeta) : Exception()
