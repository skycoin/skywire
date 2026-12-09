package com.skycoin.skywire.api

import android.content.Context
import androidx.annotation.StringRes
import com.skycoin.skywire.R

/** The translated text for one SkyDEX `message_code`, and the `params` key that fills its placeholder. */
data class SkydexMessageTranslation(@StringRes val resource: Int, val param: String? = null)

/**
 * The market's `message_code` values and their translations.
 * The table is "Message codes" in skycoin src/skydex/skydex-design.md (skycoin #3353).
 */
object SkydexMessageCodes {

    private const val COIN = "coin"

    val translations: Map<String, SkydexMessageTranslation> = mapOf(
        "user_registered" to SkydexMessageTranslation(R.string.dex_code_user_registered),
        "listing_canceled" to SkydexMessageTranslation(R.string.dex_code_listing_canceled),
        "offer_canceled" to SkydexMessageTranslation(R.string.dex_code_offer_canceled),
        "order_canceled" to SkydexMessageTranslation(R.string.dex_order_canceled),
        "order_canceled_blocked" to SkydexMessageTranslation(R.string.dex_code_order_canceled_blocked),
        "order_canceled_one_more" to SkydexMessageTranslation(R.string.dex_code_order_canceled_one_more),
        "order_canceled_n_more" to SkydexMessageTranslation(R.string.dex_code_order_canceled_n_more, "remaining"),
        "payout_address_missing" to SkydexMessageTranslation(R.string.dex_code_payout_address_missing, COIN),
        "payout_wallet_invalid" to SkydexMessageTranslation(R.string.dex_code_payout_wallet_invalid, COIN),
        "sell_coin_unavailable" to SkydexMessageTranslation(R.string.dex_code_sell_coin_unavailable, COIN),
        "payment_currency_unavailable" to SkydexMessageTranslation(R.string.dex_code_payment_currency_unavailable, COIN),
        "escrow_wallet_missing" to SkydexMessageTranslation(R.string.dex_code_escrow_wallet_missing, COIN),
        "amount_below_minimum" to SkydexMessageTranslation(R.string.dex_code_amount_below_minimum, "minimum"),
        "amount_above_maximum" to SkydexMessageTranslation(R.string.dex_code_amount_above_maximum, "maximum"),
        "listing_pending_exists" to SkydexMessageTranslation(R.string.dex_code_listing_pending_exists),
        "payment_pending_duplicate" to SkydexMessageTranslation(R.string.dex_code_payment_pending_duplicate),
        "invalid_register_payload" to SkydexMessageTranslation(R.string.dex_code_invalid_payload),
        "invalid_listing_payload" to SkydexMessageTranslation(R.string.dex_code_invalid_payload),
        "invalid_buy_payload" to SkydexMessageTranslation(R.string.dex_code_invalid_payload),
        "invalid_cancel_payload" to SkydexMessageTranslation(R.string.dex_code_invalid_payload),
        "invalid_order_status_payload" to SkydexMessageTranslation(R.string.dex_code_invalid_payload),
        "sky_wallet_required" to SkydexMessageTranslation(R.string.dex_sky_required),
        "sky_wallet_invalid" to SkydexMessageTranslation(R.string.dex_code_sky_wallet_invalid),
        "wallets_not_registered" to SkydexMessageTranslation(R.string.dex_code_wallets_not_registered),
        "amount_price_not_positive" to SkydexMessageTranslation(R.string.dex_code_amount_price_not_positive),
        "amount_price_too_large" to SkydexMessageTranslation(R.string.dex_code_amount_price_too_large),
        "amount_too_small" to SkydexMessageTranslation(R.string.dex_code_amount_too_small),
        "price_too_small" to SkydexMessageTranslation(R.string.dex_code_price_too_small),
        "coins_must_differ" to SkydexMessageTranslation(R.string.dex_code_coins_must_differ),
        "buyer_banned" to SkydexMessageTranslation(R.string.dex_code_buyer_banned),
        "buyer_blocked" to SkydexMessageTranslation(R.string.dex_code_buyer_blocked),
        "product_not_found" to SkydexMessageTranslation(R.string.dex_code_product_not_found),
        "product_unavailable" to SkydexMessageTranslation(R.string.dex_code_product_unavailable),
        "seller_wallet_missing" to SkydexMessageTranslation(R.string.dex_code_seller_wallet_missing),
        "listing_not_found" to SkydexMessageTranslation(R.string.dex_code_listing_not_found),
        "listing_not_cancelable" to SkydexMessageTranslation(R.string.dex_code_listing_not_cancelable),
        "offer_already_selected" to SkydexMessageTranslation(R.string.dex_code_offer_already_selected),
        "order_not_found" to SkydexMessageTranslation(R.string.dex_code_order_not_found),
        "order_not_cancelable" to SkydexMessageTranslation(R.string.dex_code_order_not_cancelable),
        "internal_error" to SkydexMessageTranslation(R.string.dex_code_internal_error),
    )

    /**
     * [messageCode] in the app's language with its placeholder filled from [params].
     * An unknown code, or one missing its parameter, gives back the market's English [message].
     */
    fun text(context: Context, messageCode: String, params: Map<String, String>, message: String): String {
        val translation = translations[messageCode] ?: return message
        val param = translation.param ?: return context.getString(translation.resource)
        val value = params[param]?.takeIf { it.isNotEmpty() } ?: return message
        return context.getString(translation.resource, value)
    }
}
