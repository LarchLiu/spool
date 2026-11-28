package com.cloudgeek.spool.android;

import android.annotation.SuppressLint;
import android.content.Context;
import android.net.Uri;
import android.net.http.SslError;
import android.view.ViewGroup;
import android.webkit.GeolocationPermissions;
import android.webkit.PermissionRequest;
import android.webkit.RenderProcessGoneDetail;
import android.webkit.SslErrorHandler;
import android.webkit.ValueCallback;
import android.webkit.WebBackForwardList;
import android.webkit.WebChromeClient;
import android.webkit.WebHistoryItem;
import android.webkit.WebResourceError;
import android.webkit.WebResourceRequest;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import java.nio.charset.StandardCharsets;
import java.util.Objects;

/** A user-selected website, independent from the authenticated Go workspace transport. */
final class NativeWebSession {
    interface Listener { void changed(); void external(String url); }
    private static final int MAX_URL_BYTES = 8192;
    private final Context context;
    WebView view;
    Listener listener;
    String url = "";
    private String pendingPage;
    boolean active, failed, closed;

    NativeWebSession(Context context) { this.context = context; }

    static String webURL(String address) {
        if (address == null || address.length() > MAX_URL_BYTES || !address.matches("(?is)^https?://.*")) return null;
        String target = Uri.parse(address).normalizeScheme().toString();
        return target.getBytes(StandardCharsets.UTF_8).length <= MAX_URL_BYTES && NativeExternalLink.allowed(target) ? target : null;
    }

    @SuppressLint("SetJavaScriptEnabled")
    private boolean prepare() {
        if (closed) return false;
        if (view != null) return true;
        try {
            WebView browser = new WebView(context);
            WebSettings settings = browser.getSettings();
            settings.setJavaScriptEnabled(true);
            settings.setDomStorageEnabled(true);
            settings.setAllowFileAccess(false);
            settings.setAllowContentAccess(false);
            settings.setMixedContentMode(WebSettings.MIXED_CONTENT_NEVER_ALLOW);
            settings.setSafeBrowsingEnabled(true);
            settings.setBuiltInZoomControls(true);
            settings.setDisplayZoomControls(false);
            settings.setUseWideViewPort(true);
            settings.setLoadWithOverviewMode(true);
            settings.setSupportMultipleWindows(false);
            settings.setJavaScriptCanOpenWindowsAutomatically(false);
            android.webkit.CookieManager.getInstance().setAcceptThirdPartyCookies(browser, false);
            // Never add a JavaScript interface or workspace cookies/headers here.
            browser.setWebChromeClient(new WebChromeClient() {
                @Override public void onPermissionRequest(PermissionRequest request) { request.deny(); }
                @Override public void onGeolocationPermissionsShowPrompt(String origin, GeolocationPermissions.Callback callback) {
                    callback.invoke(origin, false, false);
                }
                @Override public boolean onShowFileChooser(WebView owner, ValueCallback<Uri[]> callback, FileChooserParams parameters) {
                    callback.onReceiveValue(null); return true;
                }
            });
            browser.setWebViewClient(new WebViewClient() {
                @Override public boolean shouldOverrideUrlLoading(WebView owner, WebResourceRequest request) {
                    Uri address = request.getUrl();
                    String target = address.toString();
                    String accepted = webURL(target);
                    if (accepted != null) {
                        if (owner == view && request.isForMainFrame() && !samePage(url, accepted)) pendingPage = accepted;
                        return false;
                    }
                    String scheme = address.getScheme();
                    if (owner == view && active && request.isForMainFrame() && request.hasGesture() && listener != null
                            && !"http".equalsIgnoreCase(scheme) && !"https".equalsIgnoreCase(scheme) && NativeExternalLink.allowed(target))
                        listener.external(target);
                    return true;
                }
                @Override public void onPageStarted(WebView owner, String address, android.graphics.Bitmap favicon) {
                    if (owner != view) return;
                    String target = webURL(address);
                    if (target == null) return;
                    pendingPage = url = target; failed = false; changed();
                }
                @Override public void onPageCommitVisible(WebView owner, String address) {
                    if (owner == view && samePage(pendingPage, address)) pendingPage = null;
                }
                @Override public void doUpdateVisitedHistory(WebView owner, String address, boolean reload) {
                    if (owner == view) committed(address);
                }
                @Override public void onPageFinished(WebView owner, String address) {
                    if (owner != view) return;
                    if (samePage(pendingPage, address)) pendingPage = null;
                    committed(address);
                }
                @Override public void onReceivedError(WebView owner, WebResourceRequest request, WebResourceError error) {
                    if (owner == view && request.isForMainFrame()) reportFailure(request.getUrl().toString());
                }
                @Override public void onReceivedSslError(WebView owner, SslErrorHandler handler, SslError error) {
                    handler.cancel();
                    // This callback has no frame flag. A canceled certificate request may not be
                    // reported by onReceivedError; use only the pending top-level URL as a fallback.
                    if (owner == view && samePage(pendingPage, error.getUrl())) reportFailure(pendingPage);
                }
                @Override public boolean onRenderProcessGone(WebView owner, RenderProcessGoneDetail detail) {
                    if (owner == view) {
                        view = null; remove(owner); owner.destroy(); reportFailure(null);
                    }
                    return true;
                }
            });
            view = browser;
            if (!active) browser.onPause();
            return true;
        } catch (RuntimeException unavailable) {
            failed = true; changed(); return false;
        }
    }

    private void committed(String address) {
        String target = webURL(address);
        // WebView may finish or update history for the old/error document after a failure.
        if (!failed && target != null) { url = target; changed(); }
    }
    private void changed() { if (listener != null) listener.changed(); }
    private void reportFailure(String address) {
        String target = webURL(address);
        if (pendingPage != null && (target == null || samePage(pendingPage, target))) target = pendingPage;
        if (target != null) url = target;
        pendingPage = null; failed = true; changed();
    }
    private static boolean samePage(String expected, String address) {
        if (expected == null || address == null) return false;
        Uri first = Uri.parse(expected).normalizeScheme(), second = Uri.parse(address).normalizeScheme();
        if (first.getHost() == null || !first.getHost().equalsIgnoreCase(second.getHost()) || !Objects.equals(first.getScheme(), second.getScheme())) return false;
        int defaultPort = "https".equals(first.getScheme()) ? 443 : 80;
        int firstPort = first.getPort(), secondPort = second.getPort();
        String firstPath = first.getEncodedPath(), secondPath = second.getEncodedPath();
        return (firstPort < 0 ? defaultPort : firstPort) == (secondPort < 0 ? defaultPort : secondPort)
                && Objects.equals(firstPath == null || firstPath.isEmpty() ? "/" : firstPath, secondPath == null || secondPath.isEmpty() ? "/" : secondPath)
                && Objects.equals(first.getEncodedQuery(), second.getEncodedQuery());
    }

    void navigate(String address) {
        String target = webURL(address);
        if (closed || target == null) return;
        pendingPage = url = target; failed = false;
        if (prepare()) { changed(); view.loadUrl(target); }
    }
    void reload() {
        if (closed || url.isEmpty()) return;
        // getUrl() still points at the previous document if navigation failed before commit.
        if (failed || view == null) navigate(url);
        else {
            String current = webURL(view.getUrl());
            pendingPage = current == null ? url : current;
            changed(); view.reload();
        }
    }
    boolean back() {
        if (!active || view == null || !view.canGoBack()) return false;
        WebBackForwardList history = view.copyBackForwardList();
        int index = history.getCurrentIndex();
        WebHistoryItem previous = index > 0 ? history.getItemAtIndex(index - 1) : null;
        pendingPage = previous == null ? null : webURL(previous.getUrl());
        view.goBack(); return true;
    }
    void activate(boolean value) {
        active = value && !closed;
        if (view != null) { if (active) view.onResume(); else view.onPause(); }
    }
    void detach(Listener owner) {
        if (listener != owner) return;
        listener = null; activate(false);
        if (view != null) remove(view);
    }
    void close() {
        closed = true; listener = null; active = false;
        if (view != null) { WebView previous = view; view = null; previous.stopLoading(); remove(previous); previous.destroy(); }
    }
    private static void remove(WebView view) {
        if (view.getParent() instanceof ViewGroup) ((ViewGroup) view.getParent()).removeView(view);
    }
}
