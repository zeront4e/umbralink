package io.umbralink;

import android.content.ContentProvider;
import android.content.ContentValues;
import android.database.Cursor;
import android.database.MatrixCursor;
import android.net.Uri;
import android.os.ParcelFileDescriptor;
import android.provider.OpenableColumns;

import java.io.File;
import java.io.FileNotFoundException;
import java.util.List;
import java.util.regex.Pattern;

/**
 * Read-only provider for notification sound files. Android notification
 * channels store a content:// URI for their custom sound; the URI must remain
 * stable for the lifetime of the install. Only hash-named files inside the
 * app's private notification media directory are served.
 */
public class NotificationContentProvider extends ContentProvider {
    public static final String AUTHORITY = "io.umbralink.notify";
    private static final String ROOT_DIR = "umbralink-notify";
    private static final Pattern SAFE_SOUND = Pattern.compile("^[a-f0-9]{64}\\.(wav|ogg|mp3)$");

    @Override
    public boolean onCreate() {
        return true;
    }

    private File resolve(Uri uri) {
        if (uri == null) {
            return null;
        }
        List<String> segments = uri.getPathSegments();
        if (segments == null || segments.size() != 2 || !"sound".equals(segments.get(0))) {
            return null;
        }
        String name = segments.get(1);
        if (name == null || !SAFE_SOUND.matcher(name).matches()) {
            return null;
        }
        if (getContext() == null) {
            return null;
        }
        File root = new File(new File(getContext().getFilesDir(), ROOT_DIR), "sounds");
        return new File(root, name);
    }

    @Override
    public ParcelFileDescriptor openFile(Uri uri, String mode) throws FileNotFoundException {
        if (!"r".equals(mode)) {
            throw new SecurityException("read-only provider");
        }
        File f = resolve(uri);
        if (f == null || !f.isFile()) {
            throw new FileNotFoundException("notification sound not found");
        }
        return ParcelFileDescriptor.open(f, ParcelFileDescriptor.MODE_READ_ONLY);
    }

    @Override
    public String getType(Uri uri) {
        File f = resolve(uri);
        if (f == null) {
            return null;
        }
        String name = f.getName();
        if (name.endsWith(".wav")) {
            return "audio/wav";
        }
        if (name.endsWith(".ogg")) {
            return "audio/ogg";
        }
        if (name.endsWith(".mp3")) {
            return "audio/mpeg";
        }
        return "application/octet-stream";
    }

    @Override
    public Cursor query(Uri uri, String[] projection, String selection,
                        String[] selectionArgs, String sortOrder) {
        File f = resolve(uri);
        if (f == null || !f.isFile()) {
            return null;
        }
        String[] cols = projection;
        if (cols == null || cols.length == 0) {
            cols = new String[]{OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE};
        }
        MatrixCursor cursor = new MatrixCursor(cols, 1);
        Object[] row = new Object[cols.length];
        for (int i = 0; i < cols.length; i++) {
            if (OpenableColumns.DISPLAY_NAME.equals(cols[i])) {
                row[i] = f.getName();
            } else if (OpenableColumns.SIZE.equals(cols[i])) {
                row[i] = f.length();
            } else {
                row[i] = null;
            }
        }
        cursor.addRow(row);
        return cursor;
    }

    @Override
    public Uri insert(Uri uri, ContentValues values) {
        return null;
    }

    @Override
    public int delete(Uri uri, String selection, String[] selectionArgs) {
        return 0;
    }

    @Override
    public int update(Uri uri, ContentValues values, String selection, String[] selectionArgs) {
        return 0;
    }
}
