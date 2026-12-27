package com.cloudgeek.spool.android;

import java.util.*;
import java.util.regex.*;
import org.commonmark.node.AbstractVisitor;
import org.commonmark.node.Code;
import org.commonmark.node.FencedCodeBlock;
import org.commonmark.node.IndentedCodeBlock;
import org.commonmark.node.Node;
import org.commonmark.node.SourceSpan;
import org.commonmark.parser.IncludeSourceSpans;
import org.commonmark.parser.Parser;
import org.json.*;

/** Project-scoped #thread completion composed with the existing agent menu. */
final class NativeKanbanMentions implements NativeComposerCommands.ClientMenu {
    // Use an explicit script property: Android's ICU does not accept the JDK's IsHan alias.
    private static final Pattern REFERENCE = Pattern.compile("(?:^|[\\s(（\\p{sc=Han}])#([^\\s#`]*)$");
    static final class Range {
        final int start, end; final String query;
        Range(int start, int end, String query) { this.start=start; this.end=end; this.query=query; }
    }
    private static final Parser MARKDOWN = Parser.builder()
            .includeSourceSpans(IncludeSourceSpans.BLOCKS_AND_INLINES).build();

    private static List<SourceSpan> codeSpans(String text) {
        if (text.indexOf('#') < 0) return Collections.emptyList();
        List<SourceSpan> spans = new ArrayList<>();
        MARKDOWN.parse(text).accept(new AbstractVisitor() {
            private void add(Node code) { spans.addAll(code.getSourceSpans()); }
            @Override public void visit(Code code) { add(code); }
            @Override public void visit(FencedCodeBlock code) { add(code); }
            @Override public void visit(IndentedCodeBlock code) { add(code); }
        });
        return spans;
    }

    static Range range(String text, int caret) { return range(text, caret, null); }

    private static Range range(String text, int caret, List<SourceSpan> spans) {
        if (caret < 0 || caret > text.length()) return null;
        Matcher match = REFERENCE.matcher(text).region(0, caret);
        if (!match.find() || match.end() != caret) return null;
        int start = match.start(1) - 1;
        // Parse the whole draft; an inline span's closing backticks can follow the caret.
        for (SourceSpan span : spans == null ? codeSpans(text) : spans) {
            if (span.getInputIndex() > start) break;
            if (start < span.getInputIndex() + span.getLength()) return null;
        }
        return new Range(start, caret, match.group(1));
    }

    private String analyzedText;
    private List<SourceSpan> analyzedSpans;
    private List<SourceSpan> draftCodeSpans(String text) {
        if (!text.equals(analyzedText)) {
            analyzedSpans = codeSpans(text);
            analyzedText = text;
        }
        return analyzedSpans;
    }
    private final NativeUi ui;
    private final NativeDomainPresentation chrome;
    private final NativeUi.Composer composer;
    private final NativeFileBrowser.Read read;
    private final NativeComposerCommands.ClientMenu fallback;
    private String scope="", project="", key="", next="";
    private boolean enabled, loading;
    private int generation;
    private JSONArray items=new JSONArray();
    private String error="", headerKey="";
    private List<JSONObject> chosen=new ArrayList<>();
    private List<JSONObject> draftContext=new ArrayList<>();
    private final NativeKanbanNavigation conversation;
    private String conversationScope="", conversationPath="";
    private boolean conversationActive;
    private final Runnable refreshConversation=this::refreshConversation;
    private final android.widget.LinearLayout header;
    private static final Pattern NUMBER=Pattern.compile("#([1-9][0-9]*)");
    private List<int[]> references(String text) {
        List<int[]> result = new ArrayList<>();
        List<SourceSpan> spans = draftCodeSpans(text);
        Matcher match = NUMBER.matcher(text);
        Matcher reference = REFERENCE.matcher(text);
        int spanIndex = 0;
        while (match.find()) {
            int start = match.start(), end = match.end();
            while (spanIndex < spans.size()) {
                SourceSpan span = spans.get(spanIndex);
                if (span.getInputIndex() + span.getLength() > start) break;
                spanIndex++;
            }
            if (spanIndex < spans.size() && spans.get(spanIndex).getInputIndex() <= start) continue;
            int before = start == 0 ? 0 : text.offsetByCodePoints(start, -1);
            boolean boundary = end == text.length() || Character.isWhitespace(text.charAt(end))
                    || "()（）[]【】{}，。！？、;；:：,.!?\"'".indexOf(text.charAt(end)) >= 0
                    || Character.UnicodeScript.of(text.charAt(end)) == Character.UnicodeScript.HAN;
            if (boundary && reference.region(before, end).find() && reference.start(1) - 1 == start) {
                try { result.add(new int[]{Integer.parseInt(match.group(1)), start, end}); }
                catch (NumberFormatException ignored) {}
            }
        }
        return result;
    }
    private void renderHeader(String text) {
        Set<Integer> numbers=new LinkedHashSet<>();for(int[] reference:references(text))numbers.add(reference[0]);
        chosen.removeIf(thread -> !numbers.contains(thread.optInt("number")));
        Map<String,JSONObject> known=new LinkedHashMap<>();Set<String> associated=new HashSet<>();
        JSONObject page=conversationActive&&conversation.error(conversationPath).isEmpty()?conversation.page(conversationPath):null;
        JSONArray linked=page==null?null:page.optJSONArray("items");
        if(linked!=null)for(int i=0;i<linked.length();i++){
            JSONObject thread=linked.optJSONObject(i);if(thread==null)continue;
            known.put(thread.optString("id"),thread);associated.add(thread.optString("id"));
        }
        if(enabled)for(List<JSONObject> group:List.of(draftContext,chosen))for(JSONObject thread:group)known.putIfAbsent(thread.optString("id"),thread);
        String signature=scope+"\n"+project+"\n"+enabled+"\n"+associated+"\n"+known;
        if(signature.equals(headerKey))return;headerKey=signature;header.removeAllViews();
        for(JSONObject thread:known.values()){
            int number=thread.optInt("number");
            NativeComposerChips.Pill row = new NativeComposerChips.Pill(ui);
            android.widget.LinearLayout.LayoutParams hash = new android.widget.LinearLayout.LayoutParams(ui.dp(14), ui.dp(14)); hash.rightMargin = ui.dp(5);
            row.addView(ui.decorativeIcon("hash", 14), hash);
            android.widget.TextView label=chrome.label("#"+number+" "+thread.optString("title"),"text.label");label.setSingleLine(true);label.setEllipsize(android.text.TextUtils.TruncateAt.END);label.setTooltipText("#"+number+" "+thread.optString("title"));
            String itemID = thread.optString("id");
            boolean removable = !associated.contains(itemID);
            android.widget.LinearLayout.LayoutParams title = new android.widget.LinearLayout.LayoutParams(-2, -2); if (removable) title.rightMargin = ui.dp(5);
            row.label(label, title);
            if (removable) {
                NativeUi.IconButton remove = chrome.icon("close", 12, ui.t("Remove reference to {thread}", "thread", "#" + number), () -> {
                    chosen.removeIf(selection -> itemID.equals(selection.optString("id")));
                    draftContext.removeIf(selection -> itemID.equals(selection.optString("id")));
                    renderHeader(composer.input.getText().toString());
                });
                remove.setPadding(ui.dp(2), ui.dp(2), ui.dp(2), ui.dp(2));
                row.addView(remove, new android.widget.LinearLayout.LayoutParams(ui.dp(16), ui.dp(16)));
            }
            header.addView(row, new android.widget.LinearLayout.LayoutParams(-2, -2));
        }
        header.setVisibility(header.getChildCount()==0?android.view.View.GONE:android.view.View.VISIBLE);
    }
    NativeKanbanMentions(NativeUi parent, NativeUi.Composer composer, NativeFileBrowser.Read read, NativeComposerCommands.ClientMenu fallback) {
        NativeComposerChips chips = new NativeComposerChips(parent);
        chrome = chips.presentation; NativeUi ui = chrome.ui; this.ui=ui; this.composer=composer; this.read=read; this.fallback=fallback;
        conversation=new NativeKanbanNavigation(read,()->composer.commands.refresh());
        header=chips;header.setPadding(ui.dp(12),0,ui.dp(12),0);chrome.padding(header,12,6);header.setContentDescription(ui.t("Threads"));header.setVisibility(android.view.View.GONE);composer.box.addView(header,0);
        composer.input.selectionChanged=()->composer.commands.refresh();
        composer.addOnAttachStateChangeListener(new android.view.View.OnAttachStateChangeListener() {
            public void onViewAttachedToWindow(android.view.View view) { scheduleConversation(); }
            public void onViewDetachedFromWindow(android.view.View view) {
                enabled=false; generation++;
                bindConversation("","","",new JSONArray(),false);
            }
        });
    }
    void bindConversation(String account, String project, String chat, JSONArray ids, boolean active) {
        String nextScope=account+"\n"+project+"\n"+chat+"\n"+ids;
        active=active&&!chat.isEmpty()&&ids.length()>0;
        if(!conversationScope.equals(nextScope)||conversationActive!=active){
            conversationScope=nextScope;conversationActive=active;
            conversation.scope(nextScope+"\n"+active);
            conversationPath=active?"/api/chats/"+android.net.Uri.encode(chat)+"/kanban-items":"";
            if(active)conversation.load(conversationPath,false);
            scheduleConversation();
        }
        renderHeader(composer.input.getText().toString());
    }
    private void scheduleConversation(){
        composer.removeCallbacks(refreshConversation);
        if(conversationActive&&composer.isAttachedToWindow())composer.postDelayed(refreshConversation,5000);
    }
    private void refreshConversation(){
        if(!conversationActive||!composer.isAttachedToWindow())return;
        conversation.load(conversationPath,false);scheduleConversation();
    }
    void bind(String scope, String project, boolean enabled) {
        boolean same=this.scope.equals(scope)&&this.project.equals(project);
        bind(scope, project, enabled, same?chosen:new ArrayList<>(), same?draftContext:new ArrayList<>());
    }
    void bind(String scope, String project, boolean enabled, List<JSONObject> selections) {
        bind(scope, project, enabled, selections, new ArrayList<>());
    }
    void bind(String scope, String project, boolean enabled, List<JSONObject> selections, List<JSONObject> contextThreads) {
        if (!this.scope.equals(scope)||!this.project.equals(project)||this.enabled&&!enabled) {
            generation++; key=""; items=new JSONArray(); loading=false; next=""; error="";
        }
        chosen=selections;
        draftContext=contextThreads;
        this.scope=scope; this.project=project; this.enabled=enabled;renderHeader(composer.input.getText().toString());
    }
    public List<NativeSlashCommand> suggestions(String text) {
        renderHeader(text);
        Range range=enabled?range(text,composer.input.getSelectionStart(),draftCodeSpans(text)):null;
        if (range==null||project.isEmpty()) return fallback==null?null:fallback.suggestions(text);
        String queryKey=scope+"\n"+project+"\n"+range.query;
        if (!key.equals(queryKey)) { key=queryKey; items=new JSONArray(); next=""; error=""; load("",range.query); }
        List<NativeSlashCommand> rows=new ArrayList<>();
        for(int i=0;i<items.length();i++) {
            JSONObject thread=items.optJSONObject(i);
            rows.add(new NativeSlashCommand("kanban:"+thread.optInt("number"),"#"+thread.optInt("number")+" "+thread.optString("title"),thread.optString("description"),"hash",true,false));
        }
        if(!next.isEmpty()) rows.add(new NativeSlashCommand("kanban-more",ui.t("Show more"),"","columns",!loading,false));
        if(rows.isEmpty()) rows.add(new NativeSlashCommand("kanban-empty",error.isEmpty()?ui.t(loading?"Loading…":"No matching threads"):error,"","columns",false,false));
        return rows;
    }
    private void load(String after,String query) {
        loading=true; int request=++generation;
        read.read("/api/project-plugins/"+android.net.Uri.encode(project)+"/kanban?active=true&search="+android.net.Uri.encode(query)+(after.isEmpty()?"":"&after="+android.net.Uri.encode(after)),(value,failure)->{
            if(request!=generation||!enabled)return;
            loading=false;
            if(failure!=null||value==null) error=failure==null?ui.t("No matching threads"):failure.getMessage();
            else { JSONArray page=value.optJSONArray("items"); if(page!=null)for(int i=0;i<page.length();i++)items.put(page.optJSONObject(i)); next=value.optString("next_cursor"); }
            composer.commands.refresh();
        });
    }
    public void select(NativeSlashCommand command) {
        if(command.name.startsWith("kanban:")) {
            String text=composer.input.getText().toString(); Range range=range(text,composer.input.getSelectionStart()); if(range==null)return;
            int number=Integer.parseInt(command.name.substring(7));
            for(int i=0;i<items.length();i++){JSONObject thread=items.optJSONObject(i);if(thread.optInt("number")==number){chosen.removeIf(previous->previous.optString("id").equals(thread.optString("id")));chosen.add(thread);}}
            String insertion="#"+number+" ";
            composer.input.getText().replace(range.start,range.end,insertion); composer.input.setSelection(range.start+insertion.length());
        } else if(command.name.equals("kanban-more")) {
            Range range=range(composer.input.getText().toString(),composer.input.getSelectionStart()); if(range!=null&&!loading)load(next,range.query);
        } else if(fallback!=null)fallback.select(command);
    }
    public boolean canBack(){return fallback!=null&&fallback.canBack();}
    public boolean back(){return fallback!=null&&fallback.back();}
    public boolean commandsEnabled(){return fallback==null||fallback.commandsEnabled();}

    static JSONArray selectedIDs(List<JSONObject> items) {
        JSONArray ids=new JSONArray();Set<String> seen=new HashSet<>();
        if(items!=null)for(JSONObject thread:items){String id=thread.optString("id");if(!id.isEmpty()&&seen.add(id))ids.put(id);}
        return ids;
    }
}
