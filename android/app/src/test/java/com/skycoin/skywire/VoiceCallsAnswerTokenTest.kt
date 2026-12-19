package com.skycoin.skywire

import com.skycoin.skywire.core.VoiceCalls
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * The exported MainActivity answers an incoming call only for an intent
 * carrying the per-call token minted when the ringing notification was
 * posted — any other app on the phone can send the intent, so the token
 * is the whole gate (security review of mobile 0.0.16, finding 3).
 */
class VoiceCallsAnswerTokenTest {

    @Test
    fun `only the minted token answers`() {
        val token = VoiceCalls.mintAnswerToken("call-1")
        assertTrue(VoiceCalls.validAnswerToken("call-1", token))
        assertFalse(VoiceCalls.validAnswerToken("call-1", "forged"))
        assertFalse(VoiceCalls.validAnswerToken("call-1", null))
        assertFalse(VoiceCalls.validAnswerToken("call-2", token))
    }

    @Test
    fun `a fresh mint replaces the earlier token`() {
        val first = VoiceCalls.mintAnswerToken("call-3")
        val second = VoiceCalls.mintAnswerToken("call-3")
        assertTrue(VoiceCalls.validAnswerToken("call-3", second))
        assertFalse(VoiceCalls.validAnswerToken("call-3", first))
    }

    @Test
    fun `a call the visor stopped reporting answers nothing`() {
        val token = VoiceCalls.mintAnswerToken("call-9")
        VoiceCalls.set(ringing = emptyList(), dialing = emptyList(), activeIds = emptyList())
        assertFalse(VoiceCalls.validAnswerToken("call-9", token))
    }
}
