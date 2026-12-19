// SPDX-License-Identifier: Unlicense OR MIT

/*
Package allfiles implements permission to read and write all of a device's
shared storage, as app.AllFilesAccess reports and app.AllFilesAccessRequest
asks for.

# Android

The following entries will be added to AndroidManifest.xml:

	<uses-permission android:name="android.permission.MANAGE_EXTERNAL_STORAGE"/>
	<uses-permission android:name="android.permission.READ_EXTERNAL_STORAGE"/>
	<uses-permission android:name="android.permission.WRITE_EXTERNAL_STORAGE" android:maxSdkVersion="29"/>

and android:requestLegacyExternalStorage="true" to its application, which
gives Android 10 file path access to shared storage once the storage
permission is granted.

Android 11 and later grant MANAGE_EXTERNAL_STORAGE only from the system's
"All files access" settings page, and Google Play reviews apps that declare
it. Older versions grant the other two as the app's storage permission,
which app.PermissionRequest asks for.
*/
package allfiles
