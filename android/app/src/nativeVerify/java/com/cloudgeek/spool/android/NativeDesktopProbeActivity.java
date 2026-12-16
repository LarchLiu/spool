package com.cloudgeek.spool.android;

import android.app.Activity;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.os.SystemClock;
import android.view.MotionEvent;
import android.view.inputmethod.EditorInfo;
import java.io.DataInputStream;
import java.io.File;
import java.io.FileOutputStream;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.Executors;
import org.json.JSONArray;
import org.json.JSONObject;

/** Synthetic, network-free probe of the production dialog and real device H.264 decoders. */
public final class NativeDesktopProbeActivity extends Activity {
    private final Handler main = new Handler(Looper.getMainLooper());
    private final java.util.concurrent.ExecutorService io = Executors.newSingleThreadExecutor();
    private final List<String> commands = java.util.Collections.synchronizedList(new ArrayList<>());
    private final byte[][][] packets = new byte[8][2][];
    private NativeDesktopConnection.Listener listener;
    private NativeDesktopDialog dialog;
    private volatile int sent, acknowledged;
    private volatile boolean wireClosed, disconnected;
    private volatile int listedFolders;
    private boolean exercised;
    private double pinchZoom;
    private final List<String> pinchCommands = new ArrayList<>();
    private int windowedHeight, fullscreenHeight;

    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        NativeUi ui = new NativeUi(this, false, "zh-CN");
        setContentView(ui.text("Synthetic offline remote desktop verification", 14, ui.text));
        try {
            for (int stripe = 0; stripe < 2; stripe++) try (DataInputStream input = new DataInputStream(getAssets().open("desktop/stripe-" + stripe + ".bin"))) {
                for (int frame = 0; frame < 8; frame++) { int count = input.readInt(); packets[frame][stripe] = new byte[count]; input.readFully(packets[frame][stripe]); }
            }
            dialog = new NativeDesktopDialog(ui, new NativeDesktopConnection.Transport() {
                public JSONObject request(String path, boolean post) throws Exception {
                    if (path.equals("/desktop/connect")) return new JSONObject().put("token", "x".repeat(43));
                    if (path.startsWith("/desktop/disconnect")) disconnected = true;
                    return new JSONObject().put("available", !getIntent().getBooleanExtra("revoke", false) || acknowledged < 8);
                }
                public NativeDesktopFiles.Transport files(String token) {
                    return new NativeDesktopFiles.Transport() {
                        public JSONObject list(String path) throws Exception {
                            listedFolders++;
                            return new JSONObject().put("path", path).put("entries", new JSONArray(path.isEmpty()
                                    ? "[{name:'Documents',dir:true},{name:'fixture.txt',dir:false,size:12}]"
                                    : "[{name:'note.txt',dir:false,size:24}]"));
                        }
                        public void upload(String path, String name, java.io.InputStream input) throws Exception {
                            byte[] buffer = new byte[8192]; while (input.read(buffer) != -1) {}
                        }
                        public void download(String path, java.io.OutputStream output) throws Exception { output.write("synthetic shared file".getBytes(StandardCharsets.UTF_8)); }
                        public void cancel() {}
                        public void close() {}
                    };
                }
                public NativeDesktopConnection.Wire open(String token, NativeDesktopConnection.Listener callback) throws Exception {
                    listener = callback; listener.opened();
                    listener.message(("{\"t\":\"hello\",\"w\":640,\"h\":360,\"stripes\":[[0,180],[180,180]],\"readOnly\":"
                            + getIntent().getBooleanExtra("readOnly", false) + ",\"files\":{\"upload\":true,\"download\":true}}").getBytes(StandardCharsets.UTF_8), false);
                    return new NativeDesktopConnection.Wire() {
                        public void send(String command) {
                            commands.add(command);
                            if (command.equals("v,1")) io.execute(() -> { sent = 0; sendFrame(0); });
                            if (command.startsWith("a,")) {
                                acknowledged = Integer.parseInt(command.substring(2));
                                if (acknowledged < 8) io.execute(() -> sendFrame(acknowledged));
                            }
                        }
                        public void close() { wireClosed = true; }
                    };
                }
            }, io, () -> {});
            dialog.show(); main.postDelayed(this::report, 100);
        } catch (Exception error) { save(new JSONObject(), error.toString()); }
    }

    private void sendFrame(int frame) {
        if (wireClosed || frame < sent) return;
        sent = frame + 1;
        // Reverse stripe arrival order to exercise frame grouping.
        listener.message(packets[frame][1], true); listener.message(packets[frame][0], true);
    }
    private void touch(int action, float... points) {
        long now = SystemClock.uptimeMillis();
        int count = points.length / 2;
        MotionEvent.PointerProperties[] properties = new MotionEvent.PointerProperties[count];
        MotionEvent.PointerCoords[] coordinates = new MotionEvent.PointerCoords[count];
        for (int i = 0; i < count; i++) {
            properties[i] = new MotionEvent.PointerProperties(); properties[i].id = i;
            properties[i].toolType = MotionEvent.TOOL_TYPE_FINGER;
            coordinates[i] = new MotionEvent.PointerCoords(); coordinates[i].x = points[i * 2]; coordinates[i].y = points[i * 2 + 1];
            coordinates[i].pressure = coordinates[i].size = 1;
        }
        MotionEvent event = MotionEvent.obtain(now, now, action, count, properties, coordinates, 0, 0, 1, 1, 0, 0,
                android.view.InputDevice.SOURCE_TOUCHSCREEN, 0);
        try { dialog.desktop.dispatchTouchEvent(event); } finally { event.recycle(); }
    }
    private void report() {
        try {
            if (acknowledged == 8 && !exercised && dialog.desktop.ready()) {
                exercised = true;
                windowedHeight = dialog.desktop.getHeight();
                float x = dialog.desktop.getWidth() / 2f, y = dialog.desktop.getHeight() / 2f;
                touch(MotionEvent.ACTION_DOWN, x, y); touch(MotionEvent.ACTION_UP, x, y);
                dialog.desktop.onCreateInputConnection(new EditorInfo()).commitText("中文", 1);
                synchronized (commands) {
                    int before = commands.size();
                    touch(MotionEvent.ACTION_DOWN, x - 40, y);
                    touch(MotionEvent.ACTION_POINTER_DOWN | (1 << MotionEvent.ACTION_POINTER_INDEX_SHIFT), x - 40, y, x + 40, y);
                    touch(MotionEvent.ACTION_MOVE, x - 80, y, x + 80, y);
                    pinchZoom = dialog.desktop.viewport.zoom;
                    touch(MotionEvent.ACTION_CANCEL, x - 80, y, x + 80, y);
                    pinchCommands.addAll(commands.subList(before, commands.size()));
                }
                main.postDelayed(() -> {
                    dialog.desktop.fit();
                    if ("control".equals(getIntent().getStringExtra("case")))
                        labelled(dialog.getWindow().getDecorView(), dialog.label(R.string.desktop_fullscreen)).performClick();
                }, 250);
            }
            android.view.View decor = dialog.getWindow().getDecorView();
            if (dialog.fullscreen()) fullscreenHeight = Math.max(fullscreenHeight, dialog.desktop.getHeight());
            int[] buttons = buttons(decor);
            android.view.View fullscreenButton = labelled(decor, dialog.label(dialog.fullscreen() ? R.string.desktop_fullscreen_exit : R.string.desktop_fullscreen));
            int[] buttonPosition = new int[2]; fullscreenButton.getLocationOnScreen(buttonPosition);
            android.view.View toolbarToggle = labelled(decor, dialog.label(dialog.toolbarCollapsed() ? R.string.desktop_toolbar_expand : R.string.desktop_toolbar_collapse));
            int[] togglePosition = new int[2]; toolbarToggle.getLocationOnScreen(togglePosition);
            JSONObject report = new JSONObject().put("sent", sent).put("acknowledged", acknowledged)
                    .put("case", getIntent().getStringExtra("case"))
                    .put("controllable", dialog.desktop.controllable()).put("exercised", exercised)
                    .put("wireClosed", wireClosed).put("disconnected", disconnected).put("showing", dialog.isShowing())
                    .put("documentPickerWaiting", dialog.documents.waiting()).put("videoReady", dialog.desktop.ready())
                    .put("windowFocused", decor.hasWindowFocus())
                    .put("zoom", dialog.desktop.viewport.zoom).put("pinchZoom", pinchZoom)
                    .put("pinchCommands", new JSONArray(pinchCommands)).put("fullscreen", dialog.fullscreen())
                    .put("windowedHeight", windowedHeight).put("fullscreenHeight", fullscreenHeight).put("height", dialog.desktop.getHeight())
                    .put("iconButtons", buttons[0]).put("textButtons", buttons[1])
                    .put("fullscreenButtonX", buttonPosition[0] + fullscreenButton.getWidth() / 2)
                    .put("fullscreenButtonY", buttonPosition[1] + fullscreenButton.getHeight() / 2)
                    .put("toolbarCollapsed", dialog.toolbarCollapsed()).put("toolbarWidth", ((android.view.View) toolbarToggle.getParent()).getWidth())
                    .put("width", dialog.desktop.getWidth())
                    .put("toolbarToggleX", togglePosition[0] + toolbarToggle.getWidth() / 2)
                    .put("toolbarToggleY", togglePosition[1] + toolbarToggle.getHeight() / 2);
            report.put("sharedFolderOpen", dialog.sharedFiles.getVisibility() == android.view.View.VISIBLE)
                    .put("sharedFolderEntries", dialog.sharedFiles.list.getCount()).put("sharedFolderPath", dialog.sharedFiles.directory())
                    .put("listedFolders", listedFolders).put("fileUploadVisible", dialog.sharedFiles.upload.getVisibility() == android.view.View.VISIBLE);
            position(report, "folderButton", labelled(decor, dialog.label(R.string.desktop_files)));
            position(report, "fileUp", dialog.sharedFiles.up); position(report, "fileRefresh", dialog.sharedFiles.refresh);
            position(report, "fileUpload", dialog.sharedFiles.upload);
            position(report, "fileClose", labelled(decor, dialog.label(R.string.desktop_files_close)));
            if (dialog.sharedFiles.list.getChildCount() > 0) position(report, "fileRow", dialog.sharedFiles.list.getChildAt(0));
            android.view.WindowInsets insets = decor.getRootWindowInsets();
            if (android.os.Build.VERSION.SDK_INT >= 30 && insets != null)
                report.put("systemBarsHidden", !insets.isVisible(android.view.WindowInsets.Type.statusBars())
                        && !insets.isVisible(android.view.WindowInsets.Type.navigationBars()));
            if (dialog.desktop.getChildCount() > 0) {
                android.view.ViewGroup surfaces = (android.view.ViewGroup)dialog.desktop.getChildAt(0);
                JSONArray pixels = new JSONArray();
                boolean match = true;
                for (int i = 0; i < surfaces.getChildCount(); i++) {
                    android.graphics.Bitmap image = ((android.view.TextureView)surfaces.getChildAt(i)).getBitmap(32, 9);
                    int color = image == null ? 0 : image.getPixel(i == 0 ? 7 : 20, 4);
                    pixels.put(color);
                    match &= i == 0 ? android.graphics.Color.red(color) > 180 && android.graphics.Color.blue(color) < 60
                            : android.graphics.Color.blue(color) > 180 && android.graphics.Color.red(color) < 60;
                    if (image != null) image.recycle();
                }
                report.put("pixels", pixels).put("pixelsMatch", match);
            }
            synchronized (commands) { report.put("commands", new JSONArray(commands)); }
            save(report, null);
            main.postDelayed(this::report, 100);
        } catch (Exception error) { save(new JSONObject(), error.toString()); }
    }
    private static android.view.View labelled(android.view.View view, String label) {
        if (label.equals(view.getContentDescription())) return view;
        if (view instanceof android.view.ViewGroup group) for (int i = 0; i < group.getChildCount(); i++) {
            android.view.View result = labelled(group.getChildAt(i), label);
            if (result != null) return result;
        }
        return null;
    }
    private static int[] buttons(android.view.View view) {
        if (view.getVisibility() != android.view.View.VISIBLE) return new int[]{0, 0};
        int[] result = {view instanceof NativeUi.IconButton && view.getContentDescription() != null && view.getTooltipText() != null ? 1 : 0,
                view instanceof android.widget.Button ? 1 : 0};
        if (view instanceof android.view.ViewGroup group) for (int i = 0; i < group.getChildCount(); i++) {
            int[] children = buttons(group.getChildAt(i)); result[0] += children[0]; result[1] += children[1];
        }
        return result;
    }
    private static void position(JSONObject report, String key, android.view.View view) throws Exception {
        if (view == null) return;
        int[] position = new int[2]; view.getLocationOnScreen(position);
        report.put(key + "X", position[0] + view.getWidth() / 2).put(key + "Y", position[1] + view.getHeight() / 2);
    }
    private void save(JSONObject report, String error) {
        try {
            if (error != null) report.put("error", error);
            File target = new File(getFilesDir(), "desktop-probe.json");
            try (FileOutputStream out = new FileOutputStream(target)) { out.write(report.toString().getBytes(StandardCharsets.UTF_8)); }
        } catch (Exception ignored) {}
    }
    @Override protected void onActivityResult(int request, int result, android.content.Intent data) {
        super.onActivityResult(request, result, data);
        if (NativeDesktopDocuments.handles(request) && dialog != null) dialog.documents.result(request, result, data);
    }
    @Override protected void onStop() {
        if (dialog != null && !dialog.documents.waiting()) dialog.dismiss();
        super.onStop();
    }
    @Override protected void onDestroy() {
        if (dialog != null) dialog.dismiss();
        main.removeCallbacksAndMessages(null); io.shutdown(); super.onDestroy();
    }
}
