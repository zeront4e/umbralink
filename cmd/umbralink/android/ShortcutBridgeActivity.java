package io.umbralink;

import android.app.Activity;
import android.app.PendingIntent;
import android.content.BroadcastReceiver;
import android.content.ComponentName;
import android.content.Context;
import android.content.Intent;
import android.graphics.BitmapFactory;
import android.graphics.drawable.Icon;
import android.os.Binder;
import android.os.Build;
import android.os.Bundle;
import android.os.Process;
import android.util.Log;

import java.io.File;
import java.io.FileOutputStream;
import java.nio.charset.StandardCharsets;
import java.util.Collections;

/**
 * Java-side entry point for creating and removing pinned launcher shortcuts.
 * It runs on the main thread with the full android.* method table; the C
 * bridge can only launch this activity with an action intent.
 */
public class ShortcutBridgeActivity extends Activity {
    public static final String ACTION_BRIDGE = "io.umbralink.action.SHORTCUT";
    public static final String EXTRA_CMD = "io.umbralink.extra.SHORTCUT_CMD";
    public static final String EXTRA_ID = "io.umbralink.extra.SHORTCUT_ID";
    public static final String EXTRA_LABEL = "io.umbralink.extra.SHORTCUT_LABEL";
    public static final String EXTRA_ICON = "io.umbralink.extra.SHORTCUT_ICON";
    public static final String EXTRA_PROFILE = "io.umbralink.extra.PROFILE";

    private static final String TAG = "umbralink-shortcut";

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);

        if (Binder.getCallingUid() != Process.myUid()) {
            finish();
            return;
        }

        Intent in = getIntent();
        String cmd = in != null ? in.getStringExtra(EXTRA_CMD) : null;
        String id = in != null ? in.getStringExtra(EXTRA_ID) : null;
        String label = in != null ? in.getStringExtra(EXTRA_LABEL) : null;
        String iconPath = in != null ? in.getStringExtra(EXTRA_ICON) : null;
        String profile = in != null ? in.getStringExtra(EXTRA_PROFILE) : null;

        try {
            if ("remove".equals(cmd)) {
                removeShortcut(profile, id);
            } else if ("pin".equals(cmd)) {
                pinShortcut(profile, id, label, iconPath);
            }
        } catch (Throwable t) {
            Log.w(TAG, "shortcut bridge: " + t);
            writeStatus(profile, id, "failed");
        }

        finish();
    }

    private void pinShortcut(String profile, String id, String label, String iconPath) {
        if (profile == null || id == null || label == null || label.isEmpty()) {
            return;
        }

        if (Build.VERSION.SDK_INT < 26) {
            writeStatus(profile, id, "unsupported");
            return;
        }

        android.content.pm.ShortcutManager manager = getSystemService(android.content.pm.ShortcutManager.class);
        if (manager == null || !manager.isRequestPinShortcutSupported()) {
            writeStatus(profile, id, "unsupported");
            return;
        }

        Intent launch = new Intent(this, ShortcutLaunchActivity.class);
        launch.setAction(ShortcutLaunchActivity.ACTION_LAUNCH);
        launch.putExtra(ShortcutLaunchActivity.EXTRA_ID, id);
        launch.putExtra(ShortcutLaunchActivity.EXTRA_PROFILE, profile);

        android.content.pm.ShortcutInfo.Builder builder =
                new android.content.pm.ShortcutInfo.Builder(this, id)
                        .setShortLabel(label)
                        .setLongLabel(label)
                        .setIntent(launch);

        if (iconPath != null && iconPath.length() > 0) {
            android.graphics.Bitmap bmp = BitmapFactory.decodeFile(iconPath);
            if (bmp != null) {
                builder.setIcon(Icon.createWithBitmap(bmp));
            }
        }

        Intent callbackIntent = new Intent(this, ShortcutPinReceiver.class);
        callbackIntent.putExtra(EXTRA_ID, id);
        callbackIntent.putExtra(EXTRA_PROFILE, profile);
        PendingIntent callback = PendingIntent.getBroadcast(this, id.hashCode(), callbackIntent,
                PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE);

        writeStatus(profile, id, "requested");
        if (!manager.requestPinShortcut(builder.build(), callback.getIntentSender())) {
            writeStatus(profile, id, "unsupported");
        }
    }

    private void removeShortcut(String profile, String id) {
        if (profile == null || id == null) {
            return;
        }

        if (Build.VERSION.SDK_INT >= 26) {
            android.content.pm.ShortcutManager manager = getSystemService(android.content.pm.ShortcutManager.class);
            if (manager != null) {
                // Disabling removes the pinned copy on compliant launchers and
                // leaves a rate-limit marker so the id cannot be abused.
                manager.disableShortcuts(Collections.singletonList(id), "Removed in umbralink");
                manager.removeDynamicShortcuts(Collections.singletonList(id));
            }
        }

        writeStatus(profile, id, "removed");
    }

    static void writeStatus(String profile, String id, String value) {
        if (profile == null || id == null) {
            return;
        }

        try {
            File dir = new File(profile, "shortcut-status");
            if (!dir.mkdirs() && !dir.isDirectory()) {
                return;
            }

            File target = new File(dir, id);
            try (FileOutputStream out = new FileOutputStream(target)) {
                out.write(value.getBytes(StandardCharsets.UTF_8));
            }
        } catch (Throwable t) {
            Log.w(TAG, "could not write shortcut status: " + t);
        }
    }

    /** Receives the launcher's confirmation or cancellation of a pin request. */
    public static class ShortcutPinReceiver extends BroadcastReceiver {
        @Override
        public void onReceive(Context context, Intent intent) {
            if (intent == null) {
                return;
            }

            String id = intent.getStringExtra(EXTRA_ID);
            String profile = intent.getStringExtra(EXTRA_PROFILE);
            boolean pinned = getResultCode() == RESULT_OK;
            writeStatus(profile, id, pinned ? "pinned" : "cancelled");
        }
    }
}
