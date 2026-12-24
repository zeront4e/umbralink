package io.umbralink;

import android.app.Activity;
import android.content.Intent;
import android.os.Bundle;
import android.util.Log;

import java.io.File;
import java.io.FileOutputStream;

/**
 * Entry point of a pinned service shortcut. A launcher starts this exported
 * activity with an explicit intent containing the opaque shortcut id and the
 * client profile path. The activity records the request in the app-private
 * queue and brings the Fyne activity forward. Go consumes the queue once the
 * app is running (also when it was already in the background).
 *
 * The activity is exported because launchers run under a different uid. It
 * has no intent filter, so web pages cannot reach it, and the id is only a
 * lookup key: the URI to open remains in the private shortcut store.
 */
public class ShortcutLaunchActivity extends Activity {
    public static final String ACTION_LAUNCH = "io.umbralink.action.SHORTCUT_LAUNCH";
    public static final String EXTRA_ID = "io.umbralink.extra.SHORTCUT_ID";
    public static final String EXTRA_PROFILE = "io.umbralink.extra.PROFILE";

    private static final String TAG = "umbralink-shortcut";

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);

        Intent in = getIntent();
        String id = in != null ? in.getStringExtra(EXTRA_ID) : null;
        String profile = in != null ? in.getStringExtra(EXTRA_PROFILE) : null;

        if (in != null && ACTION_LAUNCH.equals(in.getAction()) && validId(id) && validProfile(profile)) {
            try {
                File dir = new File(profile, "shortcut-launch");
                if (dir.mkdirs() || dir.isDirectory()) {
                    File target = new File(dir, id);
                    try (FileOutputStream out = new FileOutputStream(target)) {
                        out.write('1');
                    }
                }
            } catch (Throwable t) {
                Log.w(TAG, "could not queue shortcut launch: " + t);
            }
        }

        try {
            Intent main = new Intent();
            main.setClassName(getPackageName(), "org.golang.app.GoNativeActivity");
            main.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_CLEAR_TOP | Intent.FLAG_ACTIVITY_SINGLE_TOP);
            startActivity(main);
        } catch (Throwable t) {
            Log.w(TAG, "could not bring umbralink forward: " + t);
        }

        finish();
    }

    private boolean validProfile(String profile) {
        if (profile == null || profile.length() == 0) {
            return false;
        }

        try {
            File base = getFilesDir().getCanonicalFile();
            File candidate = new File(profile).getCanonicalFile();
            String prefix = base.getPath() + File.separator;
            return candidate.getPath().startsWith(prefix);
        } catch (Throwable t) {
            return false;
        }
    }

    private static boolean validId(String id) {
        if (id == null || id.length() != 32) {
            return false;
        }

        for (int i = 0; i < id.length(); i++) {
            char c = id.charAt(i);
            if (!((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f'))) {
                return false;
            }
        }

        return true;
    }
}
