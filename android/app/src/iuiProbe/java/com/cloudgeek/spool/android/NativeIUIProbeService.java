package com.cloudgeek.spool.android;

import android.app.Service;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.os.Bundle;
import android.os.Handler;
import android.os.HandlerThread;
import android.os.IBinder;
import android.os.Message;
import android.os.Messenger;
import android.os.Process;
import java.nio.charset.StandardCharsets;
import org.json.JSONArray;
import org.json.JSONObject;

/** 仅验证包：隔离 UID、单线程原生 QuickJS、无宿主能力的有界 Messenger 边界。 */
public final class NativeIUIProbeService extends Service {
    static final int REQUEST = 1;
    static final String PAYLOAD = "payload";
    private HandlerThread thread;
    private Messenger messenger;
    private long compiler, guest, controller;
    private int candidate;
    private String prelude;
    private JSONObject values = new JSONObject();

    @Override public void onCreate() {
        super.onCreate();
        thread = new HandlerThread("iui-probe-runtime"); thread.start();
        messenger = new Messenger(new Handler(thread.getLooper(), message -> {
            if (message.what != REQUEST || message.replyTo == null) return true;
            JSONObject reply = new JSONObject();
            long started = android.os.SystemClock.elapsedRealtimeNanos();
            try {
                String payload = message.getData().getString(PAYLOAD, "");
                if (payload.getBytes(StandardCharsets.UTF_8).length > 80 * 1024) throw new IllegalArgumentException("Request exceeds probe bound");
                JSONObject request = new JSONObject(payload);
                reply.put("id", request.getInt("id"));
                ensureCompiler();
                String operation = request.getString("op");
                if (operation.equals("info")) {
                    reply.put("uid", Process.myUid()).put("pid", Process.myPid());
                    reply.put("internetDenied", checkSelfPermission("android.permission.INTERNET") == PackageManager.PERMISSION_DENIED);
                    reply.put("compilerReady", true);
                } else if (operation.equals("mount")) {
                    mount(request, reply);
                } else if (operation.equals("event")) {
                    event(request, reply);
                } else if (operation.equals("timeout")) {
                    long runtime = NativeIUIProbeEngine.create(16 * 1024 * 1024, 512 * 1024);
                    try {
                        try { NativeIUIProbeEngine.evaluate(runtime, "while(true){}", 50); throw new IllegalStateException("Loop was not interrupted"); }
                        catch (RuntimeException expected) { reply.put("interrupted", !expected.getMessage().contains("Loop was not interrupted")); }
                        reply.put("usableAfterInterrupt", NativeIUIProbeEngine.evaluate(runtime, "String(6 * 7)", 200).equals("42"));
                    } finally { NativeIUIProbeEngine.close(runtime); }
                } else if (operation.equals("isolation")) {
                    long first = NativeIUIProbeEngine.create(16 * 1024 * 1024, 512 * 1024);
                    long second = NativeIUIProbeEngine.create(16 * 1024 * 1024, 512 * 1024);
                    try {
                        NativeIUIProbeEngine.evaluate(first, "globalThis.marker=1;Object.prototype.probeMarker=1", 200);
                        String isolated = NativeIUIProbeEngine.evaluate(second, "JSON.stringify([typeof marker,typeof({}).probeMarker,typeof fetch,typeof Java,typeof android,typeof require])", 200);
                        reply.put("globals", new JSONArray(isolated));
                    } finally { NativeIUIProbeEngine.close(first); NativeIUIProbeEngine.close(second); }
                } else if (operation.equals("crash")) {
                    // 只终止当前隔离验证服务，不触及应用宿主或其他进程。
                    Process.killProcess(Process.myPid());
                    return true;
                } else throw new IllegalArgumentException("Unknown probe operation");
                reply.put("ok", true);
            } catch (Throwable error) {
                try { reply.put("ok", false).put("error", error.getClass().getSimpleName() + ": " + error.getMessage()); }
                catch (Exception ignored) { }
            }
            try {
                reply.put("elapsedMs", (android.os.SystemClock.elapsedRealtimeNanos() - started) / 1_000_000d);
                String json = reply.toString();
                if (json.getBytes(StandardCharsets.UTF_8).length > 256 * 1024) throw new IllegalStateException("Reply exceeds probe bound");
                Message response = Message.obtain(null, REQUEST); Bundle data = new Bundle(); data.putString(PAYLOAD, json); response.setData(data);
                message.replyTo.send(response);
            } catch (Exception ignored) { stopSelf(); }
            return true;
        }));
    }

    private String asset(String name) throws Exception {
        try (java.io.InputStream input = getAssets().open("iui/" + name); java.io.ByteArrayOutputStream out = new java.io.ByteArrayOutputStream()) {
            byte[] buffer = new byte[8192]; int count;
            while ((count = input.read(buffer)) != -1) out.write(buffer, 0, count);
            return out.toString(StandardCharsets.UTF_8.name());
        }
    }
    private void ensureCompiler() throws Exception {
        if (compiler != 0) return;
        compiler = NativeIUIProbeEngine.create(128 * 1024 * 1024, 2 * 1024 * 1024);
        NativeIUIProbeEngine.evaluate(compiler, asset("compiler.js"), 5000);
        prelude = asset("prelude.js");
    }
    private JSONObject validate(JSONObject result) throws Exception {
        String json = NativeIUIProbeEngine.evaluate(compiler, "iuiValidate(" + result.get("tree") + "," + result.getJSONObject("values") + ")", 1000);
        JSONObject valid = new JSONObject(json);
        // 原生宿主仍会再次校验支持的节点，不把 JS 验证作为唯一信任边界。
        if (valid.toString().getBytes(StandardCharsets.UTF_8).length > 256 * 1024) throw new IllegalStateException("Result exceeds probe bound");
        return valid;
    }
    private void mount(JSONObject request, JSONObject reply) throws Exception {
        String source = request.getString("source");
        if (source.getBytes(StandardCharsets.UTF_8).length > 64 * 1024) throw new IllegalArgumentException("Source exceeds limit");
        JSONObject compiled = new JSONObject(NativeIUIProbeEngine.evaluate(compiler, "iuiCompile(" + JSONObject.quote(source) + "," + request.optBoolean("pending") + ")", 3000));
        if (compiled.optBoolean("pending")) { reply.put("pending", true); return; }
        long next = NativeIUIProbeEngine.create(16 * 1024 * 1024, 512 * 1024);
        try {
            String setup = "(()=>{const values=" + values + ";let phase='render';const api=(" + prelude + ")"
                + "((key,initial)=>{if(!Object.hasOwn(values,key))values[key]=JSON.parse(initial);return JSON.stringify(values[key]);},"
                + "(key,json)=>{if(phase!=='event')throw Error('Write outside event');values[key]=JSON.parse(json);},()=>{throw Error('Resource limit');},'android-" + (candidate + 1) + "');"
                + "api.mountFactory((0,eval)(" + JSONObject.quote(compiled.getString("code")) + "));"
                + "return function(op,arg,args){if(op==='restore'){for(const key of Object.keys(values))delete values[key];Object.assign(values,JSON.parse(arg));return 'restored';}"
                + "if(op==='event'){phase='event';try{api.dispatchEvent(arg,JSON.stringify(args));}finally{phase='render';}}"
                + "phase='render';return JSON.stringify({tree:JSON.parse(api.renderComponent()),values});};})()";
            long nextController = NativeIUIProbeEngine.retain(next, setup, 200);
            JSONObject result = validate(new JSONObject(NativeIUIProbeEngine.call(next, nextController, "[\"render\"]", 200)));
            long previous = guest; guest = next; controller = nextController; next = 0; candidate++;
            values = result.getJSONObject("values");
            if (previous != 0) NativeIUIProbeEngine.close(previous);
            reply.put("tree", result.get("tree")).put("values", values).put("revision", candidate);
        } finally { if (next != 0) NativeIUIProbeEngine.close(next); }
    }
    private void event(JSONObject request, JSONObject reply) throws Exception {
        if (guest == 0) throw new IllegalStateException("No active guest");
        if (request.getInt("revision") != candidate) throw new IllegalArgumentException("Stale handler revision");
        JSONArray args = request.optJSONArray("args"); if (args == null) args = new JSONArray();
        if (args.toString().getBytes(StandardCharsets.UTF_8).length > 16 * 1024) throw new IllegalArgumentException("Event args exceed limit");
        try {
            String payload = new JSONArray().put("event").put(request.getString("handler")).put(args).toString();
            JSONObject result = validate(new JSONObject(NativeIUIProbeEngine.call(guest, controller, payload, 200)));
            values = result.getJSONObject("values"); reply.put("tree", result.get("tree")).put("values", values).put("revision", candidate);
        } catch (Exception error) {
            NativeIUIProbeEngine.call(guest, controller, new JSONArray().put("restore").put(values.toString()).toString(), 200); throw error;
        }
    }
    @Override public IBinder onBind(Intent intent) { return messenger.getBinder(); }
    @Override public void onDestroy() {
        if (thread != null) {
            new Handler(thread.getLooper()).post(() -> {
                if (guest != 0) NativeIUIProbeEngine.close(guest);
                if (compiler != 0) NativeIUIProbeEngine.close(compiler);
            });
            thread.quitSafely();
        }
        super.onDestroy();
    }
}
