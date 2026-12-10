// SPDX-License-Identifier: Unlicense OR MIT

/*
Package documents declares the documents provider app.DocumentsProviderSet
answers for.

# Android

The following entry will be added to the application in AndroidManifest.xml,
with the authority <appid>.documents:

	<provider android:name="org.gioui.GioDocumentsProvider"
		android:authorities="<appid>.documents"
		android:exported="true"
		android:grantUriPermissions="true"
		android:permission="android.permission.MANAGE_DOCUMENTS">
		<intent-filter>
			<action android:name="android.content.action.DOCUMENTS_PROVIDER"/>
		</intent-filter>
	</provider>

The system's file manager then shows the provider's roots as storage
locations. No permission is asked of the user.
*/
package documents
