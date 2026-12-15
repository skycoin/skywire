// SPDX-License-Identifier: Unlicense OR MIT

package app

// PermissionGranted reports whether the program holds the runtime
// permission perm, on Android a name such as
// "android.permission.RECORD_AUDIO". The app must also import the package
// under github.com/0magnet/gio/app/permission that declares it. Elsewhere
// it reports true.
func PermissionGranted(perm string) bool { return permissionGranted(perm) }

// PermissionRequest asks the user for the runtime permission perm, as
// PermissionGranted names it, and calls done with the answer, on a goroutine
// of its own. A permission already held is answered at once, and so is a
// request with no activity in front to ask in, refused. Elsewhere it
// answers true.
func PermissionRequest(perm string, done func(granted bool)) error {
	return permissionRequest(perm, done)
}
