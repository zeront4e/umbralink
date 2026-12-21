package io.umbralink;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.Intent;
import android.content.pm.ServiceInfo;
import android.os.Binder;
import android.os.Build;
import android.os.IBinder;
import android.os.Process;
import android.util.Log;

import java.io.File;

/**
 * Foreground service that keeps the umbralink relay alive in the
 * background.
 *
 * Why this exists: without a foreground service the process is an ordinary
 * background app. As soon as the user switches to another app that uses the
 * tunnel (e.g. a browser), the OS -- especially under battery saver, OEM
 * power management, the freezer or memory pressure -- kills or freezes the
 * process within seconds, dropping the QUIC session and the local loopback
 * listeners. A foreground service elevates the process to
 * PROCESS_STATE_FOREGROUND, which the OS does not kill or freeze, and it
 * provides the persistent notification a VPN-style app is expected to show.
 *
 * The service is declared in AndroidManifest.xml with the specialUse
 * foreground-service type: the subtype &lt;property&gt; is in the source
 * manifest (required for targetSdk 34+), while the
 * android:foregroundServiceType attribute itself is injected into the
 * compiled binary manifest by tools/manifestpatch (the Fyne CLI's manifest
 * encoder predates the attribute). The type is also passed explicitly to
 * startForeground below (API 29+), so the start works even if the manifest
 * attribute is ever missing.
 *
 * The C bridge (internal/keepalive/keepalive_android.c) launches it with an
 * implicit action intent (ACTION_START / ACTION_STOP): the C side runs on a
 * manually-attached goroutine whose framework method tables are partial, so
 * all Android work happens here, in our own DEX (compiled and injected as
 * classes2.dex by build-android.sh), where the full android.* method table
 * is available.
 *
 * It is exported because the C side targets it by an implicit (action-only)
 * intent, which cannot resolve a non-exported component even within the same
 * app. The actions are private to this app, but exporting a service with an
 * intent filter would still let any app start it, so onStartCommand rejects
 * every caller whose uid is not the app's own (the C bridge runs under the
 * app uid; anything else, including the adb shell uid, is refused).
 */
public class UmbralinkForegroundService extends Service {
    public static final String ACTION_START = "io.umbralink.action.FOREGROUND_START";
    public static final String ACTION_STOP = "io.umbralink.action.FOREGROUND_STOP";
    public static final String EXTRA_STATUS = "io.umbralink.extra.STATUS";

    private static final String TAG = "umbralink-fgs";
    private static final String CHANNEL_ID = "umbralink-foreground";
    private static final int NOTIFICATION_ID = 1;
    private static final String PERMISSION_POST_NOTIFICATIONS =
            "android.permission.POST_NOTIFICATIONS";
    private static final String PERMISSION_ASKED_FILE = "umbralink-permission-asked";
    private static final String DEFAULT_STATUS = "Relay is active";

    @Override
    public void onCreate() {
        super.onCreate();

        try {
            ensureChannel();
        } catch (Throwable t) {
            Log.w(TAG, "ensureChannel: " + t);
        }
    }

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        // The service is exported (the C bridge targets it by an implicit,
        // action-only intent, which cannot resolve a non-exported component
        // even within the same app). Its intent extras carry the notification
        // text, and a stop action kills the relay's foreground elevation, so
        // a foreign app could forge the notification or DoS the tunnel. Only
        // the app itself (whose C bridge runs under the app's own uid) may
        // control it: reject every other caller, including the shell uid used
        // by `am start` from adb, and stop the service if it is running.
        if (Binder.getCallingUid() != Process.myUid()) {
            Log.w(TAG, "ignoring foreground service command from foreign caller (uid "
                    + Binder.getCallingUid() + ")");

            return START_NOT_STICKY;
        }

        String action = intent != null ? intent.getAction() : null;

        if (ACTION_STOP.equals(action)) {
            try {
                if (Build.VERSION.SDK_INT >= 24) {
                    stopForeground(STOP_FOREGROUND_REMOVE);
                } else {
                    stopForeground(true);
                }

                stopSelf();

                Log.i(TAG, "foreground service stopped");
            } catch (Throwable t) {
                Log.w(TAG, "stop: " + t);
            }

            return START_NOT_STICKY;
        }

        String status = intent != null ? intent.getStringExtra(EXTRA_STATUS) : null;

        if (status == null || status.length() == 0) {
            status = DEFAULT_STATUS;
        }

        Notification n = null;

        try {
            n = buildNotification(status);
        } catch (Throwable t) {
            Log.w(TAG, "buildNotification: " + t);
        }

        try {
            if (n == null) {
                // Without a notification the start would be rejected on
                // O+; do not half-run.
                stopSelf();

                return START_NOT_STICKY;
            }

            if (Build.VERSION.SDK_INT >= 29) {
                startForeground(NOTIFICATION_ID, n,
                        ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE);
            } else {
                startForeground(NOTIFICATION_ID, n);
            }

            Log.i(TAG, "foreground service started: " + status);
        } catch (Throwable t) {
            Log.w(TAG, "startForeground: " + t);
        }

        // Ask for the runtime notification permission (Android 13+) once,
        // so the persistent notification is actually visible.
        try {
            if (shouldAskNotificationPermission()) {
                Intent p = new Intent(this, NotificationPermissionActivity.class);

                p.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);

                startActivity(p);

                markNotificationPermissionAsked();

                Log.i(TAG, "notification permission trampoline launched");
            }
        } catch (Throwable t) {
            Log.w(TAG, "permission request: " + t);
        }

        return START_NOT_STICKY;
    }

    @Override
    public IBinder onBind(Intent intent) {
        return null;
    }

    /**
     * True when the POST_NOTIFICATIONS permission (Android 13+) is not
     * granted and we have not asked yet: the flag file records a previous
     * prompt, so a denial is not re-prompted. (The system's
     * shouldShowRequestPermissionRationale re-ask check is an Activity-only
     * API and is not available from a Service, so we ask at most once.)
     */
    private boolean shouldAskNotificationPermission() {
        if (Build.VERSION.SDK_INT < 33) {
            return false;
        }

        if (checkSelfPermission(PERMISSION_POST_NOTIFICATIONS)
                == android.content.pm.PackageManager.PERMISSION_GRANTED) {
            return false;
        }

        File asked = new File(getFilesDir(), PERMISSION_ASKED_FILE);

        return !asked.exists();
    }

    private void markNotificationPermissionAsked() {
        try {
            File f = new File(getFilesDir(), PERMISSION_ASKED_FILE);

            f.createNewFile();
        } catch (Throwable t) {
            // The flag is only there to avoid re-asking; ignore failures.
        }
    }

    private void ensureChannel() {
        if (Build.VERSION.SDK_INT < 26) {
            return;
        }

        NotificationManager nm = (NotificationManager) getSystemService(NOTIFICATION_SERVICE);

        if (nm == null || nm.getNotificationChannel(CHANNEL_ID) != null) {
            return;
        }

        NotificationChannel ch = new NotificationChannel(CHANNEL_ID, "umbralink relay",
                NotificationManager.IMPORTANCE_LOW);

        ch.setDescription("Keeps the umbralink background relay running");

        ch.setShowBadge(false);

        nm.createNotificationChannel(ch);
    }

    private Notification buildNotification(String status) {
        Notification.Builder b;

        if (Build.VERSION.SDK_INT >= 26) {
            b = new Notification.Builder(this, CHANNEL_ID);
        } else {
            b = new Notification.Builder(this);
        }

        b.setContentTitle("umbralink");
        b.setContentText(status);
        b.setSmallIcon(android.R.drawable.ic_dialog_info);
        b.setOngoing(true);
        b.setOnlyAlertOnce(true);
        b.setCategory(Notification.CATEGORY_SERVICE);
        b.setVisibility(Notification.VISIBILITY_PRIVATE);
        b.setPriority(Notification.PRIORITY_LOW);

        // Tapping the notification brings the app back.
        try {
            Intent launch = getPackageManager().getLaunchIntentForPackage(getPackageName());

            if (launch != null) {
                launch.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_SINGLE_TOP);

                int piFlags = PendingIntent.FLAG_UPDATE_CURRENT;

                // targetSdk 34+ requires an explicit mutability choice.
                if (Build.VERSION.SDK_INT >= 23) {
                    piFlags |= PendingIntent.FLAG_IMMUTABLE;
                }

                b.setContentIntent(PendingIntent.getActivity(this, 0, launch, piFlags));
            }
        } catch (Throwable t) {
            Log.w(TAG, "content intent: " + t);
        }

        return b.build();
    }
}
