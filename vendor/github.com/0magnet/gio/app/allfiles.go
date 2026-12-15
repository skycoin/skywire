// SPDX-License-Identifier: Unlicense OR MIT

package app

// AllFilesAccess reports whether the program may read and write all of the
// device's shared storage, other apps' files included. On Android that is the
// "All files access" the user grants in the system settings, and the app must
// import package github.com/0magnet/gio/app/permission/allfiles. Elsewhere
// the operating system's own file permissions apply, and it reports true.
func AllFilesAccess() bool { return allFilesAccess() }

// AllFilesAccessRequest opens the system settings page where the user grants
// the program all files access: on Android 11 and later the app's "All files
// access" page, before that the app's settings, which hold its storage
// permission. It returns without waiting for the user. Elsewhere it does
// nothing.
func AllFilesAccessRequest() error { return allFilesAccessRequest() }
