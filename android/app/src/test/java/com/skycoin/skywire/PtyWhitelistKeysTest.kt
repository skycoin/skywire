package com.skycoin.skywire

import com.skycoin.skywire.ui.ptyfs.PtyWhitelistKeys
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class PtyWhitelistKeysTest {
    private val pk = "03" + "ab".repeat(32)

    @Test
    fun pastedKeyLosesSpacesAndHiddenCharacters() {
        val pasted = " 03AB\u200Babab abab\n" + "ab".repeat(27) + "\uFEFF\u2060\u200D\t"
        assertEquals(pk, PtyWhitelistKeys.clean(pasted))
        assertTrue(PtyWhitelistKeys.valid(pasted))
        assertTrue(PtyWhitelistKeys.valid("\"$pk\""))
    }

    @Test
    fun notAKey() {
        assertFalse(PtyWhitelistKeys.valid(""))
        assertFalse(PtyWhitelistKeys.valid(pk.drop(2)))
        assertFalse(PtyWhitelistKeys.valid("04" + pk.drop(2)))
        assertFalse(PtyWhitelistKeys.valid(pk + "a"))
    }
}
