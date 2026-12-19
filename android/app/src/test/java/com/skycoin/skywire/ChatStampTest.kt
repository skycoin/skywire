package com.skycoin.skywire

import com.skycoin.skywire.ui.chat.chatDaySkeleton
import com.skycoin.skywire.ui.chat.chatStampSkeleton
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test
import java.time.LocalDate

class ChatStampTest {
    private val today = LocalDate.of(2026, 12, 19)

    @Test
    fun todayShowsTheClockOnly() {
        assertNull(chatStampSkeleton(today, today))
    }

    @Test
    fun olderMessagesShowTheDate() {
        assertEquals("MMMdHHmm", chatStampSkeleton(today.minusDays(1), today))
        assertEquals("yMMMdHHmm", chatStampSkeleton(LocalDate.of(2025, 12, 31), today))
    }

    @Test
    fun dividerAddsTheYearOnlyForAnotherYear() {
        assertEquals("EEEMMMd", chatDaySkeleton(today.minusDays(3), today))
        assertEquals("EEEyMMMd", chatDaySkeleton(LocalDate.of(2025, 6, 1), today))
    }
}
