package com.cloudgeek.spool.android;

import android.os.Handler;
import android.os.Looper;
import java.nio.charset.StandardCharsets;
import java.util.Arrays;
import java.util.concurrent.Executor;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import org.json.JSONObject;

/** 远程会话独立于窗口；重建只交接协议状态，不保留 Surface、解码器或 Activity。 */
final class NativeDesktopSession implements AutoCloseable {
    private final Handler main = new Handler(Looper.getMainLooper());
    final Executor io;
    final NativeDesktopConnection connection;
    private final ExecutorService ownedWorker;
    private final AutoCloseable lease;
    private volatile NativeDesktopConnection.Events attached;
    private volatile boolean closed;
    private byte[] hello;
    private String failure = "Desktop connection ended";
    private final Runnable handoffTimeout = this::close;

    NativeDesktopSession(NativeDesktopConnection.Transport transport, Executor io) {
        this(transport, io, null, null);
    }

    NativeDesktopSession(NativeDesktopConnection.Transport transport, AutoCloseable lease) {
        this(transport, Executors.newSingleThreadExecutor(), lease);
    }

    NativeDesktopSession(NativeDesktopConnection.Transport transport, ExecutorService worker, AutoCloseable lease) {
        this(transport, worker, worker, lease);
    }

    private NativeDesktopSession(NativeDesktopConnection.Transport transport, Executor io,
                                 ExecutorService ownedWorker, AutoCloseable lease) {
        this.io = io; this.ownedWorker = ownedWorker; this.lease = lease;
        connection = new NativeDesktopConnection(transport, io, main, new NativeDesktopConnection.Events() {
            @Override public void message(byte[] data, boolean binary) {
                if (closed) return;
                boolean layout = false;
                if (!binary) {
                    try {
                        if (data.length > 6 * (1 << 20) + 128) throw new IllegalArgumentException("Desktop message too large");
                        JSONObject message = new JSONObject(new String(data, StandardCharsets.UTF_8));
                        if (message.optString("t").equals("ping")) {
                            connection.send("po," + message.getLong("s")); return;
                        }
                        if (message.optString("t").equals("close")) { failed("Desktop connection ended"); return; }
                        if (message.optString("t").equals("hello")) {
                            new NativeDesktopProtocol.Layout(message);
                            layout = true;
                        }
                    } catch (Exception error) { failed("Could not decode desktop video"); return; }
                }
                synchronized (NativeDesktopSession.this) {
                    if (closed) return;
                    if (layout) hello = Arrays.copyOf(data, data.length);
                    NativeDesktopConnection.Events target = attached;
                    if (target != null) target.message(data, binary);
                }
            }
            @Override public void failed(String reason) {
                if (closed) return;
                failure = reason;
                NativeDesktopConnection.Events target = attached;
                close();
                if (target != null) main.post(() -> target.failed(reason));
            }
        });
    }

    void attach(NativeDesktopConnection.Events target) {
        main.removeCallbacks(handoffTimeout);
        synchronized (this) {
            if (closed) { main.post(() -> target.failed(failure)); return; }
            attached = target;
            // 重放与新 hello 的分发共用锁，旧布局不能排到新布局之后。
            if (hello != null) target.message(hello, false);
        }
    }

    synchronized void detach(NativeDesktopConnection.Events target) {
        if (attached != target) return;
        attached = null;
        connection.send("v,0");
        // 配置交接没有新窗口接管时及时结束，不能变成无条件后台常驻。
        main.removeCallbacks(handoffTimeout);
        if (!closed) main.postDelayed(handoffTimeout, 15_000);
    }

    boolean closed() { return closed; }

    @Override public void close() {
        synchronized (this) {
            if (closed) return;
            closed = true; attached = null; hello = null;
        }
        main.removeCallbacks(handoffTimeout);
        try { connection.close(); }
        catch (RuntimeException ignored) {} // 本地关闭失败也必须完成协议撤销与最后一份租约释放。
        finally {
            if (ownedWorker != null) {
                // 单一网络队列先完成断开和迟到 token 的撤销，再释放客户端的最后一份租约。
                ownedWorker.execute(() -> {
                    try { if (lease != null) lease.close(); } catch (Exception ignored) {}
                    finally { ownedWorker.shutdown(); }
                });
            } else if (lease != null) {
                try { lease.close(); } catch (Exception ignored) {}
            }
        }
    }
}
