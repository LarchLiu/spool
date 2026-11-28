package com.cloudgeek.spool.android;

import static org.junit.Assert.*;
import android.app.Activity;
import android.net.Uri;
import android.net.http.SslCertificate;
import android.net.http.SslError;
import android.view.View;
import android.webkit.SslErrorHandler;
import android.webkit.WebResourceRequest;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.Shadows;
import org.robolectric.android.controller.ActivityController;
import org.robolectric.annotation.Config;

@RunWith(org.robolectric.RobolectricTestRunner.class)
@Config(sdk = {26, 35})
public class NativeWebSessionTest {
    private WebResourceRequest request(String target, boolean main, boolean gesture) {
        return new WebResourceRequest() {
            public Uri getUrl() { return Uri.parse(target); }
            public boolean isForMainFrame() { return main; }
            public boolean isRedirect() { return false; }
            public boolean hasGesture() { return gesture; }
            public String getMethod() { return "GET"; }
            public Map<String, String> getRequestHeaders() { return Map.of(); }
        };
    }

    @Test public void websitesUseSystemWebViewWithoutWorkspaceHeadersOrNativeInterfaces() {
        try (ActivityController<Activity> activity = Robolectric.buildActivity(Activity.class).setup()) {
            NativeWebSession session = new NativeWebSession(activity.get()); session.activate(true);
            session.navigate("https://example.com/a%2Fb?q=a%26b#details");
            var browser = Shadows.shadowOf(session.view);
            assertEquals(session.url, browser.getLastLoadedUrl());
            assertTrue(browser.getLastAdditionalHttpHeaders() == null || browser.getLastAdditionalHttpHeaders().isEmpty());
            assertNull(browser.getJavascriptInterface("SpoolMermaid"));
            assertNull(browser.getJavascriptInterface("spoolnet"));
            WebSettings settings = session.view.getSettings();
            assertTrue(settings.getJavaScriptEnabled()); assertTrue(settings.getDomStorageEnabled());
            assertFalse(settings.getAllowFileAccess()); assertFalse(settings.getAllowContentAccess());
            assertFalse(settings.getJavaScriptCanOpenWindowsAutomatically()); assertFalse(settings.supportMultipleWindows());
            assertEquals(WebSettings.MIXED_CONTENT_NEVER_ALLOW, settings.getMixedContentMode());
            assertFalse(android.webkit.CookieManager.getInstance().acceptThirdPartyCookies(session.view));
            session.close(); assertTrue(browser.wasDestroyCalled());
        }
    }

    @Test public void normalNavigationStaysInsideAndOnlyExplicitSupportedAppLinksLeave() {
        try (ActivityController<Activity> activity = Robolectric.buildActivity(Activity.class).setup()) {
            NativeWebSession session = new NativeWebSession(activity.get()); session.activate(true);
            List<String> external = new ArrayList<>();
            session.listener = new NativeWebSession.Listener() {
                public void changed() {}
                public void external(String address) { external.add(address); }
            };
            session.navigate("https://example.com/");
            var client = Shadows.shadowOf(session.view).getWebViewClient();
            assertFalse(client.shouldOverrideUrlLoading(session.view, request("https://other.example.com/next", true, true)));
            assertFalse(client.shouldOverrideUrlLoading(session.view, request("http://localhost:5173/", true, false)));
            for (String target : List.of("file:///data/private", "content://private/file", "javascript:alert(1)",
                    "intent://example.com", "data:text/html,test", "https://user:secret@example.com/", "https://example.com/%0a"))
                assertTrue(client.shouldOverrideUrlLoading(session.view, request(target, true, true)));
            String email = "mailto:team@example.com";
            assertTrue(client.shouldOverrideUrlLoading(session.view, request(email, false, true)));
            assertTrue(client.shouldOverrideUrlLoading(session.view, request(email, true, false)));
            assertTrue(external.isEmpty());
            assertTrue(client.shouldOverrideUrlLoading(session.view, request(email, true, true)));
            assertEquals(List.of(email), external);
            session.activate(false);
            client.shouldOverrideUrlLoading(session.view, request(email, true, true));
            assertEquals(1, external.size()); session.close();
        }
    }

    private void rejectCertificate(WebView view, WebViewClient client, String url) {
        SslErrorHandler handler = org.robolectric.util.ReflectionHelpers.callConstructor(SslErrorHandler.class);
        // Certificate contents are unused; avoid platform-specific X.509 parsing in Robolectric.
        SslCertificate certificate = new SslCertificate(null, null, new java.util.Date(0), new java.util.Date(1000));
        SslError error = new SslError(SslError.SSL_UNTRUSTED, certificate, url);
        client.onReceivedSslError(view, handler, error);
        assertTrue(Shadows.shadowOf(handler).wasCancelCalled());
        assertFalse(Shadows.shadowOf(handler).wasProceedCalled());
    }

    @Test public void certificateErrorsAreCanceledWithoutReportingSubresourcesAsPageFailures() {
        try (ActivityController<Activity> activity = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(activity.get(), false, "en");
            NativeFileModel model = new NativeFileModel("");
            NativeWebPanel panel = new NativeWebPanel(ui, model, ignored -> {}, () -> {}, () -> {});
            activity.get().setContentView(panel); panel.activate(true);
            String page = "https://example.com/";
            panel.navigate(page);
            WebView view = model.webSession.view;
            WebViewClient client = Shadows.shadowOf(view).getWebViewClient();
            client.onPageStarted(view, page, null);
            rejectCertificate(view, client, "https://example.com/image.png");
            assertEquals(View.GONE, panel.error.getVisibility());
            client.onPageCommitVisible(view, page);
            rejectCertificate(view, client, page);
            assertEquals(View.GONE, panel.error.getVisibility());

            String redirect = "https://untrusted.example.com/page#details";
            assertFalse(client.shouldOverrideUrlLoading(view, request(redirect, true, false)));
            rejectCertificate(view, client, "https://untrusted.example.com/page");
            assertEquals(View.VISIBLE, panel.error.getVisibility());
            assertEquals(redirect, panel.address.getText().toString());
            panel.refresh.performClick();
            assertEquals(redirect, Shadows.shadowOf(view).getLastLoadedUrl());
            assertEquals(View.GONE, panel.error.getVisibility());
            panel.navigate(page);

            // Error details are unused; only the WebView's frame signal drives this UI.
            client.onReceivedError(view, request(page, false, false), null);
            assertEquals(View.GONE, panel.error.getVisibility());
            client.onReceivedError(view, request(page, true, false), null);
            assertEquals(View.VISIBLE, panel.error.getVisibility());
            model.closeWeb();
        }
    }

    @Test public void refreshRetriesTheFailedMainFrameRatherThanThePreviousDocument() {
        try (ActivityController<Activity> activity = Robolectric.buildActivity(Activity.class).setup()) {
            NativeWebSession session = new NativeWebSession(activity.get()); session.activate(true);
            String previous = "https://example.com/loaded";
            String failed = "https://example.com/unreachable";
            session.navigate(previous);
            var browser = Shadows.shadowOf(session.view);
            WebViewClient client = browser.getWebViewClient();
            client.onPageCommitVisible(session.view, previous);
            client.onPageFinished(session.view, previous);
            client.onReceivedError(session.view, request(failed, true, false), null);
            client.doUpdateVisitedHistory(session.view, previous, false);
            client.onPageFinished(session.view, previous);
            assertEquals(previous, browser.getLastLoadedUrl());
            assertTrue(session.failed);
            assertEquals(failed, session.url);

            session.reload();
            assertFalse(session.failed);
            assertEquals(failed, browser.getLastLoadedUrl());
            assertEquals(0, browser.getReloadInvocations());
            session.close();
        }
    }

    @Test public void addressTracksPageNavigationAndBrowserActionUsesTheCommittedAddress() {
        try (ActivityController<Activity> activity = Robolectric.buildActivity(Activity.class).setup()) {
            NativeUi ui = new NativeUi(activity.get(), false, "en");
            NativeFileModel model = new NativeFileModel("");
            List<String> external = new ArrayList<>();
            NativeWebPanel panel = new NativeWebPanel(ui, model, external::add, () -> {}, () -> {});
            activity.get().setContentView(panel); panel.activate(true); panel.navigate("https://example.com/");
            String redirected = "https://example.com/redirected?q=a%26b";
            var browser = Shadows.shadowOf(model.webSession.view);
            browser.getWebViewClient().onPageStarted(model.webSession.view, redirected, null);
            assertEquals(redirected, panel.address.getText().toString());
            panel.externalButton.performClick(); assertEquals(List.of(redirected), external);
            panel.address.setText("Unsubmitted draft");
            browser.getWebViewClient().doUpdateVisitedHistory(model.webSession.view, redirected + "#section", false);
            assertEquals("Unsubmitted draft", panel.address.getText().toString());
            assertEquals(redirected + "#section", model.webSession.url);
            model.closeWeb();
        }
    }

    @Test public void backRefreshPauseAndRendererRecoveryPreserveTheSessionWithoutLeakingTheView() {
        try (ActivityController<Activity> activity = Robolectric.buildActivity(Activity.class).setup()) {
            NativeWebSession session = new NativeWebSession(activity.get()); session.activate(true);
            session.navigate("https://example.com/");
            WebView original = session.view; var browser = Shadows.shadowOf(original);
            browser.setCanGoBack(true); assertTrue(session.back()); assertEquals(1, browser.getGoBackInvocations());
            session.reload(); assertEquals(1, browser.getReloadInvocations());
            session.activate(false); assertTrue(browser.wasOnPauseCalled()); assertFalse(session.back());
            session.activate(true); assertTrue(browser.wasOnResumeCalled());
            assertTrue(browser.getWebViewClient().onRenderProcessGone(original, null));
            assertTrue(session.failed); assertNull(session.view); assertTrue(browser.wasDestroyCalled());
            session.reload(); assertNotNull(session.view); assertNotSame(original, session.view);
            assertEquals("https://example.com/", Shadows.shadowOf(session.view).getLastLoadedUrl());
            var recovered = Shadows.shadowOf(session.view);
            session.close(); assertTrue(recovered.wasDestroyCalled());
            session.navigate("https://ignored.example.com/"); assertNull(session.view);
        }
    }
}
