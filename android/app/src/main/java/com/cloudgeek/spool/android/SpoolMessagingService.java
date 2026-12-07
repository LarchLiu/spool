package com.cloudgeek.spool.android;

import com.google.firebase.messaging.FirebaseMessagingService;
import com.google.firebase.messaging.RemoteMessage;

public final class SpoolMessagingService extends FirebaseMessagingService {
    // Firebase delivers data messages by package. The saved route and key are
    // sufficient for cold-start delivery without initializing a Firebase app.
    @Override public void onMessageReceived(RemoteMessage message) { NativePush.receive(this, message.getData()); }
}
