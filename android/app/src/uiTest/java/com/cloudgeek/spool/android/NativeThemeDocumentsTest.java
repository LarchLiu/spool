package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.app.Activity;
import android.content.ContentProvider;
import android.content.ContentValues;
import android.content.Intent;
import android.database.Cursor;
import android.database.MatrixCursor;
import android.net.Uri;
import android.os.Looper;
import android.os.ParcelFileDescriptor;
import android.provider.OpenableColumns;
import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileNotFoundException;
import java.io.FilterInputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.util.ArrayList;
import java.util.List;
import java.util.Set;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.TimeUnit;
import org.json.JSONObject;
import org.junit.Rule;
import org.junit.Test;
import org.junit.rules.TemporaryFolder;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.Shadows;
import org.robolectric.android.controller.ActivityController;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.LooperMode;
import org.robolectric.shadows.ShadowContentResolver;
import org.robolectric.util.ReflectionHelpers;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35})
@LooperMode(LooperMode.Mode.PAUSED)
public class NativeThemeDocumentsTest {
    private static final Uri SOURCE = Uri.parse("content://theme-documents/source"), TARGET = Uri.parse("content://theme-documents/target");
    private static final Uri INJECTED = Uri.parse("content://theme-documents/injected");
    private static final String INVALID = "The theme file is invalid or larger than 64 KiB.";
    private static final String EXPORT_FAILED = "The theme file could not be exported. Try again.";
    @Rule public TemporaryFolder temporary = new TemporaryFolder();
    private static byte[] json() { return "{\"version\":1,\"name\":\"Shared\",\"base\":\"spool\"}".getBytes(StandardCharsets.UTF_8); }
    private static NativeThemeFile.Theme theme() { return NativeThemeFile.parse(new String(json(), StandardCharsets.UTF_8)); }
    private static void idle() { Shadows.shadowOf(Looper.getMainLooper()).idle(); }
    private static Set<String> keys(JSONObject value) {
        Set<String> result = new java.util.HashSet<>(); value.keys().forEachRemaining(result::add); return result;
    }
    private static void await(CountDownLatch latch) throws InterruptedException { assertTrue("自有文档线程未到达同步点", latch.await(5, TimeUnit.SECONDS)); }

    /** 只暴露本次测试创建的两个文件，不访问系统文档、存储目录或真实 URI 授权。 */
    private static final class Provider extends ContentProvider {
        final File source, target;
        final List<MatrixCursor> cursors = new ArrayList<>();
        final List<ParcelFileDescriptor> descriptors = new ArrayList<>();
        final List<String> modes = new ArrayList<>();
        Long size;
        boolean queryFailure, openFailure;
        int queries;
        Provider(File source, File target) { this.source = source; this.target = target; }
        public boolean onCreate() { return true; }
        public String getType(Uri uri) { return "application/json"; }
        public Cursor query(Uri uri, String[] projection, String selection, String[] args, String sort) {
            assertNotSame("查询必须离开主线程", Looper.getMainLooper(), Looper.myLooper());
            queries++;
            if (queryFailure) throw new SecurityException("合成提供器拒绝查询");
            assertArrayEquals(new String[] {OpenableColumns.SIZE}, projection);
            MatrixCursor cursor = new MatrixCursor(new String[] {OpenableColumns.SIZE});
            cursor.addRow(new Object[] {size}); cursors.add(cursor); return cursor;
        }
        public ParcelFileDescriptor openFile(Uri uri, String mode) throws FileNotFoundException {
            assertNotSame("文件 IO 必须离开主线程", Looper.getMainLooper(), Looper.myLooper());
            if (openFailure || !uri.equals(SOURCE) && !uri.equals(TARGET)) throw new FileNotFoundException("合成文档不可用");
            ParcelFileDescriptor descriptor = ParcelFileDescriptor.open(uri.equals(SOURCE) ? source : target, ParcelFileDescriptor.parseMode(mode));
            descriptors.add(descriptor); modes.add(mode); return descriptor;
        }
        public Uri insert(Uri uri, ContentValues values) { throw new UnsupportedOperationException(); }
        public int delete(Uri uri, String selection, String[] args) { throw new UnsupportedOperationException(); }
        public int update(Uri uri, ContentValues values, String selection, String[] args) { throw new UnsupportedOperationException(); }
        void assertClosed() {
            for (MatrixCursor cursor : cursors) assertTrue("查询游标必须关闭", cursor.isClosed());
            for (ParcelFileDescriptor descriptor : descriptors) assertFalse("系统文档文件描述符必须关闭", descriptor.getFileDescriptor().valid());
        }
        void closeDescriptors() throws IOException { for (ParcelFileDescriptor descriptor : descriptors) descriptor.close(); }
    }
    private final class Fixture implements AutoCloseable {
        final ActivityController<Activity> controller = Robolectric.buildActivity(Activity.class).setup();
        final Activity activity = controller.get();
        final NativeThemeDocuments documents = NativeThemeDocuments.get(activity);
        // 只用栅栏等待正式单线程执行器，不替换执行器、不直接调用私有 result 或解析分支。
        final ExecutorService io = ReflectionHelpers.getField(documents, "io");
        final Provider provider;
        final Object client = new Object();
        final List<NativeThemeFile.Theme> imported = new ArrayList<>();
        final List<String> notices = new ArrayList<>();
        final List<GateInput> gates = new ArrayList<>();
        int openRequest, createRequest;
        Fixture() throws Exception {
            provider = new Provider(temporary.newFile(), temporary.newFile());
            Files.write(provider.source.toPath(), json());
            android.content.pm.ProviderInfo info = new android.content.pm.ProviderInfo(); info.authority = "theme-documents"; info.exported = false;
            provider.attachInfo(activity, info); ShadowContentResolver.registerProviderInternal(info.authority, provider);
        }
        void open() {
            documents.open(client, value -> { assertSame(Looper.getMainLooper(), Looper.myLooper()); imported.add(value); }, this::notice);
            assertPicker(NativeThemeDocuments.OPEN, Intent.ACTION_OPEN_DOCUMENT);
        }
        void export() { documents.export(client, theme(), this::notice); assertPicker(NativeThemeDocuments.CREATE, Intent.ACTION_CREATE_DOCUMENT); }
        void notice(String key) { assertSame(Looper.getMainLooper(), Looper.myLooper()); notices.add(key); }
        void assertPicker(int request, String action) {
            var picker = Shadows.shadowOf(activity).getNextStartedActivityForResult(); assertNotNull(picker);
            assertTrue(picker.requestCode >= NativeThemeDocuments.OPEN && picker.requestCode <= 0xFFFF);
            if (request == NativeThemeDocuments.OPEN) openRequest = picker.requestCode; else createRequest = picker.requestCode;
            assertEquals(action, picker.intent.getAction());
            assertTrue(picker.intent.hasCategory(Intent.CATEGORY_OPENABLE)); assertEquals("application/json", picker.intent.getType());
        }
        void result(int kind, int result, Intent data) {
            int request = kind == NativeThemeDocuments.OPEN ? openRequest : createRequest;
            assertTrue(NativeThemeDocuments.result(activity, request, result, data));
        }
        void result(int request, Uri uri) { result(request, Activity.RESULT_OK, new Intent().setData(uri)); }
        void finishIo() throws Exception { io.submit(() -> {}).get(5, TimeUnit.SECONDS); }
        void drain() throws Exception { finishIo(); idle(); }
        @Override public void close() throws Exception {
            // 即使断言失败，也先释放栅栏并停止自有线程，再让 TemporaryFolder 删除文件。
            for (GateInput gate : gates) gate.release.countDown();
            NativeThemeDocuments.close(activity);
            try { assertTrue("文档执行器必须在夹具退出前停止", io.awaitTermination(5, TimeUnit.SECONDS)); }
            finally { try { provider.closeDescriptors(); } finally { controller.close(); idle(); } }
        }
    }
    private static final class FaultInput extends FilterInputStream {
        final String failure;
        boolean closed;
        FaultInput(String failure) { super(new ByteArrayInputStream(json())); this.failure = failure; }
        @Override public int read(byte[] bytes, int offset, int length) throws IOException {
            if (failure.equals("read")) throw new IOException("合成读取故障");
            return super.read(bytes, offset, length);
        }
        @Override public void close() throws IOException { closed = true; super.close(); if (failure.equals("close")) throw new IOException("合成关闭故障"); }
    }
    private static final class FaultOutput extends OutputStream {
        final ByteArrayOutputStream bytes = new ByteArrayOutputStream();
        final String failure;
        boolean closed;
        FaultOutput(String failure) { this.failure = failure; }
        @Override public void write(int value) throws IOException { if (failure.equals("write")) throw new IOException("合成写入故障"); bytes.write(value); }
        @Override public void write(byte[] value, int offset, int length) throws IOException {
            if (failure.equals("write")) throw new IOException("合成写入故障"); bytes.write(value, offset, length);
        }
        @Override public void flush() throws IOException { if (failure.equals("flush")) throw new IOException("合成刷新故障"); }
        @Override public void close() throws IOException { closed = true; if (failure.equals("close")) throw new IOException("合成关闭故障"); }
    }
    private static final class GateInput extends FilterInputStream {
        final CountDownLatch entered = new CountDownLatch(1), release = new CountDownLatch(1);
        volatile boolean closed, timedOut;
        GateInput() { super(new ByteArrayInputStream(json())); }
        @Override public int read(byte[] bytes, int offset, int length) throws IOException {
            entered.countDown();
            try { if (!release.await(5, TimeUnit.SECONDS)) { timedOut = true; throw new IOException("合成读取未被释放"); } }
            catch (InterruptedException interrupted) { Thread.currentThread().interrupt(); throw new IOException(interrupted); }
            if (closed) throw new IOException("读取已取消");
            return super.read(bytes, offset, length);
        }
        @Override public void close() throws IOException { closed = true; release.countDown(); super.close(); }
    }

    @Test public void streamEnforcesByteBoundaryBeforeParsingAndRejectsMalformedUtf8AndDuplicateKeys() throws Exception {
        assertEquals("Shared", NativeThemeDocuments.read(new ByteArrayInputStream(json())).name);
        byte[] bom = ("\uFEFF" + new String(json(), StandardCharsets.UTF_8)).getBytes(StandardCharsets.UTF_8);
        assertEquals("Shared", NativeThemeDocuments.read(new ByteArrayInputStream(bom)).name);
        byte[] exact = new byte[65_536]; java.util.Arrays.fill(exact, (byte) ' '); System.arraycopy(json(), 0, exact, 0, json().length);
        assertEquals("Shared", NativeThemeDocuments.read(new ByteArrayInputStream(exact)).name);
        final int[] read = {0};
        InputStream endless = new InputStream() {
            public int read() { read[0]++; return ' '; }
            public int read(byte[] bytes, int start, int length) { read[0] += length; java.util.Arrays.fill(bytes, start, start + length, (byte) ' '); return length; }
        };
        assertThrows(IOException.class, () -> NativeThemeDocuments.read(endless)); assertEquals(65_537, read[0]);
        assertThrows(IOException.class, () -> NativeThemeDocuments.read(new ByteArrayInputStream(new byte[] {(byte) 0xC3, (byte) 0x28})));
        assertThrows(IOException.class, () -> NativeThemeDocuments.read(new ByteArrayInputStream("{\"version\":1,\"name\":\"a\",\"name\":\"b\",\"base\":\"spool\"}".getBytes(StandardCharsets.UTF_8))));
    }
    @Test public void systemDocumentIntentsUseJsonAndExportOnlyThemeFile() throws Exception {
        try (Fixture f = new Fixture()) {
            f.open();
            f.documents.export(f.client, theme(), f::notice);
            var create = Shadows.shadowOf(f.activity).getNextStartedActivityForResult(); assertNotNull(create);
            assertEquals(Intent.ACTION_CREATE_DOCUMENT, create.intent.getAction()); assertEquals("Shared.json", create.intent.getStringExtra(Intent.EXTRA_TITLE));
            assertEquals(3, NativeThemeLibrary.json(theme()).length()); assertFalse(NativeThemeLibrary.json(theme()).has("id")); assertFalse(NativeThemeLibrary.json(theme()).has("revision"));
            assertTrue(f.imported.isEmpty()); assertTrue(f.notices.isEmpty());
        }
    }
    @Test public void contentResolverImportsOnIoThenDeliversOnceOnMainAndClosesOwnedResources() throws Exception {
        try (Fixture f = new Fixture()) {
            f.open(); f.documents.cancel(new Object());
            f.result(NativeThemeDocuments.OPEN, SOURCE); f.finishIo();
            assertTrue("IO 完成不能直接在后台回调 UI", f.imported.isEmpty()); idle();
            assertEquals(1, f.imported.size()); assertEquals("Shared", f.imported.get(0).name); assertTrue(f.notices.isEmpty());
            assertEquals(1, f.provider.queries); assertEquals(List.of("r"), f.provider.modes); f.provider.assertClosed();
            f.result(NativeThemeDocuments.OPEN, SOURCE); f.drain(); assertEquals(1, f.imported.size()); assertEquals(1, f.provider.queries);
        }
    }
    @Test public void contentResolverExportsOnlyWhitelistedThemeFieldsAndTruncatesExistingDocument() throws Exception {
        try (Fixture f = new Fixture()) {
            var theme = NativeThemeFile.parse("{\"version\":1,\"name\":\"共享 / theme: 青\",\"base\":\"forest\",\"light\":{\"accent\":\"#397257\"},\"dark\":{\"accent\":\"#7ac49d\",\"border\":\"#556677\"}}");
            var record = new NativeThemeLibrary.Record("private-library-id", theme, 23);
            Files.writeString(f.provider.target.toPath(), "旧文档残留不得保留".repeat(1000), StandardCharsets.UTF_8);
            f.documents.export(f.client, record.theme, f::notice);
            var picker = Shadows.shadowOf(f.activity).getNextStartedActivityForResult(); assertNotNull(picker);
            f.createRequest = picker.requestCode;
            assertEquals("共享 _ theme_ 青.json", picker.intent.getStringExtra(Intent.EXTRA_TITLE));
            f.result(NativeThemeDocuments.CREATE, TARGET); f.finishIo(); assertTrue(f.notices.isEmpty()); idle();
            assertEquals(List.of("Theme exported."), f.notices); assertTrue(f.imported.isEmpty()); assertEquals(List.of("wt"), f.provider.modes);
            byte[] exported = Files.readAllBytes(f.provider.target.toPath());
            assertEquals(NativeThemeLibrary.json(theme).toString().getBytes(StandardCharsets.UTF_8).length, exported.length);
            JSONObject file = new JSONObject(new String(exported, StandardCharsets.UTF_8));
            assertEquals(Set.of("version", "name", "base", "light", "dark"), keys(file));
            assertEquals(Set.of("accent"), keys(file.getJSONObject("light"))); assertEquals(Set.of("accent", "border"), keys(file.getJSONObject("dark")));
            var parsed = NativeThemeFile.parse(file.toString()); assertEquals(theme.name, parsed.name); assertEquals(theme.base, parsed.base);
            assertEquals(theme.light, parsed.light); assertEquals(theme.dark, parsed.dark); f.provider.assertClosed();
            f.result(NativeThemeDocuments.CREATE, TARGET); f.drain(); assertEquals(1, f.notices.size()); assertEquals(1, f.provider.modes.size());
        }
    }
    @Test public void cancelledOrInvalidSelectionsNeverOpenAStreamAndFreshRequestsStillWork() throws Exception {
        for (boolean importing : new boolean[] {true, false}) for (int mode = 0; mode < 5; mode++) try (Fixture f = new Fixture()) {
            if (importing) f.open(); else f.export();
            int request = importing ? NativeThemeDocuments.OPEN : NativeThemeDocuments.CREATE;
            Intent data = mode == 1 ? null : mode == 2 ? new Intent() : new Intent().setData(mode == 3 ? Uri.fromFile(f.provider.source) : mode == 4 ? Uri.parse("https://invalid.example/theme.json") : SOURCE);
            f.result(request, mode == 0 ? Activity.RESULT_CANCELED : Activity.RESULT_OK, data); f.drain();
            assertTrue(f.imported.isEmpty()); assertEquals(mode == 0 ? List.of() : List.of(importing ? INVALID : EXPORT_FAILED), f.notices);
            assertEquals(0, f.provider.queries); assertTrue(f.provider.modes.isEmpty());
            f.notices.clear(); f.open(); f.result(NativeThemeDocuments.OPEN, SOURCE); f.drain();
            assertEquals(1, f.imported.size()); assertTrue(f.notices.isEmpty()); f.provider.assertClosed();
        }
    }
    @Test public void providerMetadataOpenAndReadFailuresReportFailureWithoutImportAndAllowRetry() throws Exception {
        for (int mode = 0; mode < 7; mode++) try (Fixture f = new Fixture()) {
            if (mode == 0) f.provider.size = (long) NativeThemeDocuments.MAXIMUM_BYTES + 1;
            if (mode == 1) {
                byte[] oversized = new byte[NativeThemeDocuments.MAXIMUM_BYTES + 1]; java.util.Arrays.fill(oversized, (byte) ' ');
                System.arraycopy(json(), 0, oversized, 0, json().length); Files.write(f.provider.source.toPath(), oversized); f.provider.size = 1L;
            }
            if (mode == 2) Files.write(f.provider.source.toPath(), new byte[] {(byte) 0xc3, (byte) 0x28});
            if (mode == 3) f.provider.queryFailure = true;
            if (mode == 4) f.provider.openFailure = true;
            FaultInput stream = mode >= 5 ? new FaultInput(mode == 5 ? "read" : "close") : null;
            if (stream != null) Shadows.shadowOf(f.activity.getContentResolver()).registerInputStream(INJECTED, stream);
            f.open(); f.result(NativeThemeDocuments.OPEN, stream == null ? SOURCE : INJECTED); f.drain();
            assertTrue("失败模式=" + mode, f.imported.isEmpty()); assertEquals(List.of(INVALID), f.notices); f.provider.assertClosed();
            if (mode == 0 || mode == 3 || mode == 4) assertTrue(f.provider.descriptors.isEmpty());
            if (stream != null) assertTrue("读取或关闭失败仍必须关闭自有流", stream.closed);
            f.provider.queryFailure = false; f.provider.openFailure = false; f.provider.size = null;
            Files.write(f.provider.source.toPath(), json()); f.notices.clear(); f.open(); f.result(NativeThemeDocuments.OPEN, SOURCE); f.drain();
            assertEquals(1, f.imported.size()); assertTrue(f.notices.isEmpty()); f.provider.assertClosed();
        }
    }
    @Test public void outputOpenWriteFlushAndCloseFailuresNeverAnnounceExportSuccessAndAllowRetry() throws Exception {
        for (String failure : List.of("open", "write", "flush", "close")) try (Fixture f = new Fixture()) {
            FaultOutput stream = new FaultOutput(failure);
            if (failure.equals("open")) f.provider.openFailure = true;
            else Shadows.shadowOf(f.activity.getContentResolver()).registerOutputStream(INJECTED, stream);
            f.export(); f.result(NativeThemeDocuments.CREATE, failure.equals("open") ? TARGET : INJECTED); f.drain();
            assertEquals(List.of(EXPORT_FAILED), f.notices); assertTrue(f.imported.isEmpty());
            if (!failure.equals("open")) assertTrue("写入、刷新或关闭失败仍必须关闭自有流", stream.closed);
            f.provider.openFailure = false; f.notices.clear(); f.export(); f.result(NativeThemeDocuments.CREATE, TARGET); f.drain();
            assertEquals(List.of("Theme exported."), f.notices); f.provider.assertClosed();
        }
    }
    @Test public void dispatcherIgnoresUnrelatedReplacedCancelledAndClosedPickerResults() throws Exception {
        try (Fixture f = new Fixture()) {
            assertFalse(NativeThemeDocuments.result(f.activity, 17, Activity.RESULT_OK, new Intent().setData(SOURCE)));
            f.open(); f.export(); f.result(NativeThemeDocuments.OPEN, SOURCE); f.drain();
            assertTrue(f.imported.isEmpty()); assertTrue(f.notices.isEmpty()); assertEquals(0, f.provider.queries); assertTrue(f.provider.modes.isEmpty());
            f.result(NativeThemeDocuments.CREATE, TARGET); f.drain(); assertEquals(List.of("Theme exported."), f.notices);
            f.notices.clear(); f.open(); f.documents.cancel(f.client); f.result(NativeThemeDocuments.OPEN, SOURCE); f.drain();
            f.open(); NativeThemeDocuments.close(f.activity); f.result(NativeThemeDocuments.OPEN, SOURCE); idle();
            assertTrue(f.imported.isEmpty()); assertTrue(f.notices.isEmpty()); assertEquals(0, f.provider.queries); f.provider.assertClosed();
        }
    }
    @Test public void sameKindReplacementNeverRoutesOldPickerResultToNewRequest() throws Exception {
        for (boolean importing : new boolean[] {true, false}) for (boolean cancel : new boolean[] {true, false}) try (Fixture f = new Fixture()) {
            if (importing) f.open(); else f.export();
            int old = importing ? f.openRequest : f.createRequest;
            if (cancel) f.documents.cancel(f.client);
            if (importing) f.open(); else f.export();
            int current = importing ? f.openRequest : f.createRequest;
            assertNotEquals(old, current);
            assertTrue(NativeThemeDocuments.result(f.activity, old, Activity.RESULT_OK, new Intent().setData(SOURCE)));
            f.drain();
            assertTrue(f.imported.isEmpty()); assertTrue(f.notices.isEmpty());
            assertEquals(0, f.provider.queries); assertTrue(f.provider.modes.isEmpty());
            f.result(importing ? NativeThemeDocuments.OPEN : NativeThemeDocuments.CREATE, importing ? SOURCE : TARGET);
            f.drain();
            if (importing) assertEquals(1, f.imported.size()); else assertEquals(List.of("Theme exported."), f.notices);
            f.provider.assertClosed();
        }
    }
    @Test public void cancelledQueuedIoNeverQueriesOrTruncatesProviderDocuments() throws Exception {
        for (boolean importing : new boolean[] {true, false}) try (Fixture f = new Fixture()) {
            GateInput gate = new GateInput(); f.gates.add(gate);
            f.io.execute(() -> {
                gate.entered.countDown();
                try { gate.timedOut = !gate.release.await(5, TimeUnit.SECONDS); }
                catch (InterruptedException interrupted) { Thread.currentThread().interrupt(); }
            });
            await(gate.entered);
            Files.writeString(f.provider.target.toPath(), "Existing document");
            if (importing) f.open(); else f.export();
            f.result(importing ? NativeThemeDocuments.OPEN : NativeThemeDocuments.CREATE, importing ? SOURCE : TARGET);
            f.documents.cancel(f.client); gate.release.countDown(); f.drain();
            assertFalse(gate.timedOut); assertEquals("Existing document", Files.readString(f.provider.target.toPath()));
            assertEquals(0, f.provider.queries); assertTrue(f.provider.modes.isEmpty());
            assertTrue(f.imported.isEmpty()); assertTrue(f.notices.isEmpty());
        }
    }
    @Test public void cancellingClosingOrReplacingAnActiveReadClosesTheStreamAndDiscardsItsLateFailure() throws Exception {
        for (int mode = 0; mode < 3; mode++) try (Fixture f = new Fixture()) {
            GateInput stream = new GateInput(); f.gates.add(stream);
            Shadows.shadowOf(f.activity.getContentResolver()).registerInputStream(INJECTED, stream);
            f.open(); f.result(NativeThemeDocuments.OPEN, INJECTED); await(stream.entered);
            List<String> nextNotices = new ArrayList<>();
            if (mode == 0) f.documents.cancel(f.client);
            else if (mode == 1) NativeThemeDocuments.close(f.activity);
            else { f.documents.export(new Object(), theme(), nextNotices::add); f.assertPicker(NativeThemeDocuments.CREATE, Intent.ACTION_CREATE_DOCUMENT); }
            assertTrue("取消必须立即关闭阻塞中的自有流", stream.closed);
            if (mode == 1) assertTrue(f.io.awaitTermination(5, TimeUnit.SECONDS)); else f.finishIo();
            idle(); assertFalse(stream.timedOut); assertTrue(f.imported.isEmpty()); assertTrue(f.notices.isEmpty()); assertTrue(nextNotices.isEmpty());
            if (mode == 2) {
                f.result(NativeThemeDocuments.CREATE, TARGET); f.drain(); assertEquals(List.of("Theme exported."), nextNotices);
            }
            f.provider.assertClosed();
        }
    }
    @Test public void completedIoCallbacksQueuedBeforeCancelCloseOrReplacementNeverReachOldOrNewClients() throws Exception {
        for (boolean importing : new boolean[] {true, false}) for (int mode = 0; mode < 3; mode++) try (Fixture f = new Fixture()) {
            if (importing) f.open(); else f.export();
            f.result(importing ? NativeThemeDocuments.OPEN : NativeThemeDocuments.CREATE, importing ? SOURCE : TARGET); f.finishIo();
            List<NativeThemeFile.Theme> nextImported = new ArrayList<>(); List<String> nextNotices = new ArrayList<>();
            if (mode == 0) f.documents.cancel(f.client);
            else if (mode == 1) NativeThemeDocuments.close(f.activity);
            else {
                f.documents.open(new Object(), nextImported::add, nextNotices::add); f.assertPicker(NativeThemeDocuments.OPEN, Intent.ACTION_OPEN_DOCUMENT);
            }
            idle(); assertTrue(f.imported.isEmpty()); assertTrue(f.notices.isEmpty()); assertTrue(nextImported.isEmpty()); assertTrue(nextNotices.isEmpty());
            if (mode == 2) {
                f.result(NativeThemeDocuments.OPEN, SOURCE); f.drain(); assertEquals(1, nextImported.size()); assertTrue(nextNotices.isEmpty());
            }
            f.provider.assertClosed();
        }
    }
}
