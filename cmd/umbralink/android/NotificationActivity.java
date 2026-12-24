package io.umbralink;

import android.app.Activity;
import android.content.Context;
import android.content.Intent;
import android.os.Bundle;

/**
 * Fallback trampoline used when Context.sendBroadcast does not resolve on the
 * attached JNI thread. Finishes immediately after handing the post off to a
 * worker thread.
 */
public class NotificationActivity extends Activity {
    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        final Intent intent = getIntent();
        if (intent != null && "io.umbralink.action.NOTIFY".equals(intent.getAction())) {
            final Context appContext = getApplicationContext();
            final Intent copy = new Intent(intent);
            Thread worker = new Thread(new Runnable() {
                @Override
                public void run() {
                    NotificationPoster.post(appContext, copy);
                }
            }, "umbralink-notify");
            worker.start();
        }
        finish();
    }
}
