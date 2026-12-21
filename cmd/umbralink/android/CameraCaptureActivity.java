package io.umbralink;

import android.app.Activity;
import android.content.ClipData;
import android.content.ContentValues;
import android.content.Intent;
import android.graphics.Bitmap;
import android.net.Uri;
import android.os.Binder;
import android.os.Bundle;
import android.os.Process;
import android.provider.MediaStore;
import android.util.Log;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.InputStream;
import java.io.OutputStream;

/**
 * Trampoline activity that receives the system camera's capture result.
 *
 * Why this exists: Samsung's camera, when launched with the
 * android.media.action.IMAGE_CAPTURE action, enters "attach mode" — it keeps
 * the captured JPEG in memory and, on the confirm (OK) button, hands the image
 * back to the caller through the activity *result* (setResult + finish). It
 * never writes the image to the EXTRA_OUTPUT Uri or to disk. The only way to
 * receive the image is to launch the camera with startActivityForResult and
 * handle the result, which requires an activity inside our own app.
 *
 * The Fyne mobile packager does not compile custom Java (it embeds a fixed
 * pre-built classes.dex), so this class is compiled separately and injected as
 * classes2.dex by build-android.sh.
 *
 * Flow: onCreate reads the "output" extra (the destination file path) —
 * validating the caller (only the app's own uid) and the path (must resolve
 * inside the app's private files/cache dir; see isInsideAppStorage) — creates
 * a MediaStore item the camera can use as EXTRA_OUTPUT, and launches the system
 * camera. onActivityResult receives the image (from the result Uri, the
 * EXTRA_OUTPUT Uri, or the MediaStore item, in that order) and writes the JPEG
 * bytes to the output path. The native side (keepalive_android.c) launches this
 * activity and polls the output path for the result.
 *
 * On every exit the activity writes a small done marker file
 * (output path + ".done") — after the JPEG on a capture, and on its own when
 * the user canceled or the launch failed. The native poll watches the marker
 * so a cancel returns immediately instead of waiting out the timeout. The
 * marker is written AFTER the image (and the image write is flushed+closed
 * first), so a marker with an existing image always means a complete file.
 */
public class CameraCaptureActivity extends Activity {

    private static final String TAG = "umbralink-cam";

    private static final int REQ_CAPTURE = 0x01;
    private static final String EXTRA_OUTPUT_PATH = "output";
    private static final int MIN_IMAGE_BYTES = 100;

    private String outputPath;

    private Uri itemUri;

    /* Guards the done-marker file: it is written exactly once, on the first
     * exit path that reaches it (onActivityResult, a launch failure, or
     * onDestroy as the last resort). */
    private boolean doneWritten = false;

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);

        // This activity is exported (the C bridge starts it by an implicit,
        // action-only intent, which cannot resolve a non-exported component
        // even within the same app). The "output" extra names the file the
        // captured JPEG is written to with the app's own uid, so a foreign
        // app could start it with a crafted path and overwrite the app's own
        // data files. Only the app itself (whose C bridge runs under the
        // app's own uid) may use it; any other caller — including the shell
        // uid used by `am start` from adb — is refused outright, without
        // writing the image or the done marker (the native side then degrades
        // to its capture timeout, which is the designed backstop).
        if (Binder.getCallingUid() != Process.myUid()) {
            Log.w(TAG, "ignoring camera capture request from foreign caller (uid "
                    + Binder.getCallingUid() + ")");

            finish();

            return;
        }

        String requested = getIntent().getStringExtra(EXTRA_OUTPUT_PATH);

        Log.i(TAG, "trampoline onCreate output=" + requested);

        if (requested == null) {
            Log.e(TAG, "no output extra; finishing");

            finish();

            return;
        }

        // Defense in depth even for the app's own caller: the destination must
        // resolve strictly inside one of the app's private directories, never
        // an arbitrary path (see isInsideAppStorage).
        if (!isInsideAppStorage(requested)) {
            Log.w(TAG, "refusing output path outside the app's private storage: " + requested);

            finish();

            return;
        }

        // From here on only the validated, canonical path is used.
        try {
            outputPath = new File(requested).getCanonicalPath();
        } catch (Exception exception) {
            Log.w(TAG, "cannot canonicalize output path: " + exception);

            finish();

            return;
        }

        // Best-effort: create a MediaStore item the camera can write to. The
        // item is only a fallback / non-attach-mode target; in attach mode the
        // camera delivers the image via the result instead.
        try {
            ContentValues contentValues = new ContentValues();
            
            contentValues.put("relative_path", "Pictures/umbralink");
            contentValues.put("mime_type", "image/jpeg");
            
            itemUri = getContentResolver().insert(MediaStore.Images.Media.EXTERNAL_CONTENT_URI, contentValues);
            
            Log.i(TAG, "MediaStore item inserted: " + itemUri);
        } catch (Exception exception) {
            Log.w(TAG, "could not insert MediaStore item: " + exception);
        }

        Intent captureIntent = new Intent(MediaStore.ACTION_IMAGE_CAPTURE);

        if (itemUri != null) {
            captureIntent.putExtra(MediaStore.EXTRA_OUTPUT, itemUri);

            // The URI permission grant reaches the intent's clip-data Uris
            // (not its EXTRAs), so the item must be in clip data for the camera
            // to be able to open it for writing.
            captureIntent.setClipData(ClipData.newRawUri("umbralink capture", itemUri));
            
            captureIntent.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION | Intent.FLAG_GRANT_WRITE_URI_PERMISSION);
        }

        try {
            startActivityForResult(captureIntent, REQ_CAPTURE);

            Log.i(TAG, "camera capture launched (startActivityForResult)");
        } catch (Exception exception) {
            Log.e(TAG, "could not launch camera: " + exception);

            writeDone("canceled");

            deleteItem();

            finish();
        }
    }

    @Override
    protected void onActivityResult(int requestCode, int resultCode, Intent data) {
        super.onActivityResult(requestCode, resultCode, data);

        Log.i(TAG, "onActivityResult req=" + requestCode + " resultCode=" + resultCode);

        logResult(data);

        boolean ok = false;

        if (data != null) {
            // Candidate image sources, in priority order: the EXTRA_OUTPUT the
            // camera reports back, the intent's data Uri, and our own item.
            ok = tryReadUri(data.getParcelableExtra(MediaStore.EXTRA_OUTPUT));

            if (!ok) {
                ok = tryReadUri(data.getData());
            }

            if (!ok) {
                ok = tryReadUri(itemUri);
            }
        }

        if (!ok && itemUri != null) {
            // Non-attach-mode cameras may write straight to EXTRA_OUTPUT.
            ok = tryReadUri(itemUri);
        }

        // Last resort: some camera apps return only a thumbnail bitmap.
        if (!ok && data != null) {
            ok = tryBitmap(data.getParcelableExtra("data"));
        }

        if (ok) {
            Log.i(TAG, "capture written to " + outputPath);
        } else {
            Log.e(TAG, "no image found in the camera result");
        }

        /* Written after the JPEG (flushed+closed inside writeBytes), so the
         * native side never sees the marker for an incomplete image. */
        writeDone(ok ? "captured" : "canceled");

        deleteItem();

        finish();
    }

    /* Last-resort marker for exits that never ran onActivityResult (e.g. the
     * system tore the activity down while the camera was open). No-op when a
     * result path already wrote the marker. */
    @Override
    protected void onDestroy() {
        super.onDestroy();

        writeDone("canceled");

        deleteItem();
    }

    /** 
     * Log the full shape of the camera result so the first on-device run
     * reveals exactly where the image is carried. 
     */
    private void logResult(Intent dataIntent) {
        if (dataIntent == null) {
            Log.i(TAG, "result data = null");

            return;
        }

        Uri dataUri = dataIntent.getData();

        Log.i(TAG, "dataIntent.getData() = " + dataUri + (dataUri != null ? " scheme=" + dataUri.getScheme() : ""));

        try {
            Uri parcelableUri = dataIntent.getParcelableExtra(MediaStore.EXTRA_OUTPUT);

            Log.i(TAG, "dataIntent.getParcelableExtra(EXTRA_OUTPUT) = " + parcelableUri + (parcelableUri != null ? " scheme=" + parcelableUri.getScheme() : ""));
        } catch (Exception exception) {
            Log.w(TAG, "getParcelableExtra(EXTRA_OUTPUT) failed: " + exception);
        }

        try {
            Bitmap parcelableBitmap = dataIntent.getParcelableExtra("data");

            Log.i(TAG, "dataIntent.getParcelableExtra(\"data\") bitmap = " + parcelableBitmap + (parcelableBitmap != null ? " " + parcelableBitmap.getWidth() + "x" + parcelableBitmap.getHeight() : ""));
        } catch (Exception exception) {
            Log.w(TAG, "getParcelableExtra(\"data\") failed: " + exception);
        }

        try {
            Bundle extrasBundle = dataIntent.getExtras();

            if (extrasBundle != null) {
                Log.i(TAG, "result extra keys = " + extrasBundle.keySet());
            } else {
                Log.i(TAG, "result extras = null");
            }
        } catch (Exception ignored) {

        }
    }

    /** 
     * Read a content:// or file:// Uri into bytes and, if it is a plausible
     * JPEG, write it to the output path. Returns true on success. 
     */
    private boolean tryReadUri(Uri uri) {
        if (uri == null) {
            return false;
        }

        Log.i(TAG, "tryReadUri " + uri + " scheme=" + uri.getScheme());

        try {
            InputStream inputStream;

            if ("file".equalsIgnoreCase(uri.getScheme())) {
                inputStream = new FileInputStream(new File(uri.getPath()));
            } else {
                inputStream = getContentResolver().openInputStream(uri);
            }

            if (inputStream == null) {
                Log.w(TAG, "no input stream for " + uri);

                return false;
            }

            byte[] bytes = readAll(inputStream);

            inputStream.close();

            if (bytes == null || bytes.length < MIN_IMAGE_BYTES) {
                Log.w(TAG, "image too small (" + (bytes == null ? -1 : bytes.length) + " bytes) for " + uri);

                return false;
            }

            writeBytes(bytes);

            return true;
        } catch (Exception exception) {
            Log.w(TAG, "tryReadUri " + uri + " failed: " + exception);

            return false;
        }
    }

    /** 
     * Encode a bitmap (e.g. a thumbnail the camera returned) as a JPEG and
     * write it to the output path. Returns true on success. 
     */
    private boolean tryBitmap(Bitmap bitmap) {
        if (bitmap == null) {
            return false;
        }

        Log.i(TAG, "tryBitmap " + bitmap.getWidth() + "x" + bitmap.getHeight());

        try {
            ByteArrayOutputStream byteArrayOutputStream = new ByteArrayOutputStream();

            bitmap.compress(Bitmap.CompressFormat.JPEG, 90, byteArrayOutputStream);
            
            byte[] bytes = byteArrayOutputStream.toByteArray();

            if (bytes.length < MIN_IMAGE_BYTES) {
                Log.w(TAG, "bitmap too small (" + bytes.length + " bytes)");

                return false;
            }

            writeBytes(bytes);

            return true;
        } catch (Exception exception) {
            Log.w(TAG, "tryBitmap failed: " + exception);

            return false;
        }
    }

    private void writeBytes(byte[] bytes) throws Exception {
        File parent = new File(outputPath).getAbsoluteFile().getParentFile();

        if (parent != null && !parent.exists()) {
            parent.mkdirs();
        }

        OutputStream outputStream = new FileOutputStream(outputPath);
        
        outputStream.write(bytes);
        outputStream.flush();
        outputStream.close();

        Log.i(TAG, "wrote " + bytes.length + " bytes to " + outputPath);
    }

    private byte[] readAll(InputStream inputStream) throws Exception {
        ByteArrayOutputStream byteArrayOutputStream = new ByteArrayOutputStream();
        
        byte[] buffer = new byte[8192];
        
        int readBytes;

        while ((readBytes = inputStream.read(buffer)) != -1) {
            byteArrayOutputStream.write(buffer, 0, readBytes);
        }

        return byteArrayOutputStream.toByteArray();
    }

    /**
     * True when the path, after resolving relative components, lies strictly
     * inside one of the app's private directories (files or cache) — the only
     * places the app owns on the shared /data partition.
     */
    private boolean isInsideAppStorage(String path) {
        try {
            String resolved = new File(path).getCanonicalPath();

            return isStrictlyInside(resolved, getFilesDir()) || isStrictlyInside(resolved, getCacheDir());
        } catch (Exception exception) {
            Log.w(TAG, "cannot resolve output path: " + exception);

            return false;
        }
    }

    // Strict containment against the canonical directory path: the canonical
    // path collapses ".." and resolves symlinks, so containment cannot be
    // escaped by either.
    private boolean isStrictlyInside(String path, File dir) {
        if (dir == null) {
            return false;
        }

        try {
            return path.startsWith(dir.getCanonicalPath() + File.separator);
        } catch (Exception exception) {
            return false;
        }
    }

    /**
     * Write the done marker (output path + ".done") exactly once. Best effort:
     * a failure here only costs the early-cancel fast path, not the capture.
     */
    private void writeDone(String status) {
        if (outputPath == null || doneWritten) {
            return;
        }

        doneWritten = true;

        try {
            FileOutputStream doneStream = new FileOutputStream(outputPath + ".done");

            doneStream.write(status.getBytes("UTF-8"));
            doneStream.close();

            Log.i(TAG, "done marker written: " + status);
        } catch (Exception exception) {
            Log.w(TAG, "could not write done marker: " + exception);
        }
    }

    private void deleteItem() {
        if (itemUri == null) {
            return;
        }

        Uri uri = itemUri;

        itemUri = null;

        try {
            getContentResolver().delete(uri, null, null);

            Log.i(TAG, "deleted MediaStore item " + uri);
        } catch (Exception exception) {
            Log.w(TAG, "could not delete MediaStore item: " + exception);
        }
    }
}
