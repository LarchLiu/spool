package com.cloudgeek.spool.android;

import android.os.Handler;
import android.os.Looper;
import android.view.*;
import android.view.inputmethod.BaseInputConnection;
import android.widget.*;
import java.util.*;
import java.util.function.Consumer;
import org.json.*;

/** Wiki conversation using the host's floating shell, composer and custom selects. */
// 该控件的有效初始化依赖 NativeUi，专供代码构造，不用于 XML 或布局编辑器反射构造。
@android.annotation.SuppressLint("ViewConstructor")
final class NativeWikiQuestions extends NativeFloatingWindow {
    final LinearLayout log, toolbar;
    final NativeUi.Composer composer;
    final EditText editor;
    final NativeSelect scope;
    interface Pick { void pick(Consumer<JSONArray> done, Consumer<Exception> failed); }
    interface Assets {
        void load(NativeImageResource resource, ImageView target);
        void open(NativeImageResource resource, boolean image);
    }
    private Pick picker;
    private Assets assets;
    private final NativeModelSelection.Memory memory=new NativeModelSelection.Memory();
    private JSONArray files=new JSONArray();
    private JSONObject permissionCatalog;
    private String permission="", effort="";
    private int permissionEpoch;
    private boolean loadingPermission, failedPermission;
    final NativeUi.IconButton send;
    final NativeUi.IconButton supplement, queue;
    private final LinearLayout deliveryControls;
    private boolean wikiSteering;
    private final ScrollView history;
    private final NativeDocumentPresentation questionPresentation;
    private final NativeKeyedViews rows;
    private final NativeIUIContext.Owner intelligentUI;
    private final Map<String, TurnBody> turnBodies = new LinkedHashMap<>();
    private final Set<String> liveTurnBodies = new HashSet<>();
    private String hostIdentity = "";
    private boolean uiRevoked, windowSuspended;
    private final List<QueuedQuestion> queuedQuestions = new ArrayList<>();
    private final Button historyAction;
    private final LinearLayout error;
    private final TextView context;
    private final NativeTurnError.State requestError = new NativeTurnError.State();
    private final Map<String, NativeTurnError.State> turnErrors = new HashMap<>();
    private final NativeFileBrowser.Read read;
    private final NativeFileBrowser.Write write;
    private final Consumer<String> links;
    private final String endpoint;
    private final Handler main = new Handler(Looper.getMainLooper());
    private final List<JSONObject> available = new ArrayList<>();
    private JSONObject chat;
    private NativeImagePreview imagePreview;
    private final NativeImages images = new NativeImages(java.util.concurrent.ForkJoinPool.commonPool(), (NativeImages.Source) value -> { throw new java.io.IOException("Only local attachments are supported"); });
    private String backend="", model="", scopeValue="document", path="", revision="";
    private final TextView working;
    private boolean busy, closed, canAsk, shown=true, pollingNow, loadingHistory, failedHistory, contextAvailable = true;
    private int epoch, historyEpoch;
    private View scrollAnchor;
    private int anchorOffset;
    private boolean scrollPending, followLatest;
    private final ViewTreeObserver.OnPreDrawListener restoreScroll = this::restoreScroll;
    private final Runnable polling=this::poll;

    NativeWikiQuestions(NativeUi parent, String endpoint, NativeFileBrowser.Read read, NativeFileBrowser.Write write, Consumer<String> links) {
        super(parent,null,value->{}); NativeUi ui = this.ui; ui.beforeDisclosure = view -> {};
        this.endpoint=endpoint;this.read=read;this.write=write;this.links=links;
        intelligentUI = new NativeIUIContext.Owner(ui.context);
        setContentDescription(ui.t("Ask Wiki"));
        toolbar=ui.row();toolbar.setPadding(ui.dp(14),ui.dp(6),ui.dp(10),ui.dp(6));
        LinearLayout move=ui.row();move.addView(ui.decorativeIcon("message",17));
        TextView title=presentation.heading(ui.t("Ask Wiki"));LinearLayout.LayoutParams titleAt=new LinearLayout.LayoutParams(0,-2,1);titleAt.leftMargin=ui.dp(10);move.addView(title,titleAt);title.setGravity(Gravity.CENTER_VERTICAL);
        working=presentation.meta("Wiki");move.addView(working);gesture(move,"move");toolbar.addView(move,new LinearLayout.LayoutParams(0,-2,1));
        for(NativeUi.IconButton button:new NativeUi.IconButton[]{presentation.icon("square-pen",17,ui.t("New conversation"),this::newConversation),presentation.icon("close",17,ui.t("Close"),this::hide)}){LinearLayout.LayoutParams at=new LinearLayout.LayoutParams(ui.dp(32),ui.dp(32));at.leftMargin=ui.dp(10);toolbar.addView(button,at);}
        toolbar.setMinimumHeight(ui.dp(44)); presentation.padding(toolbar,6,6);
        sheet.addView(toolbar,new LinearLayout.LayoutParams(-1,-2));sheet.addView(ui.divider());
        scope=new NativeSelect(ui,ui.t("Question scope"),scopeValue,new String[]{"document","project"},new String[]{ui.t("Current document"),ui.t("Entire Wiki")},false,value->{scopeValue=value;scopeBind();});
        scope.setPadding(ui.dp(8),ui.dp(6),ui.dp(8),ui.dp(6)); presentation.padding(scope,6,6);
        LinearLayout scopeRow=ui.row();scopeRow.setPadding(ui.dp(14),ui.dp(9),ui.dp(14),ui.dp(9));scopeRow.addView(ui.decorativeIcon("book_open",13));
        LinearLayout.LayoutParams scopeAt=new LinearLayout.LayoutParams(0,-2,1);scopeAt.leftMargin=ui.dp(8);scopeRow.addView(scope,scopeAt);
        presentation.padding(scopeRow,9,9);
        context=presentation.meta("");context.setSingleLine(true);context.setMaxWidth(ui.dp(90));context.setEllipsize(android.text.TextUtils.TruncateAt.END);LinearLayout.LayoutParams contextAt=new LinearLayout.LayoutParams(-2,-2);contextAt.leftMargin=ui.dp(8);scopeRow.addView(context,contextAt);sheet.addView(scopeRow);sheet.addView(ui.divider());
        history=new NativeDocumentScroll(ui.context);history.setFillViewport(true);history.setContentDescription(ui.t("Wiki conversation"));log=ui.column();log.setPadding(ui.dp(16),ui.dp(16),ui.dp(16),ui.dp(16));presentation.padding(log,16,16);history.addView(log);sheet.addView(history,new LinearLayout.LayoutParams(-1,0,1));
        questionPresentation=new NativeDocumentPresentation(ui,history,history);
        presentation.typography.beforeReflow=questionPresentation::beforeReflow;
        rows = new NativeKeyedViews(log);
        historyAction = presentation.quiet(ui.t("Load older messages"), this::loadOlder);
        historyAction.setAccessibilityLiveRegion(ACCESSIBILITY_LIVE_REGION_POLITE);
        error=ui.column();error.setPadding(ui.dp(14),0,ui.dp(14),0);error.setVisibility(GONE);sheet.addView(error);
        deliveryControls=ui.row();deliveryControls.setGravity(Gravity.END);deliveryControls.setPadding(ui.dp(14),0,ui.dp(14),0);
        supplement=presentation.icon("corner_down_right",18,ui.t("Supplement current Wiki answer"),()->submit("steer"));
        queue=presentation.icon("list_end",18,ui.t("Queue next Wiki question"),()->submit("queue"));
        for(NativeUi.IconButton button:new NativeUi.IconButton[]{supplement,queue}){LinearLayout.LayoutParams at=new LinearLayout.LayoutParams(ui.dp(32),ui.dp(32));at.leftMargin=ui.dp(8);deliveryControls.addView(button,at);}
        sheet.addView(deliveryControls,new LinearLayout.LayoutParams(-1,-2));
        composer=ui.new Composer(ui.t("Ask a question"),this::pickFiles,this::chooseModel,this::choosePermission,this::submit);
        sheet.addView(composer,new LinearLayout.LayoutParams(-1,-2));
        editor=composer.input;presentation.text(editor,"text.input");editor.setContentDescription(ui.t("Ask a question"));editor.setDefaultFocusHighlightEnabled(false);history.setDefaultFocusHighlightEnabled(false);editor.setFilters(new android.text.InputFilter[]{new android.text.InputFilter.LengthFilter(16000)});
        send=composer.send;send.setDefaultFocusHighlightEnabled(false);
        send.setOnClickListener(value->{if(running())stop();else submit();});
        withoutFocusHighlights(this);
        editor.addTextChangedListener(new android.text.TextWatcher(){public void beforeTextChanged(CharSequence s,int start,int count,int after){}public void onTextChanged(CharSequence s,int start,int before,int count){controls();}public void afterTextChanged(android.text.Editable value){}});
        render();
        read.read(url("agents"),(value,failure)->{
            if(closed)return;if(failure!=null||value==null){fail(failure);return;}
            canAsk=value.optBoolean("can_ask");wikiSteering=value.optBoolean("wiki_steering");JSONArray list=value.optJSONArray("agents");
            if(list!=null)for(int i=0;i<list.length();i++){JSONObject a=list.optJSONObject(i);if(a!=null&&(NativeAgentPresentation.nativeAgent(a.optString("backend"))||a.optString("backend").equals("deepseek-harness"))&&a.optBoolean("enabled")&&a.optBoolean("installed"))available.add(a);}
            if(!available.isEmpty())backend=available.get(0).optString("backend");
            if(!available.isEmpty()){JSONObject a=available.get(0),catalog=a.optJSONObject("catalog");JSONArray choices=catalog==null?null:catalog.optJSONArray("models");String id=catalog==null?"":catalog.optString("defaultModel");if(id.isEmpty()&&choices!=null&&choices.length()>0)id=choices.optJSONObject(0).optString("model");NativeModelSelection selected=NativeModelSelection.choose(a,id);model=selected.model;effort=selected.effort;}
            loadPermissions();if(!canAsk)showError(ui.t("Chat creation permission is required to ask Wiki."));controls();
        });
    }
    private void withoutFocusHighlights(View view){view.setDefaultFocusHighlightEnabled(false);if(view instanceof ViewGroup){ViewGroup group=(ViewGroup)view;for(int i=0;i<group.getChildCount();i++)withoutFocusHighlights(group.getChildAt(i));}}
    @Override protected void onMeasure(int widthSpec, int heightSpec) {
        if (editor != null) {
            composer.setFloatingViewportWidth(MeasureSpec.getSize(widthSpec));
            float density = getResources().getDisplayMetrics().density;
            Bounds fitted = fit(bounds, MeasureSpec.getSize(widthSpec) / density, MeasureSpec.getSize(heightSpec) / density);
            float line = editor.getTextSize() * NativeTypography.resolve("text.input", presentation.snapshot().textSize).lineHeight;
            int rows = Math.max(1, Math.min(5, (int) ((ui.dp((float) fitted.height) - presentation.spacing(presentation.snapshot(), 320)) / line)));
            if (editor.getMaxLines() != rows) editor.setMaxLines(rows);
        }
        super.onMeasure(widthSpec, heightSpec);
    }
    private void scopeBind(){scope.bind(scopeValue);}
    private String url(String suffix){int query=endpoint.indexOf('?');return (query<0?endpoint:endpoint.substring(0,query))+"/"+suffix+"?"+(query<0?"":endpoint.substring(query+1)+"&")+"tool_details=lazy";}
    void identity(String identity) {
        String next = identity == null ? "" : identity;
        if (hostIdentity.equals(next)) return;
        hostIdentity = next; uiRevoked = true; epoch++; historyEpoch++;
        busy = pollingNow = loadingHistory = false; resetIntelligentUI();
        if (!closed) render();
    }
    private void resetIntelligentUI() {
        intelligentUI.reset();
        for (TurnBody body : turnBodies.values()) body.invalidateIntelligentUI();
    }
    private void updateIntelligentUIIdentity() {
        intelligentUI.identity(new JSONArray().put(hostIdentity).put(endpoint)
                .put(chat == null ? "" : chat.optString("id"))
                .put(chat == null ? "" : chat.optString("project_id"))
                .put(chat == null ? "" : chat.optString("account_id"))
                .put(chat == null ? "" : chat.optString("account_version")).toString());
    }
    private boolean eligibleChat() {
        if (closed || !shown || windowSuspended || !contextAvailable || uiRevoked || chat == null || !chat.optBoolean("can_read", true) || chat.optBoolean("automation_chat")) return false;
        String plugin = chat.optString("project_plugin"), origin = chat.optString("origin_kind");
        return (plugin.isEmpty() || plugin.equals("wiki"))
                && (origin.isEmpty() || origin.equals("user") || origin.equals("local") || origin.equals("project_plugin"));
    }
    void bind(String path, String title, String revision) {
        boolean changed = !this.revision.equals(revision) || !contextAvailable;
        this.path = path; this.revision = revision; contextAvailable = true;
        if (changed) { resetIntelligentUI(); render(); }
        scope.bindLabel("document",NativeLocalPresentation.compose(ui, ui.t("Current document"), " · ", title));
        context.setText(revision.isEmpty()?ui.t("Latest version"):revision.substring(0,Math.min(16,revision.length())));context.setContentDescription(revision);controls();
    }
    void unbindContext() {
        contextAvailable = false; resetIntelligentUI(); render(); context.setText(ui.t("Wiki unavailable")); controls();
    }
    void reveal(){if(closed)return;boolean opening=!shown;shown=true;setVisibility(VISIBLE);if(opening)render();main.removeCallbacks(polling);poll();if(opening)editor.requestFocus();}
    void hide(){shown=false;resetIntelligentUI();render();setVisibility(GONE);ui.dismissMenus();main.removeCallbacks(polling);}
    void close(){closed=true;resetIntelligentUI();questionPresentation.close();presentation.close();turnBodies.clear();epoch++;historyEpoch++;permissionEpoch++;main.removeCallbacksAndMessages(null);cancelScroll();composer.commands.bind(false,false,false);composer.model.setEnabled(false);composer.permission.setEnabled(false);scope.setEnabled(false);chat=null;turnErrors.clear();queuedQuestions.clear();showError("");files=new JSONArray();images.clear();if(imagePreview!=null){imagePreview.dismiss();imagePreview=null;}rows.begin();rows.end();editor.setText("");}
    @Override protected void onWindowVisibilityChanged(int visibility) {
        super.onWindowVisibilityChanged(visibility);
        if (intelligentUI == null || closed) return;
        boolean suspended = visibility != VISIBLE;
        if (windowSuspended == suspended) return;
        windowSuspended = suspended;
        if (suspended) { resetIntelligentUI(); main.removeCallbacks(polling); }
        render(); if (!suspended) schedulePoll();
    }
    @Override protected void onAttachedToWindow() {
        super.onAttachedToWindow();
        if (intelligentUI != null && !closed && windowSuspended && getWindowVisibility() == VISIBLE) { windowSuspended = false; render(); schedulePoll(); }
    }
    @Override protected void onDetachedFromWindow(){windowSuspended=true;resetIntelligentUI();main.removeCallbacks(polling);super.onDetachedFromWindow();}
    private void newConversation() {
        if (closed || busy || running()) return;
        epoch++; historyEpoch++; pollingNow = loadingHistory = failedHistory = false;
        main.removeCallbacks(polling); cancelScroll(); history.scrollTo(0, 0);
        resetIntelligentUI(); chat = null; turnErrors.clear(); uiRevoked = false; showError(""); loadPermissions(); render();
    }
    private JSONObject agent(){for(JSONObject a:available)if(a.optString("backend").equals(backend))return a;return null;}
    void attachmentPicker(Pick picker){this.picker=picker;controls();}
    void attachmentAssets(Assets assets){this.assets=assets;}
    private JSONArray agentArray(){JSONArray values=new JSONArray();for(JSONObject a:available)values.put(a);return values;}
    private void chooseModel(){
        NativePopover menu=NativePopover.model(ui);
        menu.content.addView(new NativeAgentModelMenu(ui,agentArray(),new NativeModelSelection(backend,model,effort),chat==null?"":chat.optString("backend"),false,memory,next->{boolean changed=!backend.equals(next.backend);backend=next.backend;model=next.model;effort=next.effort;if(changed){permission="";loadPermissions();}controls();}),new LinearLayout.LayoutParams(-1,-2));menu.show(composer.model,true);
    }
    private String permissionURL(){return url("permissions")+"&backend="+android.net.Uri.encode(backend)+(chat==null?"":"&chat_id="+android.net.Uri.encode(chat.optString("id")));}
    private boolean noTools(){return backend.equals("deepseek-harness");}
    private boolean permissionReady(){if(noTools())return true;JSONArray modes=permissionCatalog==null?null:permissionCatalog.optJSONArray("modes");if(modes!=null)for(int i=0;i<modes.length();i++){JSONObject mode=modes.optJSONObject(i);if(mode!=null&&mode.optString("id").equals(permission)&&mode.optBoolean("available"))return true;}return false;}
    private void loadPermissions(){
        int request=++permissionEpoch;loadingPermission=failedPermission=false;permissionCatalog=null;
        // DSH Wiki admission is the host's fixed no-tools workflow, not a CLI permission mode.
        if(noTools()){permission="";controls();return;}
        if(!canAsk||agent()==null)return;loadingPermission=true;
        read.read(permissionURL(),(value,failure)->{if(closed||request!=permissionEpoch)return;loadingPermission=false;failedPermission=failure!=null||value==null;permissionCatalog=value;if(value!=null)permission=value.optString("current",value.optString("default",backend.equals("claude")?"acceptEdits":"ask"));else fail(failure);controls();});
    }
    private void choosePermission(){
        if(noTools())return;
        NativePermissionMenu menu=new NativePermissionMenu(ui,backend,permission,permissionCatalog,loadingPermission,failedPermission,value->{String selectedBackend=backend;int request=++permissionEpoch;busy=true;controls();write.write(permissionURL(),json("mode",value),(catalog,failure)->{if(closed||request!=permissionEpoch)return;busy=false;if(failure!=null||catalog==null)fail(failure);else if(backend.equals(selectedBackend)){permissionCatalog=catalog;permission=catalog.optString("current",value);}controls();});},this::loadPermissions);menu.show(composer.permission);
    }
    private void pickFiles(){if(picker==null||closed||busy||noTools())return;int request=epoch;picker.pick(value->{if(closed||request!=epoch||noTools())return;int bytes=0;for(int i=0;i<files.length();i++)bytes+=files.optJSONObject(i).optInt("size");for(int i=0;i<value.length();i++)bytes+=value.optJSONObject(i).optInt("size");if(files.length()+value.length()>6||bytes>16*1024*1024){showError(ui.t("Attach at most 6 files, up to 16 MB total"));return;}for(int i=0;i<value.length();i++)files.put(value.opt(i));renderFiles();controls();},this::fail);}
    private void renderFiles(){
        composer.attachments.removeAllViews();composer.attachmentScroll.setVisibility(files.length()==0?GONE:VISIBLE);
        for(int i=0;i<files.length();i++){JSONObject file=files.optJSONObject(i);NativeAttachmentCard card=new NativeAttachmentCard(ui,file.optString("name"),file.optString("media_type"),file.optString("excerpt"),null,()->preview(file),()->{if(busy)return;JSONArray kept=new JSONArray();for(int j=0;j<files.length();j++)if(files.optJSONObject(j)!=file)kept.put(files.optJSONObject(j));files=kept;renderFiles();controls();});if(card.image!=null)loadImage(card.image,file,512,null);composer.attachments.addView(card);}
        withoutFocusHighlights(composer.attachments);
    }
    private void loadImage(ImageView image, JSONObject file, int edge, Consumer<Exception> completion){try{byte[] bytes=android.util.Base64.decode(file.optString("data"),android.util.Base64.DEFAULT);images.local(image,file.optString("id"),new NativeFileData(file.optString("media_type"),bytes),edge,completion);}catch(Exception failure){if(completion!=null)completion.accept(failure);else fail(failure);}}
    private void preview(JSONObject file){if(!file.optString("media_type").startsWith("image/"))return;if(imagePreview!=null)imagePreview.dismiss();imagePreview=new NativeImagePreview(ui,file.optString("name"),()->{});imagePreview.show();imagePreview.content.download.setVisibility(GONE);loadImage(imagePreview.content.image,file,2048,imagePreview.completion());}
    private boolean running(){return chat!=null&&chat.optString("status").equals("running");}
    private JSONObject turn(){JSONArray list=chat==null?null:chat.optJSONArray("turns");return list==null||list.length()==0?null:list.optJSONObject(list.length()-1);}
    private boolean canSupplement(){return wikiSteering&&chat!=null&&chat.optString("backend").equals("deepseek-harness");}
    private boolean canControl(){return chat!=null&&!chat.optBoolean("archived")&&chat.optBoolean("can_control",canAsk);}
    private boolean canStop(){return canControl()&&chat.optBoolean("can_stop",true);}
    private boolean recovering(){JSONObject state=chat==null?null:chat.optJSONObject("agent_state");return state!=null&&state.optString("status").equals("recovering");}
    private void controls(){
        boolean writable=!closed&&(chat==null?canAsk:canControl())&&agent()!=null;
        working.setText(running()?ui.t("Working…"):"Wiki");
        deliveryControls.setVisibility(running()&&canSupplement()?VISIBLE:GONE);
        boolean canDeliver=writable&&!busy&&contextAvailable&&!recovering()&&files.length()==0&&!editor.getText().toString().trim().isEmpty();
        supplement.setEnabled(canDeliver&&running()&&canSupplement());queue.setEnabled(canDeliver&&running()&&canSupplement());
        editor.setEnabled(writable&&!busy);composer.commands.bind(writable,busy,running());
        send.setKind(running()?(busy?"spinner":"stop"):"send");send.setContentDescription(ui.t(running()?(busy?"Stopping…":"Stop response"):"Send message"));send.setEnabled(!closed&&!busy&&(running()?canStop():contextAvailable&&writable&&!recovering()&&permissionReady()&&(!noTools()||files.length()==0)&&(!editor.getText().toString().trim().isEmpty()||files.length()>0)));
        composer.add.setEnabled(writable&&!busy&&!noTools()&&picker!=null);composer.model.setEnabled(writable&&!busy&&!running());composer.permission.setEnabled(writable&&!busy&&!running()&&!noTools());
        JSONObject chosen=agent()==null?new JSONObject():NativeModelSelection.model(agent(),model);String name=chosen.optString("displayName",model.isEmpty()?ui.t("CLI default"):model);composer.model.bind(name,NativeAgentPresentation.icon(backend),ui.t("Choose agent and model"));String label=noTools()?ui.t("No tools · Wiki snapshot only"):NativePermissionMenu.label(ui,backend,permission);composer.permission.bind(label,permission.equals("ask")||permission.equals("manual")?"shield-question":"shield-check",NativeLocalPresentation.compose(ui, ui.t("Permissions"), ": ", label));composer.permission.setDanger(!noTools()&&(permission.equals("fullAccess")||permission.equals("bypassPermissions")));
        for(QueuedQuestion question:queuedQuestions)question.controls();
    }
    private void showError(String text){requestError.update(text,0);error.removeAllViews();if(!text.isEmpty())error.addView(new NativeTurnError(ui,requestError,()->showError("")));error.setVisibility(text.isEmpty()?GONE:VISIBLE);withoutFocusHighlights(error);}
    private void fail(Exception failure){
        if (failure instanceof MainActivity.ApiFailure) {
            int status = ((MainActivity.ApiFailure) failure).status;
            if (status == 401 || status == 403 || status == 404) { uiRevoked = true; resetIntelligentUI(); if (!closed) render(); }
        }
        showError(ui.t(failure==null||failure.getMessage()==null?"Project plugin is unavailable":failure.getMessage()));
    }
    private void stop(){
        if(closed||busy||!running()||!canStop())return;
        JSONObject turn=turn();if(turn!=null)mutate(conversationRoute()+"/stop",json("turn_id",turn.optString("id")),this::acceptSnapshot,()->{});
    }
    private void submit(){submit("");}
    private void submit(String delivery){
        if(closed||busy)return;
        if(running()&&delivery.isEmpty()){
            if(canSupplement()&&!editor.getText().toString().trim().isEmpty())delivery="steer";
            else{stop();return;}
        }
        if (!contextAvailable||recovering()||noTools()&&files.length()>0||running()&&(!canSupplement()||files.length()>0)||!running()&&!delivery.isEmpty()) return;
        String question=editor.getText().toString().trim();JSONObject a=agent();if((question.isEmpty()&&files.length()==0)||a==null||!(chat==null?canAsk:canControl())||!running()&&!permissionReady()||BaseInputConnection.getComposingSpanStart(editor.getText())>=0)return;
        String document=scopeValue.equals("document")?path:"",version=revision,selectedModel=model;
        JSONObject input=json("question",question,"document",document,"revision",version,"backend",backend);
        if(files.length()>0)NativeChatState.put(input,"files",files);
        if(running())NativeChatState.put(input,"delivery",delivery);
        else{
            if(!selectedModel.isEmpty())NativeChatState.put(input,"model",selectedModel);
            if(!effort.isEmpty())NativeChatState.put(input,"reasoning_effort",effort);
            if(!noTools()&&!permission.isEmpty())NativeChatState.put(input,"permission_mode",permission);
        }
        Runnable sendQuestion = () -> mutate(conversationRoute()+"/messages", input,
                answer->{files=new JSONArray();editor.setText("");renderFiles();acceptSnapshot(answer);},()->{});
        if (chat == null) mutate("conversations", json("backend", a.optString("backend")), value -> {
            acceptSnapshot(value);
            if (contextAvailable && version.equals(revision) && (document.isEmpty() || document.equals(path))) sendQuestion.run();
        }, () -> {});
        else sendQuestion.run();
    }
    private String conversationRoute() { return "conversations/" + android.net.Uri.encode(chat.optString("id")); }
    private void mutate(String route, JSONObject input, Consumer<JSONObject> done, Runnable failed) {
        busy = true; pollingNow = false; int request = ++epoch;
        main.removeCallbacks(polling); showError(""); controls();
        write.write(url(route), input, (value, failure) -> {
            if (closed || request != epoch) return;
            busy = false;
            if (failure != null || value == null) { fail(failure); failed.run(); }
            else done.accept(value);
            controls(); schedulePoll();
        });
    }
    private void schedulePoll() {
        if (!closed && shown && !windowSuspended && !busy && !pollingNow && chat != null) {
            main.removeCallbacks(polling); main.postDelayed(polling, 1000);
        }
    }
    private void poll() {
        if (closed || !shown || windowSuspended || busy || pollingNow || chat == null) return;
        int request = epoch; pollingNow = true;
        read.read(url(conversationRoute()), (value, failure) -> {
            if (closed || request != epoch) return;
            pollingNow = false;
            if (failure != null || value == null) fail(failure); else acceptSnapshot(value);
            schedulePoll();
        });
    }
    private boolean matchesSnapshot(JSONObject value) {
        if (value == null || value.optString("id").isEmpty() || chat != null && !chat.optString("id").equals(value.optString("id"))) return false;
        android.net.Uri host = android.net.Uri.parse(endpoint);
        String account = host.getQueryParameter("account");
        List<String> segments = host.getPathSegments();
        String project = segments.size() >= 3 && segments.get(1).equals("project-plugins") ? segments.get(2) : "";
        return (project.isEmpty() || project.equals(value.optString("project_id")))
                && (account == null || !value.has("account_id") || account.equals(value.optString("account_id")));
    }
    private void acceptSnapshot(JSONObject value) {
        if (!matchesSnapshot(value)) { uiRevoked = true; resetIntelligentUI(); render(); return; }
        boolean revoked = uiRevoked; uiRevoked = !value.optBoolean("can_read", true);
        NativeChatState.Merge merged = NativeChatState.reconcileHistory(chat, value);
        chat = merged.chat;
        updateIntelligentUIIdentity();
        if (uiRevoked) resetIntelligentUI();
        if (!merged.unchanged || revoked != uiRevoked) render();
    }
    private JSONObject historyState() { return chat == null ? null : chat.optJSONObject("history"); }
    private String cursor(JSONObject state) { return state == null || state.isNull("before") ? "" : state.optString("before"); }
    private boolean historyUnavailable(JSONObject state) { return state != null && !state.isNull("error") && !state.optString("error").isEmpty(); }
    private boolean moreHistory(JSONObject state) { return state != null && state.optBoolean("has_more"); }
    private void loadOlder() {
        JSONObject state = historyState(); String before = cursor(state);
        if (closed || loadingHistory || !moreHistory(state) || historyUnavailable(state) || before.isEmpty()) return;
        String id = chat.optString("id"); int request = ++historyEpoch;
        loadingHistory = true; failedHistory = false; updateHistoryAction();
        read.read(url(conversationRoute() + "/history") + "&before=" + android.net.Uri.encode(before), (page, failure) -> {
            if (closed || request != historyEpoch || chat == null || !id.equals(chat.optString("id"))) return;
            loadingHistory = false;
            JSONObject next = page == null ? null : page.optJSONObject("history");
            if (!before.equals(cursor(historyState()))) { updateHistoryAction(); return; }
            if (page != null && !matchesSnapshot(page)) { uiRevoked = true; resetIntelligentUI(); render(); }
            if (failure != null || page == null || !matchesSnapshot(page) || historyUnavailable(next)
                    || moreHistory(next) && (cursor(next).isEmpty() || before.equals(cursor(next)))) {
                if (failure != null) fail(failure);
                failedHistory = true; updateHistoryAction(); return;
            }
            queueScroll(false, visibleRow());
            chat = NativeChatState.prepend(chat, page);
            render();
        });
    }
    private void updateHistoryAction() {
        JSONObject state = historyState();
        boolean unavailable = historyUnavailable(state) || moreHistory(state) && cursor(state).isEmpty();
        historyAction.setEnabled(moreHistory(state) && !loadingHistory && !unavailable);
        String label = ui.t(unavailable ? "Native session history is unavailable"
                : loadingHistory ? "Loading earlier messages…" : failedHistory ? "Retry loading earlier messages" : "Load older messages");
        if (!label.contentEquals(historyAction.getText())) historyAction.setText(label);
    }
    private View visibleRow() {
        for (int i = 0; i < log.getChildCount(); i++) {
            View row = log.getChildAt(i);
            if (row != historyAction && row.getBottom() > history.getScrollY()) return row;
        }
        return null;
    }
    private void queueScroll(boolean follow, View anchor) {
        if (scrollPending || !isAttachedToWindow()) return;
        scrollPending = true; followLatest = follow; scrollAnchor = anchor;
        anchorOffset = anchor == null ? 0 : anchor.getTop() - history.getScrollY();
        history.getViewTreeObserver().addOnPreDrawListener(restoreScroll);
    }
    private boolean restoreScroll() {
        if (followLatest) history.scrollTo(0, log.getHeight());
        else if (scrollAnchor != null && scrollAnchor.getParent() == log) history.scrollTo(0, scrollAnchor.getTop() - anchorOffset);
        cancelScroll();
        return true;
    }
    private void cancelScroll() {
        if (scrollPending) history.getViewTreeObserver().removeOnPreDrawListener(restoreScroll);
        scrollPending = false; scrollAnchor = null;
    }
    private void render() {
        if (log.getHeight() - history.getScrollY() - history.getHeight() < ui.dp(64) && !history.hasFocus()) queueScroll(true, null);
        updateIntelligentUIIdentity(); liveTurnBodies.clear(); rows.begin();
        JSONObject state = historyState(); updateHistoryAction();
        if (historyUnavailable(state) || moreHistory(state)) rows.use("history", "", () -> historyAction);
        JSONObject transcript = chat == null ? null : chat.optJSONObject("transcript");
        JSONArray parts = transcript == null ? null : transcript.optJSONArray("parts");
        if (parts == null) parts = new JSONArray();
        int count = 0;
        if (chat != null) {
            JSONArray turns = chat.optJSONArray("turns");
            if (turns == null || turns.length() == 0) count += renderTurn(parts, json("id", chat.optString("id"), "part_start", 0, "part_end", parts.length()));
            else for (int i = 0; i < turns.length(); i++) {
                JSONObject turn = turns.optJSONObject(i); if (turn != null) count += renderTurn(parts, turn);
            }
        }
        queuedQuestions.clear();
        JSONArray queued=chat==null?null:chat.optJSONArray("queued_messages");
        if(queued!=null)for(int i=0;i<queued.length();i++){
            JSONObject message=queued.optJSONObject(i);if(message==null||message.optString("id").isEmpty())continue;
            if(queuedQuestions.isEmpty())rows.use(chat.optString("id")+"/queue-heading","",()->presentation.meta(ui.t("Queued messages")));
            QueuedQuestion question=(QueuedQuestion)rows.use(chat.optString("id")+"/queue/"+message.optString("id"),new JSONArray().put(message).put(running()),()->new QueuedQuestion(message));
            queuedQuestions.add(question);count++;
        }
        if (count == 0) rows.use("empty", "", () -> {
            LinearLayout panel = ui.column(); panel.setGravity(Gravity.CENTER); panel.setMinimumHeight(ui.dp(160));
            ImageView icon=ui.decorativeIcon("book_open",25);presentation.paint(icon,next->icon.setImageTintList(android.content.res.ColorStateList.valueOf(next.palette.primary)));panel.addView(icon);panel.addView(presentation.gap(10));
            TextView empty = presentation.heading(ui.t("What would you like to know?"));empty.setGravity(Gravity.CENTER);panel.addView(empty);panel.addView(presentation.gap(10));
            TextView hint=presentation.secondary(ui.t("Ask about features, business flows, or source evidence."));hint.setMaxWidth(ui.dp(280));hint.setGravity(Gravity.CENTER);panel.addView(hint,new LinearLayout.LayoutParams(-2,-2));
            return panel;
        });
        rows.end();
        Iterator<Map.Entry<String, TurnBody>> iterator = turnBodies.entrySet().iterator();
        while (iterator.hasNext()) { Map.Entry<String, TurnBody> entry = iterator.next(); if (!liveTurnBodies.contains(entry.getKey())) { entry.getValue().invalidateIntelligentUI(); iterator.remove(); } }
        withoutFocusHighlights(log); controls();
    }
    private JSONObject queuedMessage(String id){
        JSONArray messages=chat==null?null:chat.optJSONArray("queued_messages");
        if(messages!=null)for(int i=0;i<messages.length();i++){JSONObject message=messages.optJSONObject(i);if(message!=null&&id.equals(message.optString("id")))return message;}
        return null;
    }
    private boolean queuedHasAttachments(JSONObject message){JSONArray attachments=message==null?null:message.optJSONArray("attachments");return attachments!=null&&attachments.length()>0;}
    private void queueAction(String chatID,String id,String action){
        if(closed||!shown||busy||chat==null||!chatID.equals(chat.optString("id"))||!canControl()||queuedMessage(id)==null)return;
        if(action.equals("steer")&&(recovering()||running()&&(!canSupplement()||queuedHasAttachments(queuedMessage(id)))))return;
        mutate(conversationRoute()+"/queue",json("id",id,"action",action),this::acceptSnapshot,()->{});
    }
    private final class QueuedQuestion extends LinearLayout {
        final String chatID,id;
        final Button send;
        final NativeUi.IconButton delete;
        QueuedQuestion(JSONObject message){
            super(ui.context);setOrientation(VERTICAL);chatID=chat.optString("id");id=message.optString("id");
            setTag(id);presentation.padding(this,8,8);
            TextView body=questionTextView(questionText(message.optString("message")));addView(body,new LinearLayout.LayoutParams(-1,-2));
            JSONArray attachments=message.optJSONArray("attachments");
            if(attachments!=null&&attachments.length()>0){List<String> names=new ArrayList<>();for(int i=0;i<attachments.length();i++)names.add(attachments.optString(i));addView(presentation.meta(NativeLocalPresentation.compose(ui, ui.t("Attachments"), ": ", String.join(", ",names))));}
            String failure=message.optString("send_error");
            if(!failure.isEmpty()){
                addView(new NativeDeliveryStatus(ui,"failed",null));
                TextView detail=presentation.error(ui.t(failure));detail.setAccessibilityLiveRegion(ACCESSIBILITY_LIVE_REGION_POLITE);addView(detail);
            }
            LinearLayout actions=ui.row();actions.setGravity(Gravity.END);
            send=presentation.quiet(ui.t(running()?"Steer":"Send now"),()->queueAction(chatID,id,"steer"));ui.setButtonIcon(send,"corner_down_right",14,false);actions.addView(send);
            delete=presentation.icon("trash",15,ui.t("Delete queued message"),()->queueAction(chatID,id,"delete"));
            LinearLayout.LayoutParams at=new LinearLayout.LayoutParams(ui.dp(32),ui.dp(32));at.leftMargin=ui.dp(8);actions.addView(delete,at);addView(actions);
        }
        void controls(){
            boolean writable=!closed&&shown&&!busy&&chat!=null&&chatID.equals(chat.optString("id"))&&canControl()&&queuedMessage(id)!=null;
            boolean attached=running()&&queuedHasAttachments(queuedMessage(id));send.setVisibility(attached?GONE:VISIBLE);
            send.setEnabled(writable&&!attached&&!recovering()&&(!running()||canSupplement()));delete.setEnabled(writable);
        }
    }
    private String questionText(String text){
        String marker="\n\n<app-context>\nWiki reader context: ";int context=text.lastIndexOf(marker);
        if(text.startsWith("Wiki question:\n"))return text.substring("Wiki question:\n".length());
        return text.startsWith("/wiki ask ")?text.substring(10,context<0?text.length():context):text;
    }
    private void author(LinearLayout row, boolean user) {
        TextView label=presentation.meta(user?ui.t("You"):"Wiki");
        presentation.padding(label,12,6);label.setGravity(user?Gravity.END:Gravity.START);row.addView(label);
    }
    private int renderTurn(JSONArray parts,JSONObject turn){
        int start = Math.max(0, turn.optInt("part_start")), end = Math.min(parts.length(), turn.optInt("part_end", parts.length()));
        String key = chat.optString("id") + "/" + NativeChatState.renderKey(turn);
        JSONArray content = new JSONArray();
        for (int i = start; i < end; i++) content.put(parts.opt(i));
        String bodyKey = key + "/body"; liveTurnBodies.add(bodyKey);
        TurnBody body = turnBodies.computeIfAbsent(bodyKey, ignored -> new TurnBody());
        JSONArray turns = chat.optJSONArray("turns");
        boolean latest = turns != null && turns.length() > 0 && turns.optJSONObject(turns.length() - 1) == turn;
        body.bind(content, turn, latest);
        LinearLayout row = (LinearLayout) rows.use(bodyKey, bodyKey, () -> body);
        int count = row.getChildCount();
        JSONObject approval = turn.optJSONObject("pending_approval");
        if (approval != null) {
            String turnKey = NativeChatState.renderKey(turn);
            rows.use(key + "/approval/" + approval.optString("id"), approval, () -> approvalCard(approval, turnKey));
            count++;
        }
        NativeTurnError.State error = turnErrors.computeIfAbsent(key, ignored -> new NativeTurnError.State());
        String message = turn.optString("status").equals("stopped") ? "" : turn.optString("error");
        error.update(message, turn.optLong("finished_at"));
        if (!message.isEmpty()) {
            rows.use(key + "/error", new JSONArray().put(message).put(error.finishedAt), () -> new NativeTurnError(ui, error));
            count++;
        }
        if (turn.optString("status").equals("running")) {
            rows.use(key + "/status", "", () -> new NativeChatStatus(ui));
            count++;
        }
        return count;
    }
    private TextView questionTextView(String value) {
        TextView message = questionPresentation.ui.text(value, Math.round(NativeTypography.resolve("text.body", questionPresentation.snapshot().textSize).fontSizeSp), ui.text);
        message.setTextIsSelectable(true); questionPresentation.text(message,"text.body",true);
        message.setPadding(ui.dp(12),0,ui.dp(12),0); presentation.padding(message,9,9); presentation.surface(message,"sidebar",10,false); return message;
    }
    private View inputRow(String text, List<NativeAttachmentCards.Item> files) {
        LinearLayout row = ui.column(); author(row, true);
        if (!files.isEmpty()) {
            NativeAttachmentCards cards = new NativeAttachmentCards(ui, true); cards.bind(files);
            LinearLayout.LayoutParams at = new LinearLayout.LayoutParams(-1, -2); at.topMargin = ui.dp(2); at.bottomMargin = ui.dp(8); row.addView(cards, at); presentation.margins(cards,2,8);
        }
        if (!text.trim().isEmpty()) {
            TextView message = questionTextView(text);
            LinearLayout.LayoutParams at = new LinearLayout.LayoutParams(-2, -2); at.gravity = Gravity.END; at.leftMargin = ui.dp(28); row.addView(message, at);
        }
        return row;
    }
    private final class AnswerRow extends LinearLayout {
        final LinearLayout markdown;
        private NativeIUIContext context;
        private String source = "";
        AnswerRow() {
            super(ui.context); setOrientation(VERTICAL); author(this, false);
            markdown = NativeMarkdown.questionReading(questionPresentation.ui, "", null, links); addView(markdown);
        }
        void bind(String text, NativeIUIContext next) {
            if (context != null && !context.sameScope(next)) intelligentUI.disposeScope(context.scopeId);
            context = next; source = NativeWikiModel.evidence(text); NativeMarkdown.bind(markdown, source, next);
        }
        void clear() {
            if (context != null) intelligentUI.disposeScope(context.scopeId);
            context = null; NativeMarkdown.bind(markdown, source, null);
        }
    }
    /** 每个回合只维护本地稳定子行；正文追加和完成状态不替换答案根节点。 */
    private final class TurnBody extends LinearLayout {
        private final NativeKeyedViews children = new NativeKeyedViews(this);
        private final Map<String, AnswerRow> answers = new LinkedHashMap<>();
        TurnBody() { super(ui.context); setOrientation(VERTICAL); }
        void invalidateIntelligentUI() { for (AnswerRow answer : answers.values()) answer.clear(); }
        void bind(JSONArray parts, JSONObject turn, boolean latest) {
            children.begin(); Set<String> live = new HashSet<>();
            List<NativeTurnExchange> exchanges = NativeTurnExchange.split(parts, 0, parts.length());
            for (int index = 0; index < exchanges.size(); index++) {
                NativeTurnExchange exchange = exchanges.get(index);
                String text = questionText(NativeUserRow.text(parts, exchange.start, exchange.inputEnd));
                List<NativeAttachmentCards.Item> files = sentFiles(parts, turn, exchange);
                if (!text.trim().isEmpty() || !files.isEmpty()) {
                    JSONArray input = new JSONArray(); for (int i = exchange.start; i < exchange.inputEnd; i++) input.put(parts.opt(i));
                    children.use("input/" + exchange.start, new JSONArray().put(input).put(index == 0 ? turn.opt("attachments") : ""), () -> inputRow(text, files));
                }
                NativeTurnPresentation presentation = NativeTurnPresentation.response(parts, exchange.inputEnd, exchange.end, turn);
                Set<JSONObject> selected = Collections.newSetFromMap(new IdentityHashMap<>()); selected.addAll(presentation.answerParts);
                int continuations = 0;
                for (int i = exchange.start; i < exchange.end; i++) {
                    JSONObject part = parts.optJSONObject(i);
                    if (part != null && part.optString("role").equals("system") && part.optString("kind").equals("continuation")) continuations++;
                }
                String boundary = new JSONArray().put(index).put(continuations).toString();
                String answerKey = "answer/" + boundary;
                NativeIUIContext context = eligibleChat() && index == exchanges.size() - 1 && presentation.allModelAnswer
                        && (presentation.running && latest || turn.optString("status").equals("completed"))
                        ? intelligentUI.scope("wiki-question", presentation.running, turn.optString("status").equals("completed"),
                                NativeChatState.renderKey(turn), boundary) : null;
                for (int i = exchange.inputEnd; i < exchange.end; i++) {
                    JSONObject part = parts.optJSONObject(i);
                    if (selected.contains(part)) {
                        if (part == presentation.answerParts.get(0)) {
                            AnswerRow answer = answers.computeIfAbsent(answerKey, ignored -> new AnswerRow());
                            answer.bind(presentation.answer, context); live.add(answerKey); children.use(answerKey, answerKey, () -> answer);
                        }
                    } else if (part != null && part.optString("role").equals("assistant") && part.optString("kind").equals("text") && !part.optString("text").trim().isEmpty()) {
                        children.use("process/" + i, part, () -> {
                            LinearLayout row = ui.column(); author(row, false);
                            row.addView(NativeMarkdown.questionReading(questionPresentation.ui, NativeWikiModel.evidence(part.optString("text")), null, links)); return row;
                        });
                    }
                }
            }
            children.end();
            Iterator<Map.Entry<String, AnswerRow>> iterator = answers.entrySet().iterator();
            while (iterator.hasNext()) { Map.Entry<String, AnswerRow> entry = iterator.next(); if (!live.contains(entry.getKey())) { entry.getValue().clear(); iterator.remove(); } }
        }
    }
    private List<NativeAttachmentCards.Item> sentFiles(JSONArray parts,JSONObject turn,NativeTurnExchange exchange){
        List<NativeAttachmentCards.Item> result=new ArrayList<>();JSONArray attachments=turn.optJSONArray("attachments");
        String chatID=chat.optString("id");
        if(exchange.start==0&&attachments!=null&&attachments.length()>0){
            for(int i=0;i<attachments.length();i++){
                JSONObject file=attachments.optJSONObject(i);if(file==null||file.optString("id").isEmpty())continue;
                String name=file.optString("name"),media=file.optString("media_type");
                NativeImageResource resource=NativeImageResource.source(name,NativeFileData.attachmentAction(chatID,file,"image"),NativeFileData.attachmentAction(chatID,file,"download"));
                result.add(sentFile(file.optString("id"),name,media,file.optString("excerpt"),resource));
            }
        }else for(int i=exchange.start;i<exchange.inputEnd;i++){
            JSONObject part=parts.optJSONObject(i);if(part==null||!part.optString("role").equals("user"))continue;
            JSONObject file=part.optJSONObject("attachment");
            if(file!=null&&!file.optString("id").trim().isEmpty()&&!chatID.isEmpty()){
                String name=file.optString("name"),media=file.optString("media_type");
                NativeImageResource resource=NativeImageResource.source(name,NativeFileData.attachmentAction(chatID,file,"image"),NativeFileData.attachmentAction(chatID,file,"download"));
                result.add(sentFile(file.optString("id"),name,media,file.optString("excerpt"),resource));
                continue;
            }
            String kind=part.optString("kind"),name=part.optString("name"),source=part.optString("image_url"),filePath=part.optString("file_path");
            if(!kind.equals("image")&&!kind.equals("context")&&!kind.equals("file"))continue;
            String media=NativeFileData.imageType(name);NativeImageResource resource=null;
            if(kind.equals("image")&&NativeFileData.inlineImage(source)){
                if(name.isEmpty())name="image";media=source.substring(5,source.indexOf(';'));resource=NativeImageResource.source(name,source);
            }else if(!filePath.isEmpty()&&!name.isEmpty()){
                String address=NativeFileData.filePath(chat.optString("project_id"),chatID,filePath,media.isEmpty()?"download":"image");
                resource=NativeImageResource.source(name,address);
            }else if(name.isEmpty())continue;
            result.add(sentFile(turn.optString("id")+"-file-"+i,name,media.isEmpty()?"application/octet-stream":media,"",resource));
        }
        return result;
    }
    private NativeAttachmentCards.Item sentFile(String id,String name,String media,String excerpt,NativeImageResource resource){
        return new NativeAttachmentCards.Item(id,name,media,excerpt,resource==null?"":resource.source,
                assets==null||resource==null?null:()->{if(!closed&&shown)assets.open(resource,NativeFileData.image(media));},
                assets==null||resource==null?null:target->{if(!closed)assets.load(resource,target);});
    }
    private View approvalCard(JSONObject approval, String turnKey) {
        LinearLayout row = ui.column();
        row.addView(presentation.heading(ui.t(approval.optString("title"))));
        row.addView(presentation.secondary(approval.optString("detail")));
        String link = approval.optString("url");
        if (!link.isEmpty()) row.addView(presentation.quiet(ui.t("Open authorization page"), () -> links.accept(link)));
        NativeApprovalForm form = new NativeApprovalForm(ui, approval); row.addView(form);
        TextView detail = presentation.meta(""); row.addView(detail);
        NativeApprovalActions[] actions = new NativeApprovalActions[1];
        String chatID = chat.optString("id"), approvalID = approval.optString("id");
        actions[0] = new NativeApprovalActions(ui, approval, detail, choice -> {
            if (closed || !shown || busy || !actions[0].isEnabled() || chat == null || !chatID.equals(chat.optString("id"))) return;
            JSONObject turn = turn(), pending = turn == null ? null : turn.optJSONObject("pending_approval");
            if (pending == null || !turnKey.equals(NativeChatState.renderKey(turn)) || !approvalID.equals(pending.optString("id"))) return;
            JSONObject input;
            try {
                boolean allow = NativeApprovalActions.contentRequired(choice);
                input = json("id", approvalID, "turn_id", turn.optString("id"), "allow", allow,
                        "decision", choice.optString("id"), "content", allow ? form.content() : null, "feedback", form.feedback());
            } catch (IllegalArgumentException failure) { fail(failure); return; }
            form.setEnabled(false); actions[0].setEnabled(false);
            mutate(conversationRoute() + "/approvals", input, value -> poll(), () -> {
                form.setEnabled(true); actions[0].setEnabled(true);
            });
        });
        row.addView(actions[0]);
        return row;
    }
    private static JSONObject json(Object... pairs){JSONObject value=new JSONObject();for(int i=0;i+1<pairs.length;i+=2)try{value.put(String.valueOf(pairs[i]),pairs[i+1]);}catch(JSONException error){throw new IllegalArgumentException(error);}return value;}
}
