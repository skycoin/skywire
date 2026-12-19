// SPDX-License-Identifier: Unlicense OR MIT

package org.gioui;

import android.content.Context;
import android.content.pm.ProviderInfo;
import android.database.Cursor;
import android.database.MatrixCursor;
import android.os.Bundle;
import android.os.CancellationSignal;
import android.os.Handler;
import android.os.HandlerThread;
import android.os.ParcelFileDescriptor;
import android.os.ProxyFileDescriptorCallback;
import android.os.storage.StorageManager;
import android.provider.DocumentsContract;
import android.provider.DocumentsContract.Document;
import android.provider.DocumentsContract.Root;
import android.provider.DocumentsProvider;
import android.system.ErrnoException;
import android.system.OsConstants;
import android.webkit.MimeTypeMap;

import java.io.FileNotFoundException;
import java.io.IOException;

import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

// GioDocumentsProvider shows the files a Go program serves (app.DocumentsProvider)
// in the system's file manager and document picker. Every call is forwarded to
// Go. Until the Go program runs and sets a provider it shows no roots. Its
// authority is the package name followed by ".documents", and it is declared
// by the documents permission package.
public final class GioDocumentsProvider extends DocumentsProvider {
	private static final String[] ROOT_COLUMNS = {
		Root.COLUMN_ROOT_ID, Root.COLUMN_DOCUMENT_ID, Root.COLUMN_TITLE, Root.COLUMN_SUMMARY,
		Root.COLUMN_FLAGS, Root.COLUMN_ICON,
	};
	private static final String[] DOCUMENT_COLUMNS = {
		Document.COLUMN_DOCUMENT_ID, Document.COLUMN_DISPLAY_NAME, Document.COLUMN_MIME_TYPE,
		Document.COLUMN_SIZE, Document.COLUMN_LAST_MODIFIED, Document.COLUMN_FLAGS,
	};

	private String authority;

	@Override public void attachInfo(Context ctx, ProviderInfo info) {
		authority = info.authority;
		super.attachInfo(ctx, info);
	}

	@Override public boolean onCreate() {
		return true;
	}

	static String authority(Context ctx) {
		return ctx.getPackageName() + ".documents";
	}

	// rootsChanged tells the system to query the roots again.
	static void rootsChanged(Context ctx) {
		ctx.getContentResolver().notifyChange(DocumentsContract.buildRootsUri(authority(ctx)), null);
	}

	private static JSONObject answer(String json) throws FileNotFoundException {
		try {
			JSONObject o = new JSONObject(json);
			if (o.has("error")) {
				throw new FileNotFoundException(o.getString("error"));
			}
			return o;
		} catch (JSONException e) {
			throw new FileNotFoundException("bad answer from Go: " + e);
		}
	}

	@Override public Cursor queryRoots(String[] projection) throws FileNotFoundException {
		MatrixCursor c = new MatrixCursor(projection != null ? projection : ROOT_COLUMNS);
		if (getContext() != null) {
			c.setNotificationUri(getContext().getContentResolver(), DocumentsContract.buildRootsUri(authority));
		}
		if (!Gio.loaded()) {
			return c;
		}
		try {
			JSONArray roots = answer(nativeRoots()).getJSONArray("roots");
			for (int i = 0; i < roots.length(); i++) {
				JSONObject r = roots.getJSONObject(i);
				int flags = Root.FLAG_SUPPORTS_IS_CHILD;
				if (r.optBoolean("writable")) {
					flags |= Root.FLAG_SUPPORTS_CREATE;
				}
				MatrixCursor.RowBuilder row = c.newRow();
				row.add(Root.COLUMN_ROOT_ID, r.getString("id"));
				row.add(Root.COLUMN_DOCUMENT_ID, r.getString("documentId"));
				row.add(Root.COLUMN_TITLE, r.getString("title"));
				row.add(Root.COLUMN_SUMMARY, r.optString("summary", null));
				row.add(Root.COLUMN_FLAGS, flags);
				if (getContext() != null) {
					row.add(Root.COLUMN_ICON, getContext().getApplicationInfo().icon);
				}
			}
		} catch (JSONException e) {
			throw new FileNotFoundException(e.toString());
		}
		return c;
	}

	private void addDocument(MatrixCursor c, JSONObject d) throws JSONException {
		boolean dir = d.optBoolean("dir");
		boolean writable = d.optBoolean("writable");
		String name = d.getString("name");
		String mime = d.optString("mimeType", "");
		if (dir) {
			mime = Document.MIME_TYPE_DIR;
		} else if (mime.isEmpty()) {
			mime = mimeTypeOf(name);
		}
		int flags = 0;
		if (writable) {
			flags |= Document.FLAG_SUPPORTS_DELETE | Document.FLAG_SUPPORTS_RENAME;
			flags |= dir ? Document.FLAG_DIR_SUPPORTS_CREATE : Document.FLAG_SUPPORTS_WRITE;
		}
		MatrixCursor.RowBuilder row = c.newRow();
		row.add(Document.COLUMN_DOCUMENT_ID, d.getString("id"));
		row.add(Document.COLUMN_DISPLAY_NAME, name);
		row.add(Document.COLUMN_MIME_TYPE, mime);
		row.add(Document.COLUMN_SIZE, dir ? null : d.optLong("size"));
		row.add(Document.COLUMN_LAST_MODIFIED, d.has("modTime") ? d.optLong("modTime") : null);
		row.add(Document.COLUMN_FLAGS, flags);
	}

	private static String mimeTypeOf(String name) {
		int dot = name.lastIndexOf('.');
		if (dot >= 0) {
			String t = MimeTypeMap.getSingleton().getMimeTypeFromExtension(name.substring(dot + 1).toLowerCase());
			if (t != null) {
				return t;
			}
		}
		return "application/octet-stream";
	}

	private void ensureLoaded() throws FileNotFoundException {
		if (!Gio.loaded()) {
			throw new FileNotFoundException("the app is not running");
		}
	}

	@Override public Cursor queryDocument(String documentId, String[] projection) throws FileNotFoundException {
		ensureLoaded();
		MatrixCursor c = new MatrixCursor(projection != null ? projection : DOCUMENT_COLUMNS);
		try {
			addDocument(c, answer(nativeDocument(documentId)));
		} catch (JSONException e) {
			throw new FileNotFoundException(e.toString());
		}
		return c;
	}

	@Override public Cursor queryChildDocuments(String parentDocumentId, String[] projection, String sortOrder) throws FileNotFoundException {
		ensureLoaded();
		MatrixCursor c = new MatrixCursor(projection != null ? projection : DOCUMENT_COLUMNS);
		try {
			JSONObject a;
			try {
				a = answer(nativeChildren(parentDocumentId));
			} catch (FileNotFoundException e) {
				// The picker shows EXTRA_ERROR in the folder, where a thrown
				// error shows only "Content can't be loaded".
				Bundle extras = new Bundle();
				extras.putString(DocumentsContract.EXTRA_ERROR, e.getMessage());
				c.setExtras(extras);
				a = new JSONObject().put("children", new JSONArray());
			}
			JSONArray children = a.getJSONArray("children");
			for (int i = 0; i < children.length(); i++) {
				addDocument(c, children.getJSONObject(i));
			}
			if (a.optBoolean("loading")) {
				// The picker shows a spinner and queries again on the change
				// Go sends when the listing is ready.
				Bundle extras = new Bundle();
				extras.putBoolean(DocumentsContract.EXTRA_LOADING, true);
				c.setExtras(extras);
			}
		} catch (JSONException e) {
			throw new FileNotFoundException(e.toString());
		}
		if (getContext() != null) {
			c.setNotificationUri(getContext().getContentResolver(),
				DocumentsContract.buildChildDocumentsUri(authority, parentDocumentId));
		}
		return c;
	}

	@Override public ParcelFileDescriptor openDocument(String documentId, String mode, CancellationSignal signal) throws FileNotFoundException {
		ensureLoaded();
		final long handle;
		try {
			handle = answer(nativeOpen(documentId, mode)).getLong("handle");
		} catch (JSONException e) {
			throw new FileNotFoundException(e.toString());
		}
		// The proxy takes only the access bits; Go has the mode for truncate
		// and append.
		int access = ParcelFileDescriptor.parseMode(mode) & ParcelFileDescriptor.MODE_READ_WRITE;
		final HandlerThread thread = new HandlerThread("GioDocument");
		thread.start();
		StorageManager sm = (StorageManager)getContext().getSystemService(Context.STORAGE_SERVICE);
		try {
			return sm.openProxyFileDescriptor(access, new ProxyFileDescriptorCallback() {
				@Override public long onGetSize() throws ErrnoException {
					long n = nativeSize(handle);
					if (n < 0) {
						throw new ErrnoException("onGetSize", OsConstants.EIO);
					}
					return n;
				}

				@Override public int onRead(long offset, int size, byte[] data) throws ErrnoException {
					int n = nativeRead(handle, offset, size, data);
					if (n < 0) {
						throw new ErrnoException("onRead", OsConstants.EIO);
					}
					return n;
				}

				@Override public int onWrite(long offset, int size, byte[] data) throws ErrnoException {
					int n = nativeWrite(handle, offset, size, data);
					if (n < 0) {
						throw new ErrnoException("onWrite", OsConstants.EIO);
					}
					return n;
				}

				@Override public void onFsync() throws ErrnoException {
					if (nativeSync(handle) < 0) {
						throw new ErrnoException("onFsync", OsConstants.EIO);
					}
				}

				@Override public void onRelease() {
					nativeClose(handle);
					thread.quitSafely();
				}
			}, new Handler(thread.getLooper()));
		} catch (IOException e) {
			nativeClose(handle);
			thread.quitSafely();
			throw new FileNotFoundException(e.toString());
		}
	}

	@Override public String createDocument(String parentDocumentId, String mimeType, String displayName) throws FileNotFoundException {
		ensureLoaded();
		try {
			String id = answer(nativeCreate(parentDocumentId, displayName, Document.MIME_TYPE_DIR.equals(mimeType))).getString("id");
			childrenChanged(parentDocumentId);
			return id;
		} catch (JSONException e) {
			throw new FileNotFoundException(e.toString());
		}
	}

	@Override public void deleteDocument(String documentId) throws FileNotFoundException {
		ensureLoaded();
		answer(nativeDelete(documentId));
	}

	@Override public String renameDocument(String documentId, String displayName) throws FileNotFoundException {
		ensureLoaded();
		try {
			String id = answer(nativeRename(documentId, displayName)).getString("id");
			return id.equals(documentId) ? null : id;
		} catch (JSONException e) {
			throw new FileNotFoundException(e.toString());
		}
	}

	@Override public boolean isChildDocument(String parentDocumentId, String documentId) {
		return Gio.loaded() && nativeIsChild(parentDocumentId, documentId);
	}

	private void childrenChanged(String parentDocumentId) {
		if (getContext() != null) {
			childrenChanged(getContext(), parentDocumentId);
		}
	}

	// childrenChanged tells the system to list the directory again.
	static void childrenChanged(Context ctx, String parentDocumentId) {
		ctx.getContentResolver().notifyChange(
			DocumentsContract.buildChildDocumentsUri(authority(ctx), parentDocumentId), null);
	}

	static private native String nativeRoots();
	static private native String nativeDocument(String id);
	static private native String nativeChildren(String id);
	static private native String nativeOpen(String id, String mode);
	static private native long nativeSize(long handle);
	static private native int nativeRead(long handle, long offset, int size, byte[] data);
	static private native int nativeWrite(long handle, long offset, int size, byte[] data);
	static private native int nativeSync(long handle);
	static private native void nativeClose(long handle);
	static private native String nativeCreate(String parentId, String name, boolean dir);
	static private native String nativeDelete(String id);
	static private native String nativeRename(String id, String name);
	static private native boolean nativeIsChild(String parentId, String id);
}
