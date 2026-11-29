package com.skycoin.skywire

import com.skycoin.skywire.chat.GroupInfo
import com.skycoin.skywire.ui.chat.groupRole
import org.junit.Assert.assertEquals
import org.junit.Test

/** The role under a group's name: skychat's record says owner or member, admins are a list. */
class ChatGroupRoleTest {

    private val me = "02" + "a".repeat(64)
    private val other = "03" + "b".repeat(64)

    @Test
    fun anAdminReadsAdminNotMember() {
        assertEquals("admin", groupRole(GroupInfo(role = "member", admins = listOf(me.uppercase())), me))
        assertEquals("admin", groupRole(GroupInfo(role = "", admins = listOf(other, me)), me))
    }

    @Test
    fun ownerAndPlainMemberAreUnchanged() {
        assertEquals("owner", groupRole(GroupInfo(role = "owner", admins = listOf(me)), me))
        assertEquals("member", groupRole(GroupInfo(role = "member", admins = listOf(other)), me))
        assertEquals("member", groupRole(GroupInfo(role = "member", admins = listOf(me)), ""))
    }
}
