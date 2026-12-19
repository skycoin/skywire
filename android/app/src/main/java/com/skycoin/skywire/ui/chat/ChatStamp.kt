package com.skycoin.skywire.ui.chat

import java.time.LocalDate

/*
 * Date skeletons for android.text.format.DateFormat.getBestDateTimePattern,
 * which orders the fields the way the phone's locale writes a date.
 */

/** A day divider: the weekday and date, with the year only for another year. */
internal fun chatDaySkeleton(day: LocalDate, today: LocalDate): String =
    if (day.year == today.year) "EEEMMMd" else "EEEyMMMd"

/**
 * A message's time under its bubble. Today's messages show the clock only;
 * older ones add the date, so a long synced history still says which day
 * each message is from. Null means the plain clock.
 */
internal fun chatStampSkeleton(day: LocalDate, today: LocalDate): String? = when {
    day == today -> null
    day.year == today.year -> "MMMdHHmm"
    else -> "yMMMdHHmm"
}
