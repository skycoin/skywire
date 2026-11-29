package com.skycoin.skywire

import androidx.compose.material3.SnackbarHostState
import com.skycoin.skywire.ui.components.showMessages
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

/** A screen's snackbar message, as a ViewModel holds it until the screen marks it shown. */
class SnackbarMessagesTest {

    @Test
    fun aMessageLeftMidSnackbarIsNotShownAgainOnReturn() = runTest {
        val message = MutableStateFlow<String?>("Diagnostics exported.")
        val snackbar = SnackbarHostState()

        val screen = launch { snackbar.showMessages(message) { message.value = null } }
        runCurrent()
        assertEquals("Diagnostics exported.", snackbar.currentSnackbarData?.visuals?.message)

        // A tab switch disposes the screen before the snackbar times out.
        screen.cancel()
        runCurrent()

        val back = launch { snackbar.showMessages(message) { message.value = null } }
        runCurrent()
        assertNull(snackbar.currentSnackbarData)
        back.cancel()
    }

    @Test
    fun aMessageSetWhileAnotherShowsFollowsIt() = runTest {
        val message = MutableStateFlow<String?>("first")
        val snackbar = SnackbarHostState()
        val screen = launch { snackbar.showMessages(message) { message.value = null } }
        runCurrent()

        message.value = "second"
        snackbar.currentSnackbarData?.dismiss()
        runCurrent()
        assertEquals("second", snackbar.currentSnackbarData?.visuals?.message)
        screen.cancel()
    }
}
