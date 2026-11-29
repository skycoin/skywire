package com.skycoin.skywire

import com.skycoin.skywire.core.localizeFileBody
import com.skycoin.skywire.core.localizeInviteBody
import com.skycoin.skywire.core.localizeMissedCall
import org.junit.Assert.assertNull
import org.junit.Assert.assertEquals
import org.junit.Test

/** What a SkyChat notification says about a file or an invite: skychat writes it in English, the phone in its own language. */
class ChatNotificationTextTest {

    private fun shown(body: String) = localizeFileBody(body, "语音消息", "视频消息")

    @Test
    fun aRecordedClipIsNamedInThePhonesLanguage() {
        // group.go deliverGroupMessages: "<sender>: 📎 <name>".
        assertEquals("Acer: \uD83C\uDFA4 语音消息", shown("Acer: \uD83D\uDCCE voice-20261116-134400.m4a"))
        assertEquals("Acer: \uD83D\uDCF9 视频消息", shown("Acer: \uD83D\uDCCE video-sq-20261116-134400.mp4"))
        // filexfer.go onXferDone and holdInbound: "📎 <Kind>: <name>".
        assertEquals("\uD83C\uDFA4 语音消息", shown("\uD83D\uDCCE Audio: voice-20261120-171651.oga"))
        assertEquals("\uD83D\uDCF9 视频消息", shown("\uD83D\uDCCE Video: video-20261120-171651.mp4"))
    }

    @Test
    fun anAttachmentKeepsItsNameWithoutTheEnglishKind() {
        assertEquals("\uD83D\uDCCE photo.jpg", shown("\uD83D\uDCCE Image: photo.jpg"))
        assertEquals("Acer: \uD83D\uDCCE report.pdf", shown("Acer: \uD83D\uDCCE report.pdf"))
        // A name that only starts like a clip, and plain text, are left alone.
        assertEquals("\uD83D\uDCCE voice-notes.txt", shown("\uD83D\uDCCE File: voice-notes.txt"))
        assertEquals("Acer: Audio: later", shown("Acer: Audio: later"))
    }

    private fun inviteShown(body: String) = localizeInviteBody(body, { "邀请加入 $it" }, "群组邀请")

    @Test
    fun anInviteIsNamedByItsGroupInThePhonesLanguage() {
        // osnotify.go inviteNotice, inside a group post.
        assertEquals("Acer: \uD83D\uDD17 邀请加入 Skywire 中文", inviteShown("Acer: \uD83D\uDD17 Invite to \u201CSkywire 中文\u201D"))
        assertEquals("\uD83D\uDD17 邀请加入 T157 see you", inviteShown("\uD83D\uDD17 Invite to \u201CT157\u201D see you"))
        assertEquals("Acer: \uD83D\uDD17 群组邀请", inviteShown("Acer: \uD83D\uDD17 Group invite"))
        assertEquals("Invite to the party", inviteShown("Invite to the party"))
    }

    @Test
    fun aMissedCallIsTranslatedWithOrWithoutItsCaller() {
        assertEquals("\uD83D\uDCDE 未接来电", localizeMissedCall("\uD83D\uDCDE Missed call", "未接来电"))
        // A caller approval holds back is named, as a message request is (voice_missed.go).
        assertEquals("Acer: \uD83D\uDCDE 未接来电", localizeMissedCall("Acer: \uD83D\uDCDE Missed call", "未接来电"))
        assertNull(localizeMissedCall("Missed call at noon?", "未接来电"))
    }
}
