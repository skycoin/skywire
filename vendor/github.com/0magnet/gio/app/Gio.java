// SPDX-License-Identifier: Unlicense OR MIT

package org.gioui;

import android.app.Activity;
import android.Manifest;
import android.app.Application;
import android.content.ActivityNotFoundException;
import android.content.ClipboardManager;
import android.content.ClipData;
import android.content.ClipDescription;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.os.Environment;
import android.os.PersistableBundle;
import android.provider.Settings;

import java.io.UnsupportedEncodingException;

public final class Gio {
	private static final Object initLock = new Object();
	private static volatile boolean jniLoaded;
	private static final Handler handler = new Handler(Looper.getMainLooper());

	/**
	 * init loads and initializes the Go native library and runs
	 * the Go main function.
	 *
	 * It is exported for use by Android apps that need to run Go code
	 * outside the lifecycle of the Gio activity.
	 */
	public static synchronized void init(Context appCtx) {
		synchronized (initLock) {
			if (jniLoaded) {
				return;
			}
			String dataDir = appCtx.getFilesDir().getAbsolutePath();
			byte[] dataDirUTF8;
			try {
				dataDirUTF8 = dataDir.getBytes("UTF-8");
			} catch (UnsupportedEncodingException e) {
				throw new RuntimeException(e);
			}
			System.loadLibrary("gio");
			runGoMain(dataDirUTF8, appCtx);
			jniLoaded = true;
			Context ctx = appCtx.getApplicationContext();
			if (ctx instanceof Application) {
				((Application)ctx).registerActivityLifecycleCallbacks(new BackgroundCallbacks());
			}
		}
	}

	// loaded reports whether init has run the Go program in this process.
	static boolean loaded() {
		return jniLoaded;
	}

	static private native void runGoMain(byte[] dataDir, Context context);
	static private native void onAllActivitiesStopped();
	static private native void onFirstActivityStarted();

	/**
	 * BackgroundCallbacks reports the program going to the background when
	 * the last started activity of the process stops, and coming back when
	 * an activity starts again.
	 */
	private static final class BackgroundCallbacks implements Application.ActivityLifecycleCallbacks {
		private int started;
		private boolean inBackground;

		@Override public void onActivityStarted(Activity activity) {
			started++;
			if (started == 1 && inBackground) {
				inBackground = false;
				onFirstActivityStarted();
			}
		}

		@Override public void onActivityStopped(Activity activity) {
			started--;
			// A configuration change re-creates the activity right away, the
			// program does not go to the background.
			if (started == 0 && !activity.isChangingConfigurations()) {
				inBackground = true;
				onAllActivitiesStopped();
			}
		}

		@Override public void onActivityCreated(Activity activity, Bundle state) {}
		@Override public void onActivityResumed(Activity activity) {
			resumed = activity;
		}
		@Override public void onActivityPaused(Activity activity) {
			if (resumed == activity) {
				resumed = null;
			}
		}
		@Override public void onActivitySaveInstanceState(Activity activity, Bundle state) {}
		@Override public void onActivityDestroyed(Activity activity) {}
	}

	static void startForeground(Context ctx, String title, String text) {
		Intent i = new Intent(ctx, GioForegroundService.class);
		i.putExtra("title", title);
		i.putExtra("text", text);
		if (android.os.Build.VERSION.SDK_INT >= android.os.Build.VERSION_CODES.O) {
			ctx.startForegroundService(i);
		} else {
			ctx.startService(i);
		}
	}

	static void stopForeground(Context ctx) {
		ctx.stopService(new Intent(ctx, GioForegroundService.class));
	}

	// allFilesAccess reports whether the app may read and write all shared
	// storage, as the system file manager can.
	static boolean allFilesAccess(Context ctx) {
		if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
			return Environment.isExternalStorageManager();
		}
		if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) {
			return ctx.checkSelfPermission(Manifest.permission.WRITE_EXTERNAL_STORAGE) == PackageManager.PERMISSION_GRANTED;
		}
		return true;
	}

	// allFilesAccessRequest opens the system page where the user grants the
	// app all files access: the "All files access" page on Android 11 and
	// later, the app's own settings, where storage is, before.
	static void allFilesAccessRequest(Context ctx) {
		Uri pkg = Uri.fromParts("package", ctx.getPackageName(), null);
		Intent i;
		if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
			i = new Intent(Settings.ACTION_MANAGE_APP_ALL_FILES_ACCESS_PERMISSION, pkg);
		} else {
			i = new Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, pkg);
		}
		i.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
		try {
			ctx.startActivity(i);
		} catch (ActivityNotFoundException e) {
			if (Build.VERSION.SDK_INT < Build.VERSION_CODES.R) {
				throw e;
			}
			// Some builds have only the list of every app's access.
			Intent all = new Intent(Settings.ACTION_MANAGE_ALL_FILES_ACCESS_PERMISSION);
			all.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
			ctx.startActivity(all);
		}
	}


	// resumed is the activity in front, for a permission request.
	private static volatile Activity resumed;

	// permissionGranted reports whether the app holds the runtime
	// permission perm.
	static boolean permissionGranted(Context ctx, String perm) {
		if (Build.VERSION.SDK_INT < Build.VERSION_CODES.M) {
			return true;
		}
		return ctx.checkSelfPermission(perm) == PackageManager.PERMISSION_GRANTED;
	}

	// permissionRequest asks the user for the runtime permission perm in the
	// activity in front. The answer comes to onPermissionResult, at once and
	// refused when no activity is in front.
	static void permissionRequest(Context ctx, final String perm) {
		if (permissionGranted(ctx, perm)) {
			onPermissionResult(perm, true);
			return;
		}
		final Activity a = resumed;
		if (a == null) {
			onPermissionResult(perm, false);
			return;
		}
		handler.post(new Runnable() {
			@Override public void run() {
				a.requestPermissions(new String[]{perm}, PERMISSION_REQUEST);
			}
		});
	}

	// PERMISSION_REQUEST is the request code of permissionRequest's requests.
	static final int PERMISSION_REQUEST = 0x6710;

	// permissionResults passes an activity's answer to permissionRequest on.
	static void permissionResults(String[] perms, int[] results) {
		for (int i = 0; i < perms.length && i < results.length; i++) {
			onPermissionResult(perms[i], results[i] == PackageManager.PERMISSION_GRANTED);
		}
	}

	static private native void onPermissionResult(String perm, boolean granted);

	static void documentsRootsChanged(Context ctx) {
		GioDocumentsProvider.rootsChanged(ctx);
	}

	static void documentsChildrenChanged(Context ctx, String parentId) {
		GioDocumentsProvider.childrenChanged(ctx, parentId);
	}

	static void startNetworkWatch(Context ctx) {
		GioNetwork.start(ctx);
	}

	static void stopNetworkWatch(Context ctx) {
		GioNetwork.stop(ctx);
	}

	static void writeClipboard(Context ctx, String s, boolean sensitive) {
		ClipboardManager m = (ClipboardManager)ctx.getSystemService(Context.CLIPBOARD_SERVICE);
		ClipData clip = ClipData.newPlainText(null, s);
		// Android 13 and later hide sensitive content in the clipboard
		// preview, earlier versions ignore the extra. The constant is
		// inlined at compile time, the extras need API 24.
		if (sensitive && Build.VERSION.SDK_INT >= Build.VERSION_CODES.N) {
			PersistableBundle extras = new PersistableBundle();
			extras.putBoolean(ClipDescription.EXTRA_IS_SENSITIVE, true);
			clip.getDescription().setExtras(extras);
		}
		m.setPrimaryClip(clip);
	}

	static String readClipboard(Context ctx) {
		ClipboardManager m = (ClipboardManager)ctx.getSystemService(Context.CLIPBOARD_SERVICE);
		ClipData c = m.getPrimaryClip();
		if (c == null || c.getItemCount() < 1) {
			return null;
		}
		return c.getItemAt(0).coerceToText(ctx).toString();
	}

	static void wakeupMainThread() {
		handler.post(new Runnable() {
			@Override public void run() {
				scheduleMainFuncs();
			}
		});
	}

	static private native void scheduleMainFuncs();
}
