package io.umbralink;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;

/** Receives io.umbralink.action.NOTIFY broadcasts and posts the notification off the main thread. */
public class NotificationReceiver extends BroadcastReceiver {
    @Override
    public void onReceive(Context context, Intent intent) {
        if (intent == null || !"io.umbralink.action.NOTIFY".equals(intent.getAction())) {
            return;
        }

        // Decoding icon bitmaps and posting the notification must not block the
        // main thread (a slow decode on the UI thread can trigger an ANR while
        // the user is interacting with the notification shade).
        final PendingResult pending = goAsync();
        final Context appContext = context.getApplicationContext();
        final Intent copy = new Intent(intent);

        Thread worker = new Thread(new Runnable() {
            @Override
            public void run() {
                try {
                    NotificationPoster.post(appContext, copy);
                } finally {
                    pending.finish();
                }
            }
        }, "umbralink-notify");
        worker.start();
    }
}
