package io.umbralink;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.graphics.drawable.Icon;
import android.media.AudioAttributes;
import android.net.Uri;
import android.os.Build;
import android.util.Log;

import java.io.File;
import java.io.FileOutputStream;
import java.nio.charset.StandardCharsets;
import java.util.regex.Pattern;

/**
 * Shared implementation for NotificationReceiver and NotificationActivity.
 * Runs on the app's main thread with the full android.* method table.
 */
final class NotificationPoster {
    private static final String TAG = "umbralink-notify";
    private static final String ROOT_DIR = "umbralink-notify";
    private static final String AUTHORITY = "io.umbralink.notify";
    private static final String NOTIFICATION_TAG = "umbralink";
    private static final String DEFAULT_CHANNEL_ID = "umbralink-default";
    private static final String POST_NOTIFICATIONS = "android.permission.POST_NOTIFICATIONS";

    private static final Pattern SAFE_ICON = Pattern.compile("^[a-f0-9]{64}(\\.small)?\\.png$");
    private static final Pattern SAFE_SOUND = Pattern.compile("^[a-f0-9]{64}\\.(wav|ogg|mp3)$");
    private static final Pattern SAFE_MARKER = Pattern.compile("^[A-Za-z0-9._-]{1,128}$");
    private static final Pattern SAFE_ID = Pattern.compile("^[0-9]{1,10}$");

    private NotificationPoster() {
    }

    static void post(Context context, Intent intent) {
        File root = new File(context.getFilesDir(), ROOT_DIR);
        String markerName = intent.getStringExtra("marker");

        if (markerName != null && !SAFE_MARKER.matcher(markerName).matches()) {
            markerName = null;
        }

        try {
            if (Build.VERSION.SDK_INT >= 33 &&
                    context.checkSelfPermission(POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
                Log.w(TAG, "notification skipped: POST_NOTIFICATIONS permission not granted");
                writeMarker(root, markerName, "permission-denied");
                return;
            }

            NotificationManager mgr = (NotificationManager) context.getSystemService(Context.NOTIFICATION_SERVICE);
            if (mgr == null) {
                Log.w(TAG, "notification skipped: NotificationManager unavailable");
                writeMarker(root, markerName, "error:notification manager unavailable");
                return;
            }

            if (Build.VERSION.SDK_INT >= 24 && !mgr.areNotificationsEnabled()) {
                Log.w(TAG, "notification skipped: notifications are disabled for this app");
                writeMarker(root, markerName, "disabled");
                return;
            }

            String title = nonNull(intent.getStringExtra("title"));
            String message = nonNull(intent.getStringExtra("message"));
            int id = parseId(intent.getStringExtra("id"));

            String iconName = safeName(intent.getStringExtra("icon"), SAFE_ICON);
            String smallIconName = safeName(intent.getStringExtra("small_icon"), SAFE_ICON);
            String soundName = safeName(intent.getStringExtra("sound"), SAFE_SOUND);

            Bitmap largeBitmap = decodeIcon(root, iconName);
            Bitmap smallBitmap = decodeIcon(root, smallIconName);

            Notification.Builder builder;
            String soundUriStr = soundName == null ? null : "content://" + AUTHORITY + "/sound/" + soundName;

            if (Build.VERSION.SDK_INT >= 26) {
                String channelId;
                String channelName;

                if (soundName == null) {
                    channelId = DEFAULT_CHANNEL_ID;
                    channelName = "umbralink notifications";
                } else {
                    String shortHash = soundName.substring(0, Math.min(8, soundName.length()));
                    channelId = "umbralink-sound-" + shortHash;
                    channelName = "umbralink notifications (" + shortHash + ")";
                }

                NotificationChannel channel = new NotificationChannel(
                        channelId, channelName, NotificationManager.IMPORTANCE_HIGH);
                channel.setDescription("Notifications from umbralink");

                if (soundUriStr != null) {
                    Uri soundUri = Uri.parse(soundUriStr);
                    AudioAttributes attrs = new AudioAttributes.Builder()
                            .setUsage(AudioAttributes.USAGE_NOTIFICATION)
                            .setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION)
                            .build();
                    channel.setSound(soundUri, attrs);
                }

                mgr.createNotificationChannel(channel);
                builder = new Notification.Builder(context, channelId);
            } else {
                builder = new Notification.Builder(context);
                builder.setPriority(Notification.PRIORITY_HIGH);
                if (soundUriStr != null) {
                    builder.setSound(Uri.parse(soundUriStr));
                } else {
                    builder.setDefaults(Notification.DEFAULT_SOUND);
                }
            }

            builder.setContentTitle(title);
            builder.setContentText(message);
            builder.setStyle(new Notification.BigTextStyle().bigText(message));
            builder.setAutoCancel(true);
            builder.setShowWhen(true);
            builder.setWhen(System.currentTimeMillis());

            int fallbackIconRes = context.getApplicationInfo().icon;
            if (fallbackIconRes == 0) {
                fallbackIconRes = android.R.drawable.ic_dialog_info;
            }

            if (Build.VERSION.SDK_INT >= 23 && smallBitmap != null) {
                builder.setSmallIcon(Icon.createWithBitmap(smallBitmap));
            } else {
                builder.setSmallIcon(fallbackIconRes);
            }

            if (largeBitmap != null) {
                builder.setLargeIcon(largeBitmap);
            }

            String clickUrl = nonNull(intent.getStringExtra("url")).trim();
            Intent launch = null;

            if (isSafeClickUrl(clickUrl)) {
                try {
                    launch = new Intent(Intent.ACTION_VIEW, Uri.parse(clickUrl));
                    launch.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_CLEAR_TOP);
                } catch (Throwable t) {
                    Log.w(TAG, "could not build notification click intent", t);
                    launch = null;
                }
            }

            if (launch == null) {
                launch = context.getPackageManager().getLaunchIntentForPackage(context.getPackageName());
                if (launch != null) {
                    launch.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_CLEAR_TOP);
                }
            }

            if (launch != null) {
                int piFlags = PendingIntent.FLAG_UPDATE_CURRENT;
                if (Build.VERSION.SDK_INT >= 23) {
                    piFlags |= PendingIntent.FLAG_IMMUTABLE;
                }
                PendingIntent pi = PendingIntent.getActivity(context, id, launch, piFlags);
                builder.setContentIntent(pi);
            }

            mgr.notify(NOTIFICATION_TAG, id, builder.build());
            writeMarker(root, markerName, "ok");
        } catch (SecurityException e) {
            Log.w(TAG, "notification failed: security exception", e);
            writeMarker(root, markerName, "permission-denied");
        } catch (Throwable t) {
            Log.w(TAG, "notification failed", t);
            String detail = t.getMessage();
            if (detail == null) {
                detail = t.getClass().getSimpleName();
            }
            writeMarker(root, markerName, "error:" + detail);
        }
    }

    private static String nonNull(String s) {
        return s == null ? "" : s;
    }

    private static boolean isSafeClickUrl(String raw) {
        if (raw.isEmpty() || raw.length() > 2048) {
            return false;
        }
        for (int i = 0; i < raw.length(); i++) {
            char c = raw.charAt(i);
            if (c <= 0x20 || c == 0x7f) {
                return false;
            }
        }
        Uri uri;
        try {
            uri = Uri.parse(raw);
        } catch (Throwable t) {
            return false;
        }
        String scheme = uri.getScheme();
        if (scheme == null || scheme.isEmpty()) {
            return false;
        }
        scheme = scheme.toLowerCase();
        if (scheme.equals("javascript") || scheme.equals("data") || scheme.equals("file")
                || scheme.equals("vbscript") || scheme.equals("intent")) {
            return false;
        }
        if ((scheme.equals("http") || scheme.equals("https"))
                && (uri.getHost() == null || uri.getHost().isEmpty())) {
            return false;
        }
        return true;
    }

    private static String safeName(String name, Pattern pattern) {
        if (name == null || name.isEmpty()) {
            return null;
        }
        if (!pattern.matcher(name).matches()) {
            Log.w(TAG, "ignoring unsafe media filename");
            return null;
        }
        return name;
    }

    private static int parseId(String raw) {
        if (raw != null && SAFE_ID.matcher(raw).matches()) {
            try {
                int id = Integer.parseInt(raw);
                if (id > 0) {
                    return id;
                }
            } catch (NumberFormatException ignored) {
            }
        }
        return (int) (System.currentTimeMillis() & 0x3fffffff) + 1;
    }

    private static Bitmap decodeIcon(File root, String name) {
        if (name == null) {
            return null;
        }
        File f = new File(new File(root, "icons"), name);
        if (!f.isFile()) {
            return null;
        }
        try {
            return BitmapFactory.decodeFile(f.getAbsolutePath());
        } catch (Throwable t) {
            Log.w(TAG, "could not decode notification icon", t);
            return null;
        }
    }

    private static void writeMarker(File root, String name, String value) {
        if (name == null || !SAFE_MARKER.matcher(name).matches()) {
            return;
        }
        File dir = new File(root, "markers");
        if (!dir.exists() && !dir.mkdirs()) {
            return;
        }
        File target = new File(dir, name);
        File tmp = new File(dir, name + ".tmp");
        try {
            FileOutputStream out = new FileOutputStream(tmp);
            try {
                out.write(value.getBytes(StandardCharsets.UTF_8));
                out.flush();
            } finally {
                out.close();
            }
            if (!tmp.renameTo(target)) {
                target.delete();
                if (!tmp.renameTo(target)) {
                    Log.w(TAG, "could not write notification marker");
                }
            }
        } catch (Throwable t) {
            Log.w(TAG, "could not write notification marker", t);
        }
    }
}
