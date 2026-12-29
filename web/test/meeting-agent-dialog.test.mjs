import assert from "node:assert/strict";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { createTestViteServer } from "./vite-fixture.mjs";

const routeModel = '["authorized-provider","alternate-model"]';
const option = {id:"model",name:"Model",category:"model",type:"select",current_value:null,
  options:[{value:routeModel,name:"Alternate route"}]};

// Uses the production meeting dialog, request adapter, shared picker and API.
test("meeting dynamic previews are bodyless GETs, preserve retries and fail closed on changed sources or old servers", {
  timeout:60_000, skip:!process.env.CHROME_BIN && "requires CHROME_BIN",
}, async context => {
  const id = "virtual:meeting-dynamic-dialog";
  const fixture = `
    import "/src/style.css"; import "/src/meetings.css";
    import {createElement as h,useCallback,useMemo,useState} from "react";
    import {createRoot} from "react-dom/client";
    import {MeetingAgentDialog} from "/src/meeting-agent-dialog.tsx";
    import {meetingsAPI} from "/src/meetings-api.ts";
    function App(){
      const [settings,setSettings]=useState({workflow:"notes",scope:"account/server/project/meeting",key:0});
      const host=useMemo(()=>meetingsAPI("project","account"),[]);
      const load=useCallback((signal,workflow,values)=>host.notesAgents("meeting",signal,workflow,values),[host]);
      const invalidate=useCallback(()=>false,[]);
      window.mountMeeting=(settings)=>setSettings(settings);
      return h(MeetingAgentDialog,{key:settings.key,scope:settings.scope,projectID:"project",disclosure:settings.workflow,
        initial:settings.initial,label:"Generate",busy:false,error:"",t:key=>key,close:()=>{},load,invalidate,
        submit:async(selection)=>{const signal=new AbortController().signal;
          if(settings.workflow==="notes")await host.notes("meeting",selection,signal,"failed-notes");
          else await host.generateDialogue("meeting",2,[],selection,signal);return false;}});
    }
    createRoot(document.getElementById("root")).render(h(App));`;
  const server = await createTestViteServer(context, {
    root:fileURLToPath(new URL("..",import.meta.url)),configFile:false,logLevel:"error",appType:"custom",
    server:{host:"127.0.0.1",port:0,watch:null,hmr:false},esbuild:{jsx:"automatic"},
    plugins:[{name:id,resolveId(source){if(source===id)return "\0"+id;},load(source){if(source==="\0"+id)return fixture;},
      configureServer(server){server.middlewares.use((request,response,next)=>{if(request.url!=="/meeting-dynamic")return next();
        response.setHeader("Content-Type","text/html");response.end('<div id="root"></div><script type="module" src="/@id/'+id+'"></script>');});}}],
  });
  await server.listen();
  const {chromium} = await import("playwright");
  const browser = await chromium.launch({executablePath:process.env.CHROME_BIN,headless:true});
  context.after(()=>browser.close());
  const page = await browser.newPage({ locale: "en-US",viewport:{width:480,height:820}});
  page.setDefaultTimeout(5_000);
  let source="stable-logical-cwd",legacy=false,ready=true,mismatch=false;
  const reads=[],writes=[],errors=[];
  page.on("pageerror",error=>errors.push(error.message));
  await page.route("**/api/**",async route=>{
    const request=route.request(),url=new URL(request.url());
    if(url.pathname==="/api/me")return route.fulfill({contentType:"application/json",body:JSON.stringify({user:{id:"account"},csrf:"fixture"})});
    assert.equal(url.searchParams.get("account"),"account");
    let response;
    if(url.pathname.endsWith("/notes/agents")){
      assert.equal(request.method(),"GET");assert.equal(request.postData(),null);
      const workflow=url.searchParams.get("workflow")||"notes",values=JSON.parse(url.searchParams.get("config_options")||"{}");
      reads.push({workflow,values});
      response={agents:[{backend:"deepseek-harness",enabled:true,installed:true,catalog:{models:[]},
        workflows:{notes:legacy,sections:legacy,dialogue:legacy,configuration:"default"},
        ...(!legacy&&{dynamic_workflows:{notes:true,sections:true,dialogue:true,configuration:"dynamic"},
          config_catalog:{source:"candidate",scope:source,workflow,dependencies:mismatch?{}:values,
            ready:ready&&values.model===routeModel,config_options:[option]}})}]};
    }else{
      assert.equal(request.method(),"POST");
      assert.ok(!url.pathname.includes("/chats/"),"preview must not save ordinary chat configuration");
      writes.push({path:url.pathname,body:request.postDataJSON()});response={notes_chat_id:"new-notes",status:"pending"};
    }
    await route.fulfill({contentType:"application/json",body:JSON.stringify(response)});
  });
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/meeting-dynamic`);
  const generate=page.getByRole("button",{name:"Generate",exact:true});
  const alternate=page.getByRole("radio",{name:"Alternate route",exact:true});
  await alternate.waitFor();
  assert.equal(await generate.isEnabled(),false,"unready Default must not prevent choosing another route");
  await alternate.click();
  await page.waitForFunction(()=>!document.querySelector('.meeting-actions button:last-child').disabled);
  const postedNotes = page.waitForResponse(response=>response.request().method()==="POST"&&new URL(response.url()).pathname.endsWith("/notes"));
  await generate.click();
  await postedNotes;
  await page.waitForFunction(()=>!document.querySelector('.meeting-actions button:last-child').disabled);
  assert.deepEqual(writes[0],{path:"/api/project-plugins/project/meetings/meeting/notes",body:{backend:"deepseek-harness",model:"",reasoning_effort:"",retry_chat_id:"failed-notes",config_options:{model:routeModel}}});
  assert.equal(await alternate.getAttribute("aria-checked"),"true","failed request/reload retains custom route");

  source="changed-logical-cwd";
  await page.evaluate(()=>window.dispatchEvent(new Event("focus")));
  await page.getByRole("alert").filter({hasText:"Configuration not discovered yet"}).waitFor();
  assert.equal(await generate.isEnabled(),false,"changed source requires explicit reselection");
  assert.equal(writes.length,1);
  await alternate.click();
  await page.waitForFunction(()=>!document.querySelector('.meeting-actions button:last-child').disabled);
  mismatch=true;
  await page.evaluate(()=>window.dispatchEvent(new Event("focus")));
  await page.waitForFunction(()=>document.querySelector('.meeting-actions button:last-child').disabled);
  mismatch=false;

  await page.evaluate(model=>window.mountMeeting({workflow:"dialogue",scope:"account/server/project/meeting/dialogue",key:1,
    initial:{backend:"deepseek-harness",config_options:{model}}}),routeModel);
  await page.waitForFunction(()=>!document.querySelector('.meeting-actions button:last-child').disabled);
  const postedDialogue = page.waitForResponse(response=>response.request().method()==="POST"&&new URL(response.url()).pathname.endsWith("/dialogue"));
  await generate.click();
  await postedDialogue;
  await page.waitForFunction(()=>!document.querySelector('.meeting-actions button:last-child').disabled);
  assert.deepEqual(writes[1],{path:"/api/project-plugins/project/meetings/meeting/dialogue",body:{speaker_count:2,backend:"deepseek-harness",model:"",reasoning_effort:"",config_options:{model:routeModel}}});
  assert.ok(reads.some(read=>read.workflow==="dialogue"&&read.values.model===routeModel),"restored dialogue requests full dependencies");

  legacy=true;
  await page.evaluate(()=>window.mountMeeting({workflow:"notes",scope:"legacy-server",key:2}));
  await page.getByRole("button",{name:"Default",exact:true}).click();
  assert.equal(await generate.isEnabled(),true);
  const postedLegacy = page.waitForResponse(response=>response.request().method()==="POST"&&new URL(response.url()).pathname.endsWith("/notes"));
  await generate.click();
  await postedLegacy;
  await page.waitForFunction(()=>!document.querySelector('.meeting-actions button:last-child').disabled);
  assert.equal(Object.hasOwn(writes[2].body,"config_options"),false,"old servers never receive the optional key");
  assert.deepEqual(errors,[]);
});
