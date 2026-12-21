package io.umbralink;

import android.app.Activity;
import android.content.Intent;
import android.os.Binder;
import android.os.Build;
import android.os.Bundle;
import android.os.Process;
import android.util.Log;

/**
 * Trampoline that starts or stops the umbralink foreground service.
 *
 * The C bridge (internal/keepalive/keepalive_android.c) launches this activity
 * with an implicit action intent via Context.startActivity(Intent) +
 * FLAG_ACTIVITY_NEW_TASK. That is the only set of framework calls verified to
 * resolve on a manually-attached JNI goroutine: the partial android.* method
 * tables on such a goroutine miss Context.startForegroundService and
 * Context.startService, so the C side cannot start the service directly (see
 * AGENTS.md "Android device gotchas").
 *
 * Running here -- on the app's main thread with the full android.* method
 * table -- the real startForegroundService/stopService calls succeed. The
 * service is targeted with an explicit component intent, so it does not need
 * an intent filter or to be exported.
 *
 * The activity is transparent, renders nothing, and finishes immediately after
 * handing the work to the service.
 *
 * NOTE: it must come before GoNativeActivity in AndroidManifest.xml -- the
 * Fyne mobile packager reads the LAST <activity> element and requires it to be
 * GoNativeActivity.
 */
public class FgsBridgeActivity extends Activity {
    // The private action the C bridge launches this activity with.
    public static final String ACTION_FGS = "io.umbralink.action.FGS";

    // Extra keys/values carried on the launch intent.
    public static final String EXTRA_CMD = "io.umbralink.extra.CMD";
    public static final String CMD_START = "start";
    public static final String CMD_STOP = "stop";

    private static final String TAG = "umbralink-fgs";

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);

        // This activity is exported (the C bridge starts it by an implicit,
        // action-only intent, which cannot resolve a non-exported component
        // even within the same app). The extras carried on that intent decide
        // whether the relay's foreground service is started or stopped, so a
        // foreign app launching the activity could forge the notification
        // text or kill the service. Only the app itself (whose C bridge runs
        // under the app's own uid) may use it: reject every other caller,
        // including the shell uid used by `am start` from adb.
        if (Binder.getCallingUid() != Process.myUid()) {
            Log.w(TAG, "ignoring foreground service request from foreign caller (uid "
                    + Binder.getCallingUid() + ")");

            finish();

            return;
        }

        Intent in = getIntent();

        String cmd = in != null ? in.getStringExtra(EXTRA_CMD) : null;
        String status = in != null ? in.getStringExtra(UmbralinkForegroundService.EXTRA_STATUS) : null;

        try {
            if (CMD_STOP.equals(cmd)) {
                stopService(new Intent(this, UmbralinkForegroundService.class));

                Log.i(TAG, "foreground service stop requested via trampoline");
            } else {
                Intent svc = new Intent(this, UmbralinkForegroundService.class);

                // The service's start branch keys off ACTION_START (anything
                // that is not ACTION_STOP starts).
                svc.setAction(UmbralinkForegroundService.ACTION_START);

                if (status != null && status.length() > 0) {
                    svc.putExtra(UmbralinkForegroundService.EXTRA_STATUS, status);
                }

                // A foreground-service start must use startForegroundService
                // on API 26+ so the system knows a foreground is coming.
                if (Build.VERSION.SDK_INT >= 26) {
                    startForegroundService(svc);
                } else {
                    startService(svc);
                }

                Log.i(TAG, "foreground service start requested via trampoline: " + status);
            }
        } catch (Throwable t) {
            Log.w(TAG, "trampoline: " + t);
        }

        finish();
    }
}
