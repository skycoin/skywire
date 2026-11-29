package com.skycoin.skywire

import com.skycoin.skywire.core.coreRunNotice
import com.skycoin.skywire.core.coreWaitNotice
import org.junit.Assert.assertEquals
import org.junit.Test

/** What the core's notification says: it said "connected" with no internet and no visor (bug channel #151). */
class CoreNoticeTest {

    @Test
    fun noNetworkAtAllIsNotMobileDataBeingOff() {
        assertEquals(R.string.core_notification_offline, coreWaitNotice(metered = null))
        assertEquals(R.string.core_notification_waiting_wifi, coreWaitNotice(metered = true))
    }

    @Test
    fun connectedOnlyOnceTheVisorAnswers() {
        assertEquals(R.string.core_notification_starting, coreRunNotice(online = true, metered = false, mobileDataAllowed = false, apiUp = false))
        assertEquals(R.string.core_notification_running, coreRunNotice(online = true, metered = false, mobileDataAllowed = false, apiUp = true))
        assertEquals(R.string.core_notification_mobile_data, coreRunNotice(online = true, metered = true, mobileDataAllowed = true, apiUp = true))
    }

    @Test
    fun theNetworkStateComesBeforeTheVisor() {
        assertEquals(R.string.core_notification_offline, coreRunNotice(online = false, metered = null, mobileDataAllowed = true, apiUp = true))
        assertEquals(R.string.core_notification_waiting_wifi, coreRunNotice(online = true, metered = true, mobileDataAllowed = false, apiUp = false))
    }
}
