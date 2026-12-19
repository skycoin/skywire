package com.skycoin.skywire

import com.skycoin.skywire.api.SkydexMessageCodes
import org.junit.Assert.assertEquals
import org.junit.Test

class SkydexMessageCodesTest {

    /** The "Message codes" table in skycoin src/skydex/skydex-design.md, with each code's param. */
    private val documented = mapOf(
        "user_registered" to null, "listing_canceled" to null, "offer_canceled" to null,
        "order_canceled" to null, "order_canceled_blocked" to null, "order_canceled_one_more" to null,
        "order_canceled_n_more" to "remaining",
        "payout_address_missing" to "coin", "payout_wallet_invalid" to "coin",
        "sell_coin_unavailable" to "coin", "payment_currency_unavailable" to "coin",
        "escrow_wallet_missing" to "coin",
        "amount_below_minimum" to "minimum", "amount_above_maximum" to "maximum",
        "listing_pending_exists" to null, "payment_pending_duplicate" to null,
        "invalid_register_payload" to null, "invalid_listing_payload" to null, "invalid_buy_payload" to null,
        "invalid_cancel_payload" to null, "invalid_order_status_payload" to null,
        "sky_wallet_required" to null, "sky_wallet_invalid" to null, "wallets_not_registered" to null,
        "amount_price_not_positive" to null, "amount_price_too_large" to null, "amount_too_small" to null,
        "price_too_small" to null, "coins_must_differ" to null,
        "buyer_banned" to null, "buyer_blocked" to null, "product_not_found" to null,
        "product_unavailable" to null, "seller_wallet_missing" to null,
        "listing_not_found" to null, "listing_not_cancelable" to null, "offer_already_selected" to null,
        "order_not_found" to null, "order_not_cancelable" to null,
        "internal_error" to null,
    )

    @Test
    fun everyDocumentedCodeIsTranslatedWithItsParam() {
        assertEquals(documented.keys.sorted(), SkydexMessageCodes.translations.keys.sorted())
        for ((code, param) in documented) {
            assertEquals(code, param, SkydexMessageCodes.translations.getValue(code).param)
        }
    }
}
