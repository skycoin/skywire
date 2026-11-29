package com.skycoin.skywire.ui.components

import androidx.compose.material3.SnackbarHostState
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.filterNotNull

/**
 * Shows each message as it appears and marks it shown first, so a screen left before the
 * snackbar times out (a tab switch) drops it instead of showing it again in full on return.
 */
suspend fun SnackbarHostState.showMessages(messages: Flow<String?>, onShown: () -> Unit) {
    messages.filterNotNull().collect { message ->
        onShown()
        showSnackbar(message)
    }
}
