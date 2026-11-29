package com.cloudgeek.spool.android;

import android.app.Activity;
import android.content.*;
import android.database.Cursor;
import android.net.Uri;
import android.os.*;
import android.provider.OpenableColumns;
import java.io.*;
import java.util.*;
import java.util.concurrent.Executor;
import java.util.function.Consumer;
import org.json.*;

/** Host-owned SAF attachment selection, bounded like the main chat composer. */
final class NativeChatAttachments implements AutoCloseable {
    static final int REQUEST = 14;
    private final Activity activity;
    private final Executor io;
    private final Handler main=new Handler(Looper.getMainLooper());
    private Consumer<JSONArray> done;
    private Consumer<Exception> failed;
    private int epoch;
    private boolean closed;
    NativeChatAttachments(Activity activity, Executor io){this.activity=activity;this.io=io;}
    void pick(Consumer<JSONArray> done, Consumer<Exception> failed){
        if(closed||this.done!=null)return;this.done=done;this.failed=failed;
        try{activity.startActivityForResult(new Intent(Intent.ACTION_OPEN_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE).setType("*/*").putExtra(Intent.EXTRA_ALLOW_MULTIPLE,true),REQUEST);}
        catch(RuntimeException error){this.done=null;this.failed=null;failed.accept(error);}
    }
    void result(int result,Intent data){
        if(closed||done==null)return;
        Consumer<JSONArray> success=done;Consumer<Exception> failure=failed;done=null;failed=null;int request=++epoch;
        if(result!=Activity.RESULT_OK||data==null){success.accept(new JSONArray());return;}
        List<Uri> uris=new ArrayList<>();ClipData clips=data.getClipData();
        if(clips!=null)for(int i=0;i<clips.getItemCount();i++)uris.add(clips.getItemAt(i).getUri());else if(data.getData()!=null)uris.add(data.getData());
        io.execute(()->{
            try{
                if(uris.size()>6)throw new IOException("Attach at most 6 files, up to 16 MB total");
                JSONArray files=new JSONArray();int total=0;
                for(Uri uri:uris){
                    if(uri==null||!"content".equals(uri.getScheme()))throw new IOException("Only document-provider attachments are supported");
                    String name="attachment";
                    try(Cursor cursor=activity.getContentResolver().query(uri,new String[]{OpenableColumns.DISPLAY_NAME},null,null,null)){if(cursor!=null&&cursor.moveToFirst())name=cursor.getString(0);}
                    byte[] bytes;
                    try(InputStream input=activity.getContentResolver().openInputStream(uri);ByteArrayOutputStream output=new ByteArrayOutputStream()){
                        if(input==null)throw new IOException("Cannot read attachment");byte[] buffer=new byte[8192];int count;
                        while((count=input.read(buffer))!=-1){if(output.size()+count>4*1024*1024)throw new IOException("Each attachment must be nonempty and at most 4 MB");output.write(buffer,0,count);}bytes=output.toByteArray();
                    }
                    total+=bytes.length;if(bytes.length==0)throw new IOException("Each attachment must be nonempty and at most 4 MB");if(total>16*1024*1024)throw new IOException("Attach at most 6 files, up to 16 MB total");
                    String type=activity.getContentResolver().getType(uri);if(type==null)type="application/octet-stream";
                    files.put(new JSONObject().put("id",UUID.randomUUID().toString()).put("name",name).put("media_type",type).put("size",bytes.length).put("data",android.util.Base64.encodeToString(bytes,android.util.Base64.NO_WRAP)).put("excerpt",type.startsWith("text/")?new String(bytes,0,Math.min(bytes.length,4096),java.nio.charset.StandardCharsets.UTF_8):""));
                }
                main.post(()->{if(!closed&&request==epoch)success.accept(files);});
            }catch(Exception error){main.post(()->{if(!closed&&request==epoch)failure.accept(error);});}
        });
    }
    @Override public void close(){closed=true;epoch++;done=null;failed=null;main.removeCallbacksAndMessages(null);}
}
