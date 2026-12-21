package io.umbralink;

import android.app.Activity;
import android.content.pm.PackageManager;
import android.os.Build;
import android.os.Bundle;
import android.util.Log;

/**
 * Translucent trampoline activity that requests the runtime
 * POST_NOTIFICATIONS permission (Android 13+), so the foreground service's
 * persistent notification is actually visible.
 *
 * It is launched explicitly by UmbralinkForegroundService (from the app's
 * own DEX, where the full android.* method table is available) and finishes
 * immediately. The result is not needed: once the permission is granted,
 * the already-running foreground service's notification becomes visible.
 */
public class NotificationPermissionActivity extends Activity {
    private static final String TAG = "umbralink-perm";
    private static final String POST_NOTIFICATIONS = "android.permission.POST_NOTIFICATIONS";
    private static final int REQUEST_CODE = 1001;

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);

        try {
            if (Build.VERSION.SDK_INT >= 33
                    && checkSelfPermission(POST_NOTIFICATIONS)
                    != PackageManager.PERMISSION_GRANTED) {
                requestPermissions(new String[] { POST_NOTIFICATIONS }, REQUEST_CODE);

                Log.i(TAG, "requested POST_NOTIFICATIONS");
            }
        } catch (Throwable t) {
            Log.w(TAG, "permission request failed: " + t);
        }

        finish();
    }
}
