package com.cloudgeek.spool.android;

import com.google.firebase.messaging.FirebaseMessagingService;
import com.google.firebase.messaging.RemoteMessage;

// Firebase 25.0.1 仅向默认应用发送 onNewToken；本应用按服务器使用命名应用，
// 每次认证重校验通过 NativePush.Tokens.get 读取各自最新令牌，不能用无项目身份的回调覆盖它们。
@android.annotation.SuppressLint("MissingFirebaseInstanceTokenRefresh")
public final class SpoolMessagingService extends FirebaseMessagingService {
    // Firebase delivers data messages by package. The saved route and key are
    // sufficient for cold-start delivery without initializing a Firebase app.
    @Override public void onMessageReceived(RemoteMessage message) { NativePush.receive(this, message.getData()); }
}
