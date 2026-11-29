package com.skycoin.skywire

import com.skycoin.skywire.core.localizeDexBody
import org.junit.Assert.assertEquals
import org.junit.Test

/** SkyDEX notifications: skydex-client writes them in English, the phone shows them in its own language. */
class DexNotificationTextTest {

    private fun shown(body: String) = localizeDexBody(body, { "无法连接到市场 $it" }, { "已连接到市场 $it" }, "交易客户端意外停止。")

    @Test
    fun marketOutcomesAreTranslated() {
        assertEquals("无法连接到市场 03c92f77…4003", shown("Could not reach market 03c92f77…4003"))
        assertEquals("已连接到市场 03c92f77…4003", shown("Connected to market 03c92f77…4003"))
        assertEquals("交易客户端意外停止。", shown("Trading client stopped unexpectedly"))
    }

    @Test
    fun anythingElseIsLeftAlone() {
        assertEquals("Order filled", shown("Order filled"))
    }
}
