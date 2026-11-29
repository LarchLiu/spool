package com.cloudgeek.spool.android;

import android.app.Dialog;
import android.graphics.Typeface;
import android.graphics.Insets;
import android.os.Build;
import android.os.Handler;
import android.os.Looper;
import android.view.*;
import android.widget.*;
import java.util.*;
import java.util.function.Consumer;
import org.json.*;

/** Bundled Wiki plugin's native container. All reads use the host's authorized
 * project-plugin bridge; no chat selection or provider state is accessed here. */
final class NativeWikiReader extends Dialog {
    final LinearLayout shell, body, toolbar;
    final ScrollView scroll;
    private final NativeUi ui;
    private final NativeUi disclosureUi;
    private final NativeFileBrowser.Read read;
    private final Consumer<String> external;
    private final String project, account, endpoint;
    private final Handler main = new Handler(Looper.getMainLooper());
    private JSONObject bundle;
    private LinkedHashMap<String, JSONObject> documents = new LinkedHashMap<>();
    private String path = "index.md", revision = "", mode = "Read", query = "", headingPath = "", headingContent = "";
    private final Map<String, Integer> positions = new HashMap<>();
    private final Set<String> collapsedDocumentGroups = new HashSet<>(), collapsedSearchGroups = new HashSet<>();
    private final List<View> headings = new ArrayList<>();
    private final TextView title, notice;
    private int epoch, viewEpoch;
    private boolean closed, loadingBundle, relatedExpanded, referencesExpanded;
    private String loadError;
    private Runnable refreshDetail;
    private final Runnable polling = () -> { if (!closed && isShowing()) load(false); };

    NativeWikiReader(NativeUi ui, String project, String account, String name, String server,
                     NativeFileBrowser.Read read, Consumer<String> external) {
        super(ui.context); this.ui = ui; this.project = project; this.account = account; this.read = read; this.external = external;
        // Plugin disclosures must not invoke the host chat's scroll hooks.
        disclosureUi = new NativeUi(ui.context, ui.dark, ui.locale);
        endpoint = "/api/project-plugins/" + android.net.Uri.encode(project) + "/wiki";
        requestWindowFeature(Window.FEATURE_NO_TITLE);
        shell = ui.column(); shell.setBackgroundColor(ui.surface);
        shell.setOnApplyWindowInsetsListener((view, insets) -> {
            if (Build.VERSION.SDK_INT >= 30) { Insets safe = insets.getInsets(WindowInsets.Type.systemBars() | WindowInsets.Type.displayCutout() | WindowInsets.Type.ime()); view.setPadding(safe.left, safe.top, safe.right, safe.bottom); }
            else view.setPadding(insets.getSystemWindowInsetLeft(), insets.getSystemWindowInsetTop(), insets.getSystemWindowInsetRight(), insets.getSystemWindowInsetBottom());
            return insets;
        });
        LinearLayout header = ui.row(); header.setPadding(ui.dp(12), ui.dp(7), ui.dp(12), ui.dp(7));
        header.addView(ui.icon("back", 18, ui.t("Back"), this::back));
        LinearLayout identity = ui.column(); identity.setPadding(ui.dp(10), 0, ui.dp(6), 0);
        title = ui.bold(name + " · Wiki", 15); title.setSingleLine(true); title.setEllipsize(android.text.TextUtils.TruncateAt.END); identity.addView(title);
        identity.addView(ui.text(server, 10, ui.muted)); header.addView(identity, new LinearLayout.LayoutParams(0, -2, 1));
        header.addView(ui.icon("refresh", 17, ui.t("Refresh"), () -> load(true)));
        header.addView(ui.icon("close", 18, ui.t("Close"), this::dismiss)); shell.addView(header); shell.addView(ui.divider());
        toolbar = ui.row(); toolbar.setPadding(ui.dp(6), ui.dp(4), ui.dp(6), ui.dp(4));
        HorizontalScrollView tabs = new HorizontalScrollView(ui.context); tabs.setHorizontalScrollBarEnabled(false); tabs.addView(toolbar); shell.addView(tabs);
        notice = ui.text("", 11, ui.muted); notice.setPadding(ui.dp(18), ui.dp(9), ui.dp(18), ui.dp(9)); notice.setBackgroundColor(ui.sidebar); notice.setVisibility(View.GONE); notice.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE); shell.addView(notice);
        scroll = new ScrollView(ui.context); scroll.setFillViewport(true);
        body = ui.column(); body.setPadding(ui.dp(20), ui.dp(24), ui.dp(20), ui.dp(32)); scroll.addView(body, new ScrollView.LayoutParams(-1, -2)); shell.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));
        scroll.setOnScrollChangeListener((view, x, y, oldX, oldY) -> { if (mode.equals("Read")) positions.put(path, y); });
        setContentView(shell); setCanceledOnTouchOutside(false);
        Window window = getWindow();
        if (window != null) { window.setBackgroundDrawableResource(android.R.color.transparent); window.setSoftInputMode(WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE); if (Build.VERSION.SDK_INT >= 30) window.setDecorFitsSystemWindows(false); window.setStatusBarColor(ui.surface); window.setNavigationBarColor(ui.surface); window.getDecorView().setSystemUiVisibility(ui.dark ? 0 : View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR | View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR); }
        setOnKeyListener((dialog, code, event) -> { if (code != KeyEvent.KEYCODE_ESCAPE && code != KeyEvent.KEYCODE_BACK) return false; if (event.getAction() == KeyEvent.ACTION_UP) back(); return true; });
        render();
    }
    @Override public void show() { ui.dismissMenus(); super.show(); Window window = getWindow(); if (window != null) { window.getDecorView().setPadding(0, 0, 0, 0); window.setLayout(-1, -1); } load(true); }
    @Override public void onWindowFocusChanged(boolean focused) { super.onWindowFocusChanged(focused); if (closed) return; main.removeCallbacks(polling); if (focused && isShowing()) main.post(polling); }
    @Override public void dismiss() { closed = true; epoch++; main.removeCallbacksAndMessages(null); refreshDetail = null; bundle = null; documents.clear(); headings.clear(); headingContent=""; body.removeAllViews(); super.dismiss(); }
    private void back() { if (!mode.equals("Read")) selectTab("Read"); else dismiss(); }
    private void selectTab(String tab) { refreshDetail = null; mode = tab; render(); }
    private String url(String suffix) { return endpoint + suffix + (suffix.contains("?") ? "&" : "?") + "account=" + android.net.Uri.encode(account); }
    private String readError(Exception error) {
        return ui.t(error == null || error.getMessage() == null ? "Project plugin is unavailable" : error.getMessage());
    }
    private void load(boolean manual) {
        if (closed || !manual && loadingBundle) return;
        int request = ++epoch;
        Runnable requestedDetail = refreshDetail;
        loadingBundle = true;
        if (manual && bundle == null) { loadError = null; render(); }
        main.removeCallbacks(polling);
        read.read(url("?revision=" + android.net.Uri.encode(revision)), (value, error) -> {
            if (closed || request != epoch) return;
            loadingBundle = false;
            if (error != null || value == null || !account.equals(value.optString("account_id")) || !project.equals(value.optString("project_id"))) {
                bundle = null; documents.clear(); headings.clear(); headingContent="";
                loadError = readError(error);
                render();
            } else {
                boolean recovering = bundle == null;
                boolean changed = recovering || !bundle.toString().equals(value.toString());
                loadError = null;
                bundle = value; documents = NativeWikiModel.documents(value);
                title.setText(value.optString("project_name") + " · Wiki");
                if (!documents.containsKey(path)) path = documents.containsKey("index.md") ? "index.md" : documents.keySet().stream().findFirst().orElse("");
                // A background bundle check must not replace the open detail or interrupt its read.
                if (refreshDetail != null) {
                    updateNotice();
                    if (recovering || manual && requestedDetail == refreshDetail) refreshDetail.run();
                } else if (changed || manual) render();
            }
            main.postDelayed(polling, 30_000);
        });
    }
    private void updateNotice() {
        String message = "";
        if (bundle != null) {
            String status = bundle.optString("status");
            message = bundle.optBoolean("updating") ? ui.t("Wiki is updating. Showing the last published version.") : status.equals("unverified") ? ui.t("Imported snapshot · not validated") : status.equals("unversioned") ? ui.t("Unversioned Wiki · update it to start recording history.") : "";
            if (!revision.isEmpty()) message = ui.t("Viewing a saved version") + " · " + revision;
        }
        notice.setText(message); notice.setVisibility(message.isEmpty() ? View.GONE : View.VISIBLE);
    }
    private void renderToolbar() {
        toolbar.removeAllViews();
        for (String tab : new String[]{"Documents", "Read", "Source", "Contents", "History"}) {
            Button button = ui.quietButton(ui.t(tab), () -> selectTab(tab)); button.setTextSize(11); button.setSelected(mode.equals(tab)); button.setTextColor(mode.equals(tab) ? ui.primary : ui.muted); toolbar.addView(button);
        }
    }
    private void render() { render(""); }
    private void render(String anchor) {
        int renderedView = ++viewEpoch;
        renderToolbar(); updateNotice();
        body.removeAllViews();
        if (bundle == null) {
            if (loadError != null) { heading(ui.t("Wiki unavailable")); paragraph(loadError); }
            else if (loadingBundle) paragraph(ui.t("Loading…"));
            return;
        }
        if (documents.isEmpty() && !mode.equals("History")) { heading(ui.t("Your project, documented.")); paragraph(ui.t(bundle.optBoolean("updating") ? "The first Wiki is being generated. Refresh after it is published." : "Create a Wiki from the chat to explore business domains, flows and source evidence.")); code("/wiki create"); paragraph(ui.t("Use / → Wiki → Create Wiki in the project chat.")); return; }
        switch (mode) {
            case "Documents": documentList(); break;
            case "History": history(); break;
            case "Contents": contents(); break;
            case "Source": heading(documents.get(path).optString("title")); code(documents.get(path).optString("content")); break;
            case "Read": renderDocument(anchor, renderedView); break;
        }
        if (!mode.equals("Read")) scroll.post(() -> { if (!closed && renderedView == viewEpoch) scroll.scrollTo(0, 0); });
    }
    private void renderDocument(String anchor, int renderedView) {
        JSONObject document = documents.get(path); if (document == null) return;
        TextView meta = ui.text(path, 10, ui.muted); body.addView(meta); body.addView(ui.space(18));
        LinearLayout markdown = NativeMarkdown.view(ui, NativeWikiModel.evidence(document.optString("content")), false, this::openLink); body.addView(markdown);
        headings.clear(); collectHeadings(markdown); headingPath=path; headingContent=document.optString("content");
        body.addView(ui.space(24)); body.addView(ui.divider());
        JSONObject state = bundle.optJSONObject("state");
        if (state != null) paragraph(ui.t("Source baseline") + " · " + state.optString("source_sha") + (state.optBoolean("source_dirty") ? " · " + ui.t("Working changes included") : ""));
        View target = anchor.isEmpty() ? null : findHeading(anchor);
        int y = positions.getOrDefault(path, 0);
        if (target == null) scroll.post(() -> { if (!closed && renderedView == viewEpoch) scroll.scrollTo(0, y); });
        else androidx.core.view.OneShotPreDrawListener.add(markdown, () -> { if (!closed && renderedView == viewEpoch) jump(target); });
    }
    private void documentList() {
        EditText search = new EditText(ui.context); search.setSingleLine(true); search.setTextSize(13); search.setTextColor(ui.text); search.setHintTextColor(ui.muted); search.setHint(ui.t("Search documents")); search.setContentDescription(ui.t("Search documents")); search.setText(query); body.addView(search, new LinearLayout.LayoutParams(-1, -2));
        LinearLayout list = ui.column(); body.addView(list);
        Runnable filter = () -> {
            list.removeAllViews(); String needle = query.toLowerCase(Locale.ROOT);
            Map<String,List<JSONObject>> groups = new LinkedHashMap<>();
            for (String label : new String[]{"Overview", "Business domains", "Business flows", "Diagrams and models"}) groups.put(label, new ArrayList<>());
            for (JSONObject d : documents.values()) {
                if (!(d.optString("title") + "\n" + d.optString("path") + "\n" + d.optString("content")).toLowerCase(Locale.ROOT).contains(needle)) continue;
                String p = d.optString("path");
                String label = !p.contains("/") ? "Overview" : p.startsWith("domains/") ? "Business domains" : p.startsWith("flows/") ? "Business flows" : "Diagrams and models";
                groups.get(label).add(d);
            }
            Set<String> collapsed = query.isEmpty() ? collapsedDocumentGroups : collapsedSearchGroups;
            for (Map.Entry<String,List<JSONObject>> group : groups.entrySet()) {
                if (group.getValue().isEmpty()) continue;
                String label = group.getKey();
                disclosure(list, label, "file-text", group.getValue().size(), !collapsed.contains(label), expanded -> {
                    if (expanded) collapsed.remove(label); else collapsed.add(label);
                }, content -> {
                    for (JSONObject d : group.getValue()) content.addView(ui.quietButton(d.optString("title"), () -> open(d.optString("path"))), new LinearLayout.LayoutParams(-1,-2));
                });
            }
            if (list.getChildCount() == 0) list.addView(ui.text(ui.t("No matching documents"), 12, ui.muted));
        };
        search.addTextChangedListener(new android.text.TextWatcher() { public void beforeTextChanged(CharSequence s,int start,int count,int after){} public void onTextChanged(CharSequence s,int start,int before,int count){query = s.toString();collapsedSearchGroups.clear();filter.run();} public void afterTextChanged(android.text.Editable text){} }); filter.run();
    }
    private void open(String next) { open(next, ""); }
    private void open(String next, String anchor) { path = next; refreshDetail = null; mode = "Read"; render(anchor); }
    private void openLink(String href) {
        if (href.startsWith("#wiki-source=")) { NativeWikiModel.Ref ref = NativeWikiModel.reference(android.net.Uri.decode(href.substring(13))); if (ref != null) source(ref); return; }
        String next = NativeWikiModel.resolve(path, href);
        if (documents.containsKey(next)) {
            int hash = href.indexOf('#');
            open(next, hash < 0 ? "" : android.net.Uri.decode(href.substring(hash + 1)));
        } else if (href.startsWith("https://") || href.startsWith("http://")) external.accept(href);
    }
    private View findHeading(String anchor) {
        Set<String> used = new HashSet<>();
        Map<String, Integer> nextSuffix = new HashMap<>();
        for (View view : headings) if (view instanceof TextView) {
            String slug = ((TextView) view).getText().toString().toLowerCase(Locale.ROOT).trim()
                    .replaceAll("[^\\p{L}\\p{N}_\\-\\s]", "").replaceAll("\\s", "-");
            if (slug.isEmpty()) slug = "section";
            String id = slug;
            if (!used.add(id)) {
                int suffix = nextSuffix.getOrDefault(slug, 1);
                do { id = slug + "-" + suffix++; } while (!used.add(id));
                nextSuffix.put(slug, suffix);
            }
            if (anchor.equals(id)) return view;
        }
        return null;
    }
    private void collectHeadings(View view) { if (String.valueOf(view.getTag()).matches("markdown:h[1-6]")) headings.add(view); if (view instanceof ViewGroup) { ViewGroup group=(ViewGroup)view; for (int i=0;i<group.getChildCount();i++) collectHeadings(group.getChildAt(i)); } }
    private void jump(View view) { int y=0; for (View current=view; current!=scroll && current.getParent() instanceof View; current=(View)current.getParent()) y+=current.getTop(); scroll.scrollTo(0,Math.max(0,y-ui.dp(20))); }
    private void contents() {
        JSONObject d=documents.get(path); heading(ui.t("On this page"));
        // Headings come from actual rendered Markdown views, including setext.
        if (!headingPath.equals(path) || !headingContent.equals(d.optString("content"))) { LinearLayout markdown=NativeMarkdown.view(ui, NativeWikiModel.evidence(d.optString("content")), false, this::openLink); headings.clear(); collectHeadings(markdown); headingPath=path; headingContent=d.optString("content"); }
        List<View> toc=new ArrayList<>(headings);
        for (int i=0;i<toc.size();i++) if (toc.get(i) instanceof TextView) { String label=((TextView)toc.get(i)).getText().toString(); final int at=i; action(label,()->{mode="Read";render();body.post(()->{if(at<headings.size())jump(headings.get(at));});}); }
        Map<String,String> related = NativeWikiModel.related(d,bundle);
        disclosure("Related content", "git-branch", related.size(), relatedExpanded, value -> relatedExpanded=value, content -> {
            for (Map.Entry<String,String> e : related.entrySet()) {
                content.addView(ui.quietButton(documents.get(e.getKey()).optString("title"),()->open(e.getKey())), new LinearLayout.LayoutParams(-1,-2));
                content.addView(ui.text(ui.t(e.getValue()),11,ui.muted));
            }
            if (related.isEmpty()) content.addView(ui.text(ui.t("No linked documents"),12,ui.muted));
        });
        List<NativeWikiModel.Ref> references = NativeWikiModel.references(d,bundle);
        if (!references.isEmpty()) disclosure("Source evidence", "code-xml", references.size(), referencesExpanded, value -> referencesExpanded=value, content -> {
            for (NativeWikiModel.Ref ref : references) content.addView(ui.quietButton(ref.value(),()->source(ref)),new LinearLayout.LayoutParams(-1,-2));
        });
    }
    private void disclosure(String label, String symbol, int count, boolean expanded, Consumer<Boolean> remember, Consumer<LinearLayout> populate) {
        disclosure(body, label, symbol, count, expanded, remember, populate);
    }
    private void disclosure(LinearLayout parent, String label, String symbol, int count, boolean expanded, Consumer<Boolean> remember, Consumer<LinearLayout> populate) {
        LinearLayout content=ui.column();
        content.setPadding(ui.dp(12),ui.dp(6),0,ui.dp(14));
        content.setVisibility(expanded?View.VISIBLE:View.GONE);
        NativeDisclosureRow toggle=new NativeDisclosureRow(disclosureUi,ui.t(label),symbol,String.valueOf(count),false,true,expanded,()->{});
        toggle.setTag("wiki:"+label);
        toggle.setContentDescription(ui.t(label)+" · "+count);
        toggle.setOnClickListener(view->{
            boolean next=!toggle.isSelected(); remember.accept(next); toggle.setExpanded(next);
            if(next&&content.getChildCount()==0)populate.accept(content);
            content.setVisibility(next?View.VISIBLE:View.GONE);
        });
        parent.addView(toggle,new LinearLayout.LayoutParams(-1,ui.dp(44)));
        parent.addView(content,new LinearLayout.LayoutParams(-1,-2));
        if(expanded)populate.accept(content);
    }
    private void showDetail(String detail, Runnable refresh) {
        mode = detail;
        refreshDetail = refresh;
        renderToolbar();
        refresh.run();
    }
    private void source(NativeWikiModel.Ref ref) {
        showDetail("Evidence", () -> loadSource(ref));
    }
    private void sourceHeader(NativeWikiModel.Ref ref) {
        body.removeAllViews();
        heading(ref.value());
        paragraph(ui.t("Current source file. It may differ from the Wiki source baseline."));
    }
    private void loadSource(NativeWikiModel.Ref ref) {
        int request = ++viewEpoch;
        sourceHeader(ref);
        paragraph(ui.t("Loading…"));
        read.read(url("/source?path=" + android.net.Uri.encode(ref.path)), (file, error) -> {
            if (closed || request != viewEpoch) return;
            sourceHeader(ref);
            if (error != null) { paragraph(readError(error)); return; }
            if (file == null || !file.optString("kind").equals("text")) { paragraph(ui.t("Text preview unavailable")); return; }
            if (file.optBoolean("truncated")) paragraph(ui.t("File preview is truncated"));
            String[] lines = file.optString("content").split("\n", -1);
            StringBuilder numbered = new StringBuilder();
            for (int i = 0; i < lines.length; i++) numbered.append(i + 1).append("  ").append(lines[i]).append('\n');
            code(numbered.toString());
            scroll.post(() -> { if (!closed && request == viewEpoch) scroll.scrollTo(0, Math.max(0, ui.dp((ref.line - 5) * 20))); });
        });
    }
    private void history() {
        heading(ui.t("Version history"));paragraph(ui.t("Saved Wiki snapshots, independent of source commits."));
        if (bundle.optBoolean("history_incomplete")) paragraph(ui.t("Wiki history is incomplete. Some saved versions are unavailable."));
        if(!revision.isEmpty())action(ui.t("Back to latest"),()->{revision="";mode="Read";load(true);});
        JSONArray revisions=bundle.optJSONArray("revisions");if(revisions==null||revisions.length()==0){paragraph(ui.t("No saved versions yet. Update the Wiki to begin recording history."));return;}
        for(int i=0;i<revisions.length();i++){
            JSONObject r=revisions.optJSONObject(i);if(r==null)continue;String id=r.optString("revision_id");
            body.addView(ui.space(16));heading(r.optString("created_at"));
            String kind=r.optString("kind");
            paragraph(ui.t(kind.equals("revise")?"Revised":kind.equals("create")?"Created":kind.equals("regenerate")?"Regenerated":kind.equals("import")?"Imported":"Updated"));
            paragraph(r.optString("summary"));paragraph(id+" · "+ui.t("Source baseline")+" "+r.optString("source_sha"));
            if(!r.optString("validation").equals("passed"))paragraph(ui.t("Imported snapshot · not validated"));
            revisionContext(r.optJSONObject("revision_context"));
            action(ui.t("Read"),()->{revision=id;mode="Read";load(true);});body.addView(ui.divider());
        }
        if (revisions.length() > 1) comparisonControls(revisions);
    }
    private void comparisonControls(JSONArray revisions) {
        heading(ui.t("Compare versions"));
        String[] ids = new String[revisions.length()];
        for (int i = 0; i < ids.length; i++) ids[i] = revisions.optJSONObject(i).optString("revision_id");
        String[] selected = {ids[1], ids[0]};
        Button compare = ui.button(ui.t("Compare"), true, () -> compare(selected[0], selected[1]));
        compare.setMinimumHeight(ui.dp(48));
        NativeSelect[] fields = new NativeSelect[2];
        for (int i = 0; i < fields.length; i++) {
            int index = i;
            String label = ui.t(i == 0 ? "From" : "To");
            paragraph(label);
            fields[i] = new NativeSelect(ui, label, selected[i], ids, ids, false, value -> {
                selected[index] = value;
                fields[index].bind(value);
                compare.setEnabled(!selected[0].equals(selected[1]));
            });
            fields[i].setMinimumHeight(ui.dp(48));
            body.addView(fields[i], new LinearLayout.LayoutParams(-1, -2));
        }
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-2, -2);
        params.gravity = Gravity.END;
        body.addView(compare, params);
    }
    private void revisionContext(JSONObject revisionContext) {
        if(revisionContext==null)return;
        JSONArray requests=revisionContext.optJSONArray("requests");if(requests==null)return;
        disclosure("Revision requests and results","file-text",requests.length(),false,value->{},content->{
            content.addView(ui.text(ui.t("Revision task ID")+" · "+revisionContext.optString("id"),11,ui.muted));
            String previous=revisionContext.optString("previous_revision_id","");
            if(!previous.isEmpty()&&!previous.equals("null"))content.addView(ui.text(ui.t("Previous revision in this task")+" · "+previous,11,ui.muted));
            for(int i=0;i<requests.length();i++){
                JSONObject request=requests.optJSONObject(i);if(request==null)continue;
                content.addView(ui.space(16));
                String status=request.optString("status"),label=status.equals("applied")?"Applied":status.equals("partial")?"Partially applied":status.equals("not_applied")?"Not applied":status.equals("superseded")?"Superseded":"Pending";
                content.addView(ui.bold(ui.t("Request {number}","number",i+1)+" · "+ui.t(label),12));
                if(!request.isNull("context")&&!request.optString("context").isEmpty()){
                    content.addView(ui.text(ui.t("Clarification context"),10,ui.muted));
                    content.addView(requestText(request.optString("context"),ui.muted));
                }
                // Render saved requests as selectable plain text; historical
                // links and markup must not become commands or source actions.
                TextView original=requestText(request.optString("text"),ui.text);
                original.setBackgroundColor(ui.sidebar);original.setPadding(ui.dp(10),ui.dp(10),ui.dp(10),ui.dp(10));
                content.addView(original,new LinearLayout.LayoutParams(-1,-2));
                String received=request.optString("received_at","");String ref=request.optString("message_ref","");
                if(received.equals("null"))received="";if(ref.equals("null"))ref="";
                if(!received.isEmpty()||!ref.isEmpty())content.addView(ui.text(received+(ref.isEmpty()?"":" · "+ref),10,ui.muted));
                content.addView(requestText(request.optString("resolution"),ui.muted));
                JSONArray files=request.optJSONArray("files");
                if(files!=null&&files.length()>0){List<String> names=new ArrayList<>();for(int j=0;j<files.length();j++)names.add(files.optString(j));content.addView(requestText(ui.t("Affected documents")+" · "+String.join(", ",names),ui.muted));}
            }
        });
    }
    private TextView requestText(String text,int color) {
        TextView view=ui.text(text,12,color);view.setTextIsSelectable(true);view.setPadding(0,ui.dp(6),0,ui.dp(8));view.setLineSpacing(ui.dp(3),1);return view;
    }
    private void compare(String oldID, String nextID) {
        if (!oldID.equals(nextID)) showDetail("Comparison", () -> loadComparison(oldID, nextID));
    }
    private void comparisonHeader(String oldID, String nextID) {
        body.removeAllViews();
        heading(ui.t("Compare versions"));
        paragraph(oldID + " → " + nextID);
    }
    private void loadComparison(String oldID, String nextID) {
        int request = ++viewEpoch;
        comparisonHeader(oldID, nextID);
        paragraph(ui.t("Loading…"));
        read.read(url("?revision=" + android.net.Uri.encode(oldID)), (older, error) -> {
            if (closed || request != viewEpoch) return;
            if (error != null || older == null) { comparisonHeader(oldID, nextID); paragraph(readError(error)); return; }
            read.read(url("?revision=" + android.net.Uri.encode(nextID)), (newer, failure) -> {
                if (closed || request != viewEpoch) return;
                comparisonHeader(oldID, nextID);
                if (failure != null || newer == null) { paragraph(readError(failure)); return; }
                renderComparison(older, newer);
            });
        });
    }
    private void renderComparison(JSONObject older, JSONObject newer) {
        body.addView(NativeMarkdown.view(ui, newer.optString("changes"), false, this::openLink));
        Map<String, JSONObject> a = NativeWikiModel.documents(older), b = NativeWikiModel.documents(newer);
        TreeSet<String> paths = new TreeSet<>(a.keySet());
        paths.addAll(b.keySet());
        int count = 0;
        for (String p : paths) {
            String before = a.containsKey(p) ? a.get(p).optString("content") : "";
            String after = b.containsKey(p) ? b.get(p).optString("content") : "";
            if (before.equals(after)) continue;
            count++;
            heading((!a.containsKey(p) ? ui.t("Added") : !b.containsKey(p) ? ui.t("Removed") : ui.t("Modified")) + " · " + p);
            HorizontalScrollView horizontal = new HorizontalScrollView(ui.context);
            horizontal.addView(new NativeUnifiedDiff(ui, NativeWikiModel.patch(before, after)));
            body.addView(horizontal, new LinearLayout.LayoutParams(-1, -2));
        }
        paragraph(ui.t("{count} changed documents", "count", count));
        graphDiff(older.optJSONObject("graph"), newer.optJSONObject("graph"));
    }
    private void graphDiff(JSONObject older,JSONObject newer) {
        Map<String,String> a=graphIndex(older),b=graphIndex(newer);TreeSet<String> ids=new TreeSet<>(a.keySet());ids.addAll(b.keySet());List<String> changed=new ArrayList<>();for(String id:ids)if(!Objects.equals(a.get(id),b.get(id)))changed.add((!a.containsKey(id)?ui.t("Added"):!b.containsKey(id)?ui.t("Removed"):ui.t("Modified"))+" · "+id);heading(ui.t("{count} graph changes","count",changed.size()));for(String text:changed)paragraph(text);
    }
    private static Map<String,String> graphIndex(JSONObject graph) {Map<String,String> result=new TreeMap<>();if(graph!=null)for(Iterator<String> keys=graph.keys();keys.hasNext();){String group=keys.next();JSONArray entries=graph.optJSONArray(group);if(entries!=null)for(int i=0;i<entries.length();i++){JSONObject e=entries.optJSONObject(i);if(e!=null&&!e.optString("id").isEmpty())result.put(group+"/"+e.optString("id"),canonical(e));}}return result;}
    private static String canonical(Object value) {if(value instanceof JSONObject){JSONObject object=(JSONObject)value;TreeMap<String,String> sorted=new TreeMap<>();for(Iterator<String> keys=object.keys();keys.hasNext();){String key=keys.next();sorted.put(key,canonical(object.opt(key)));}return sorted.toString();}if(value instanceof JSONArray){JSONArray array=(JSONArray)value;List<String> list=new ArrayList<>();for(int i=0;i<array.length();i++)list.add(canonical(array.opt(i)));return list.toString();}return String.valueOf(value);}
    private void heading(String text) {TextView view=ui.bold(text,18);view.setPadding(0,ui.dp(12),0,ui.dp(10));body.addView(view);}
    private void paragraph(String text) {TextView view=ui.text(text==null?"":text,12,ui.muted);view.setPadding(0,ui.dp(4),0,ui.dp(9));view.setTextIsSelectable(true);body.addView(view);}
    private void action(String text,Runnable action) {body.addView(ui.quietButton(text,action),new LinearLayout.LayoutParams(-1,-2));}
    private void code(String text) {TextView view=ui.text(text,12,ui.text);view.setTypeface(Typeface.MONOSPACE);view.setTextIsSelectable(true);view.setPadding(ui.dp(12),ui.dp(12),ui.dp(12),ui.dp(12));view.setBackgroundColor(ui.sidebar);view.setLineSpacing(ui.dp(3),1);HorizontalScrollView horizontal=new HorizontalScrollView(ui.context);horizontal.addView(view);body.addView(horizontal,new LinearLayout.LayoutParams(-1,-2));}
}
