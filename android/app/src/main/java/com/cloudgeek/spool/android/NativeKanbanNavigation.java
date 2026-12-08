package com.cloudgeek.spool.android;

import java.util.*;
import org.json.*;

/** Metadata pages cached only for the lifetime and account scope of their view. */
final class NativeKanbanNavigation {
    private final NativeFileBrowser.Read read;
    private final Runnable changed;
    private final Map<String,JSONObject> pages=new LinkedHashMap<>();
    private final Map<String,String> errors=new LinkedHashMap<>();
    private final Map<String,Integer> depths=new HashMap<>();
    private final Set<String> loading=new HashSet<>();
    private boolean active=true;
    private String scope="";
    private int generation;
    NativeKanbanNavigation(NativeFileBrowser.Read read,Runnable changed){this.read=read;this.changed=changed;}
    void scope(String value){if(scope.equals(value))return;scope=value;generation++;pages.clear();errors.clear();loading.clear();depths.clear();}
    JSONObject page(String path){return pages.get(path);}
    String error(String path){return errors.getOrDefault(path,"");}
    void load(String path,boolean more){
        if(!active||!loading.add(path))return;
        int depth=depths.getOrDefault(path,1)+(more?1:0);
        loadPage(path,"",depth,depth,generation,new JSONArray(),new HashSet<>());
    }
    private void loadPage(String path,String after,int remaining,int depth,int request,JSONArray combined,Set<String> cursors){
        read.read(path+(after.isEmpty()?"":(path.contains("?")?"&":"?")+"after="+android.net.Uri.encode(after)),(value,error)->{
            if(!active||request!=generation)return;
            if(error!=null||value==null){
                loading.remove(path);
                String message=error==null?null:error.getMessage();
                errors.put(path,message==null||message.isEmpty()?"Unable to load threads":message);
                changed.run();return;
            }
            JSONArray items=value.optJSONArray("items");if(items!=null)for(int i=0;i<items.length();i++)combined.put(items.optJSONObject(i));
            String next=value.optString("next_cursor");
            if(remaining>1&&!next.isEmpty()&&cursors.add(next)){loadPage(path,next,remaining-1,depth,request,combined,cursors);return;}
            boolean recovered=errors.remove(path)!=null;loading.remove(path);depths.put(path,depth);
            try{value.put("items",combined);}catch(JSONException ignored){}
            JSONObject previous=pages.get(path);
            if(recovered||previous==null||!previous.toString().equals(value.toString())){pages.put(path,value);changed.run();}
        });
    }
    void close(){active=false;generation++;pages.clear();errors.clear();loading.clear();}
    static String path(String project){return "/api/project-plugins/"+android.net.Uri.encode(project)+"/kanban?active=true";}
    static String chats(String project,String thread){return "/api/project-plugins/"+android.net.Uri.encode(project)+"/kanban/items/"+android.net.Uri.encode(thread)+"/chats";}
}
