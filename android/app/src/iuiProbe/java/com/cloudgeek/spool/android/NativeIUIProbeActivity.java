package com.cloudgeek.spool.android;

import android.app.Activity;
import android.content.ComponentName;
import android.content.Intent;
import android.content.ServiceConnection;
import android.os.Bundle;
import android.os.Handler;
import android.os.IBinder;
import android.os.Looper;
import android.os.Message;
import android.os.Messenger;
import android.text.Editable;
import android.view.View;
import android.view.ViewGroup;
import android.view.inputmethod.BaseInputConnection;
import android.view.inputmethod.EditorInfo;
import android.view.inputmethod.InputConnection;
import android.widget.Button;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.io.File;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.function.Consumer;
import org.json.JSONArray;
import org.json.JSONObject;

/** 单一、离线、合成场景：不接入正式会话，验证原生增量 UI 与真实隔离服务。 */
public final class NativeIUIProbeActivity extends Activity {
    private final Handler main = new Handler(Looper.getMainLooper());
    private final Map<Integer, Consumer<JSONObject>> waiting = new HashMap<>();
    private final Map<String, View> views = new HashMap<>();
    private final JSONArray checks = new JSONArray(), timings = new JSONArray();
    private final JSONObject result = new JSONObject();
    private NativeUi ui;
    private LinearLayout root, tree;
    private TextView status;
    private Messenger remote;
    private int sequence, revision, rendererNodes, processDeaths;
    private boolean bound, destroyed, rebinding, expectedCrash;
    private Consumer<JSONObject> connected;
    private Button buttonBefore;
    private EditText inputBefore;
    private Editable documentBefore;
    private int selectionBefore, composingBefore, firstServicePid;
    private final Messenger replies = new Messenger(new Handler(Looper.getMainLooper(), message -> {
        try {
            JSONObject reply = new JSONObject(message.getData().getString(NativeIUIProbeService.PAYLOAD));
            Consumer<JSONObject> callback = waiting.remove(reply.getInt("id"));
            if (callback != null) { timings.put(reply.optDouble("elapsedMs")); callback.accept(reply); }
        } catch (Exception error) { fail(error); }
        return true;
    }));
    private final ServiceConnection connection = new ServiceConnection() {
        @Override public void onServiceConnected(ComponentName name, IBinder binder) {
            remote = new Messenger(binder);
            request("info", new JSONObject(), reply -> {
                try {
                    require(reply, "Service initialization");
                    check(reply.getInt("uid") != android.os.Process.myUid(), "separate-uid");
                    check(reply.getInt("pid") != android.os.Process.myPid(), "separate-process");
                    check(reply.getBoolean("internetDenied"), "internet-denied");
                    if (firstServicePid == 0) firstServicePid = reply.getInt("pid");
                    Consumer<JSONObject> next = connected; connected = null; if (next != null) next.accept(reply);
                } catch (Exception error) { fail(error); }
            });
        }
        @Override public void onServiceDisconnected(ComponentName name) { serviceDied(); }
        @Override public void onBindingDied(ComponentName name) { serviceDied(); }
    };

    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        boolean dark = getIntent().getBooleanExtra("dark", false);
        setTheme(dark ? R.style.SpoolDarkTheme : R.style.SpoolTheme);
        ui = new NativeUi(this, dark, "zh-CN");
        root = ui.padded(18, 24); root.setBackgroundColor(ui.surface);
        root.addView(ui.text("Android 原生 Intelligent UI 验证", 19, ui.text));
        root.addView(ui.text("离线验证包 · 原生 QuickJS 隔离进程 · 非正式聊天", 12, ui.muted));
        status = ui.text("正在加载真实 Lezer / Sucrase…", 13, ui.muted); root.addView(status);
        tree = ui.column(); root.addView(tree, new LinearLayout.LayoutParams(-1, -2));
        setContentView(root);
        connected = ignored -> startScenario();
        bind();
        main.postDelayed(() -> { if (!destroyed && !result.optBoolean("complete") && !result.has("error")) fail(new IllegalStateException("Probe timed out")); }, 60000);
    }
    private void bind() {
        bound = bindService(new Intent(this, NativeIUIProbeService.class), connection, BIND_AUTO_CREATE);
        if (!bound) fail(new IllegalStateException("Cannot bind isolated service"));
    }
    private void serviceDied() {
        if (destroyed || rebinding) return;
        if (!expectedCrash) { fail(new IllegalStateException("Unexpected isolated service exit")); return; }
        rebinding = true; processDeaths++; remote = null; waiting.clear();
        if (bound) { unbindService(connection); bound = false; }
        connected = reply -> {
            try {
                check(reply.getInt("pid") != firstServicePid, "service-restarted");
                mount(code(true), false, value -> {
                    try { check(findButton().getText().toString().equals("Count 0"), "crash-state-reset"); finishScenario(); }
                    catch (Exception error) { fail(error); }
                });
            } catch (Exception error) { fail(error); }
        };
        main.postDelayed(this::bind, 250);
    }
    private void request(String op, JSONObject fields, Consumer<JSONObject> callback) {
        if (destroyed || remote == null) return;
        try {
            int id = ++sequence; fields.put("id", id).put("op", op); waiting.put(id, callback);
            Message message = Message.obtain(null, NativeIUIProbeService.REQUEST);
            Bundle bundle = new Bundle(); bundle.putString(NativeIUIProbeService.PAYLOAD, fields.toString()); message.setData(bundle); message.replyTo = replies;
            remote.send(message);
        } catch (Exception error) { fail(error); }
    }
    private static String code(boolean complete) {
        return "export default function Counter(){const[count,setCount]=useValue('count',0);const[name,setName]=useValue('name','');return <Stack><Button label={'Count '+count} onClick={()=>setCount(count+1)}/><Input label='Name' value={name} onChange={setName}/>"
            + (complete ? "<Text>{'Completed '+count}</Text></Stack>;}" : "");
    }
    private void startScenario() {
        mount(code(false), true, reply -> {
            try {
                buttonBefore = findButton(); inputBefore = findInput();
                check(buttonBefore.getText().toString().equals("Count 0"), "open-outer-jsx-rendered");
                status.setText("外层 JSX 尚未闭合：按钮已可点击");
                NativeAfterPaint.schedule(root, () -> { if (!destroyed) buttonBefore.performClick(); });
            } catch (Exception error) { fail(error); }
        });
    }
    private void mount(String source, boolean pending, Consumer<JSONObject> callback) {
        try {
            request("mount", new JSONObject().put("source", source).put("pending", pending), reply -> {
                try { require(reply, "Mount"); apply(reply); callback.accept(reply); }
                catch (Exception error) { fail(error); }
            });
        } catch (Exception error) { fail(error); }
    }
    private void sendEvent(String handler, JSONArray args, Consumer<JSONObject> callback) {
        try {
            request("event", new JSONObject().put("handler", handler).put("args", args).put("revision", revision), reply -> {
                try { require(reply, "Event"); apply(reply); if (callback != null) callback.accept(reply); }
                catch (Exception error) { fail(error); }
            });
        } catch (Exception error) { fail(error); }
    }
    private void afterClick() {
        try {
            check(findButton() == buttonBefore && findButton().getText().toString().equals("Count 1"), "native-button-event");
            inputBefore.requestFocus(); documentBefore = inputBefore.getText();
            InputConnection input = inputBefore.onCreateInputConnection(new EditorInfo());
            if (input == null) throw new IllegalStateException("No native InputConnection");
            input.setComposingText("中文", 1);
            selectionBefore = inputBefore.getSelectionStart(); composingBefore = BaseInputConnection.getComposingSpanStart(documentBefore);
            check(composingBefore >= 0, "native-composing-span");
            mount(code(true), false, ignored -> {
                try {
                    check(findButton() == buttonBefore, "button-identity-preserved");
                    check(findInput() == inputBefore && findInput().getText() == documentBefore, "editable-identity-preserved");
                    check(inputBefore.hasFocus() && inputBefore.getSelectionStart() == selectionBefore, "focus-selection-preserved");
                    check(BaseInputConnection.getComposingSpanStart(documentBefore) == composingBefore, "composition-preserved-across-final");
                    check(findButton().getText().toString().equals("Count 1"), "state-preserved-across-final");
                    status.setText("流式→完成保留了状态、原生 View、焦点与组字");
                    input.finishComposingText();
                    sendEvent(handler(findInput(), "onChange"), new JSONArray().put(inputBefore.getText().toString()), done -> nextChecks());
                } catch (Exception error) { fail(error); }
            });
        } catch (Exception error) { fail(error); }
    }
    private void nextChecks() {
        request("isolation", new JSONObject(), reply -> {
            try {
                require(reply, "Isolation"); JSONArray globals = reply.getJSONArray("globals");
                for (int i = 0; i < globals.length(); i++) check(globals.getString(i).equals("undefined"), "isolated-global-" + i);
                request("timeout", new JSONObject(), timeout -> {
                    try {
                        require(timeout, "Timeout"); check(timeout.getBoolean("interrupted"), "loop-interrupted");
                        check(timeout.getBoolean("usableAfterInterrupt"), "runtime-usable-after-interrupt");
                        // 故意错误的最终 JSX 不能替换已接受的原生画面。
                        request("mount", json("source", code(false) + "</Row>;}", "pending", false), invalid -> {
                            try {
                                check(!invalid.optBoolean("ok"), "invalid-final-rejected");
                                check(findButton() == buttonBefore && findButton().getText().toString().equals("Count 1"), "failed-candidate-kept-native-tree");
                                status.setText("前缀、事件、组字、超时通过；验证隔离进程恢复…");
                                expectedCrash = true;
                                request("crash", new JSONObject(), ignored -> {});
                            } catch (Exception error) { fail(error); }
                        });
                    } catch (Exception error) { fail(error); }
                });
            } catch (Exception error) { fail(error); }
        });
    }
    private JSONObject json(Object... fields) {
        JSONObject value = new JSONObject();
        try { for (int i = 0; i < fields.length; i += 2) value.put((String) fields[i], fields[i + 1]); }
        catch (Exception error) { throw new IllegalArgumentException(error); }
        return value;
    }
    private void require(JSONObject reply, String label) {
        if (!reply.optBoolean("ok")) throw new IllegalStateException(label + ": " + reply.optString("error"));
    }
    private void check(boolean condition, String name) {
        if (!condition) throw new IllegalStateException("Assertion failed: " + name);
        checks.put(name);
    }
    private void apply(JSONObject reply) throws Exception {
        if (!reply.has("tree")) throw new IllegalStateException("Missing tree");
        rendererNodes = 0; validateNode(reply.get("tree"), 0);
        revision = reply.getInt("revision");
        Map<String, View> next = new HashMap<>();
        View rendered = render(reply.get("tree"), "0", next);
        if (tree.getChildCount() != 1 || tree.getChildAt(0) != rendered) { tree.removeAllViews(); detach(rendered); tree.addView(rendered, new LinearLayout.LayoutParams(-1, -2)); }
        views.clear(); views.putAll(next);
    }
    private void validateNode(Object node, int depth) throws Exception {
        if (depth > 24 || ++rendererNodes > 500) throw new IllegalArgumentException("Native tree limit");
        if (node instanceof String || node instanceof Number) return;
        if (!(node instanceof JSONObject)) throw new IllegalArgumentException("Unsupported native node");
        JSONObject object = (JSONObject) node;
        if (!List.of("Stack", "Button", "Input", "Text").contains(object.getString("type"))) throw new IllegalArgumentException("Unsupported probe component");
        JSONArray children = object.getJSONArray("children");
        for (int i = 0; i < children.length(); i++) validateNode(children.get(i), depth + 1);
    }
    private View render(Object raw, String path, Map<String, View> next) throws Exception {
        if (!(raw instanceof JSONObject)) { TextView text = ui.text(String.valueOf(raw), 14, ui.text); return text; }
        JSONObject node = (JSONObject) raw, props = node.getJSONObject("props");
        String type = node.getString("type"), key = path + ":" + type;
        View view = views.get(key);
        if (view == null) {
            if (type.equals("Stack")) view = ui.column();
            else if (type.equals("Button")) view = new Button(this);
            else if (type.equals("Input")) view = new EditText(this);
            else view = ui.text("", 14, ui.text);
        }
        next.put(key, view); view.setTag(props);
        if (view instanceof Button) {
            Button button = (Button) view; button.setText(props.optString("label")); button.setTextColor(ui.text);
            button.setOnClickListener(ignored -> sendEvent(handler(button, "onClick"), new JSONArray(), result -> { if (!rebinding) afterClick(); }));
        } else if (view instanceof EditText) {
            EditText input = (EditText) view; input.setTextColor(ui.text); input.setHint(props.optString("label"));
            String value = props.optString("value");
            if (!input.getText().toString().equals(value) && BaseInputConnection.getComposingSpanStart(input.getText()) < 0) input.setText(value);
        } else if (view instanceof TextView) {
            JSONArray children = node.getJSONArray("children"); StringBuilder text = new StringBuilder();
            for (int i = 0; i < children.length(); i++) text.append(children.get(i));
            ((TextView) view).setText(text.toString());
        } else {
            LinearLayout column = (LinearLayout) view; JSONArray children = node.getJSONArray("children");
            for (int i = 0; i < children.length(); i++) {
                View child = render(children.get(i), path + "/" + i, next);
                if (i >= column.getChildCount() || column.getChildAt(i) != child) { detach(child); column.addView(child, i, new LinearLayout.LayoutParams(-1, -2)); }
            }
            while (column.getChildCount() > children.length()) column.removeViewAt(column.getChildCount() - 1);
        }
        return view;
    }
    private void detach(View view) { if (view.getParent() instanceof ViewGroup) ((ViewGroup) view.getParent()).removeView(view); }
    private String handler(View view, String property) {
        JSONObject marker = ((JSONObject) view.getTag()).optJSONObject(property);
        if (marker == null || marker.length() != 1) throw new IllegalArgumentException("Invalid handler");
        return marker.optString("__iui_handler__");
    }
    private Button findButton() { return (Button) views.get("0/0:Button"); }
    private EditText findInput() { return (EditText) views.get("0/1:Input"); }
    private void finishScenario() {
        try {
            status.setText("验证通过：原生流式渲染 + 交互 + 隔离进程恢复");
            result.put("complete", true).put("checks", checks).put("operationMs", timings).put("processDeaths", processDeaths);
            result.put("hostUid", android.os.Process.myUid()).put("nativeViews", List.of("LinearLayout", "Button", "EditText", "TextView"));
            result.put("webView", false).put("physicalImeClaim", false);
            save();
        } catch (Exception error) { fail(error); }
    }
    private void fail(Throwable error) {
        if (destroyed || result.has("error")) return;
        try { result.put("error", error.toString()).put("checks", checks).put("operationMs", timings); status.setText("验证失败：" + error.getMessage()); save(); }
        catch (Exception ignored) { }
    }
    private void save() throws Exception {
        File output = new File(getFilesDir(), "iui-probe.json");
        try (java.io.FileOutputStream stream = new java.io.FileOutputStream(output)) { stream.write(result.toString(2).getBytes(StandardCharsets.UTF_8)); }
    }
    @Override public void onDestroy() {
        destroyed = true; main.removeCallbacksAndMessages(null); waiting.clear();
        if (bound) { unbindService(connection); bound = false; }
        super.onDestroy();
    }
}
