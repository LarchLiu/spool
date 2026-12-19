import assert from "node:assert/strict";
import test from "node:test";
import {createElement as h} from "react";
import {renderToStaticMarkup as render} from "react-dom/server";
import {SlashCommandMenu} from "../.test-build/components/web/src/slash-command-menu.js";

const goal={name:"native-goal",displayName:"Goal",description:"Set or view the goal for a long-running task",builtin:true,kind:"control",scope:"native",argumentPolicy:"goal_control",argumentHint:"[clear|pause]",executionMode:"operation"};
const operation={id:"11111111-2222-4333-8444-555555555555",kind:"goal",command:"/native-goal pause",status:"running",started_at:1700000000000};
const catalog={backend:"deepseek-harness",modes:[],commands:[goal],commandSource:"native"};
async function client(t){
 const navigator=Object.getOwnPropertyDescriptor(globalThis,"navigator");
 Object.defineProperty(globalThis,"navigator",{configurable:true,value:{languages:["en"]}});
 t.after(()=>{if(navigator)Object.defineProperty(globalThis,"navigator",navigator);else delete globalThis.navigator;});
 return import("../src/use-dsh-commands.ts");
}
test("goal native route is driven by policy, preserves renamed token, and gates model work",async t=>{
 const {dshCommandAction,dshCatalogCommands,readDSHCommands}=await client(t);
 const accepted=[];await readDSHCommands("project","chat",new AbortController().signal,()=>true,value=>accepted.push(value),async()=>catalog);
 assert.deepEqual(accepted,[catalog]);assert.deepEqual(dshCatalogCommands(catalog,{commands:true}),[goal]);
 for(const command of ["/native-goal","/native-goal clear","/native-goal PAUSE"]){assert.deepEqual(dshCommandAction(command,[goal]),{kind:"control",command,executionMode:"operation"});}
 for(const command of ["/native-goal create objective","/native-goal edit objective","/native-goal resume","/native-goal stop","/native-goal off","/native-goal\npause","/native-goal \nclear","/native-goal \npause","/native-goal clear extra"]){
  const action=dshCommandAction(command,[goal]);assert.equal(action.kind,"error");assert.match(action.error,/currently supports/);
 }
 assert.equal(dshCommandAction("/goal",[goal]).kind,"error","renamed producer must not fall back to local goal");
 assert.equal(dshCommandAction("/native-goal",[goal],true).kind,"error");
 for(const invalid of [{...goal,executionMode:undefined},{...goal,executionMode:"future"}]){
  assert.deepEqual(dshCatalogCommands({...catalog,commands:[invalid]},{commands:true}),[]);
  await assert.rejects(readDSHCommands("project","chat",new AbortController().signal,()=>true,()=>assert.fail("bad policy was accepted"),async()=>({...catalog,commands:[invalid]})),/Invalid DSH command catalog/);
 }
});
test("goal menu and operation status retain goal semantics",async t=>{
 const {dshOperationStatus,dshResultNotices,isCommandOperation}=await client(t);
 const html=render(h(SlashCommandMenu,{t:key=>key,commands:[goal],nativeControls:true,activeIndex:0,onActiveIndex(){},onSelect(){}}));
 assert.match(html,/<strong>Goal<\/strong>/);assert.match(html,/lucide-goal/);assert.match(html,/\[clear\|pause\]/);assert.doesNotMatch(html,/lucide-minimize|Compact context|Plan mode/);
 assert.equal(dshOperationStatus(operation),"Running goal control…");
 assert.equal(dshOperationStatus({...operation,status:"cancelling"}),"Stopping goal control…");
 assert.equal(isCommandOperation(operation),true);assert.equal(isCommandOperation({...operation,kind:"future"}),false);
 const result={...operation,status:"unknown",history_status:"unverified",message:"Native literal <goal>",created_at:1};
 const notice=dshResultNotices([result],key=>key)[0].message;assert.match(notice,/Native literal <goal>/);assert.match(notice,/Goal history/);assert.doesNotMatch(notice,/compaction/);
 const blocked={...operation,status:"failed",history_status:"confirmed",message:"Goal is blocked.\nround-limit: hit round limit",created_at:2};
 const blockedNotice=dshResultNotices([blocked],key=>key==="Goal is blocked."?"目标已受阻。":key)[0].message;
 assert.equal(blockedNotice,"目标已受阻。\nround-limit: hit round limit");
});
test("goal operation and Stop use one public UUID and never replay unknown command POST",async t=>{
 const {executeDSHControl,stopDSHOperation}=await client(t);const calls=[];
 const result=await executeDSHControl("chat / one","/native-goal pause","operation",async(path,body)=>{calls.push({path,body});return {message:"Goal control accepted.",operation};});
 assert.deepEqual(result.operation,operation);
 await stopDSHOperation("chat / one",operation.id,async(path,body)=>{calls.push({path,body});return {};});
 assert.deepEqual(calls,[{path:"/chats/chat%20%2F%20one/commands",body:{command:"/native-goal pause",execution_mode:"operation"}},{path:"/chats/chat%20%2F%20one/stop",body:{operation_id:operation.id}}]);
 let attempts=0;await assert.rejects(executeDSHControl("chat","/native-goal clear","operation",async()=>{attempts++;throw new TypeError("lost response");}),/lost response/);assert.equal(attempts,1);
});
test("goal full policy routes short controls to operation and work commands to message turns",async t=>{
 const {dshCommandAction,dshCatalogCommands,readDSHCommands}=await client(t);
 const fullGoal={...goal,argumentPolicy:"goal",argumentHint:"[<objective>|clear|edit <objective>|pause|resume]"};
 const fullCatalog={...catalog,commands:[fullGoal]};
 const accepted=[];await readDSHCommands("project","chat",new AbortController().signal,()=>true,value=>accepted.push(value),async()=>fullCatalog);
 assert.deepEqual(accepted,[fullCatalog]);assert.deepEqual(dshCatalogCommands(fullCatalog,{commands:true}),[fullGoal]);
 for(const command of ["/native-goal","/native-goal clear","/native-goal PAUSE"]){
  assert.deepEqual(dshCommandAction(command,[fullGoal]),{kind:"control",command,executionMode:"operation"});
 }
 for(const command of ["/native-goal ship feature","/native-goal edit revised objective","/native-goal EDIT\nmultiline objective","/native-goal resume","/native-goal RESUME","/native-goal stop","/native-goal off","/native-goal\nmultiline objective"]){
  assert.deepEqual(dshCommandAction(command,[fullGoal]),{kind:"message"});
 }
 assert.deepEqual(dshCommandAction("/native-goal edit",[fullGoal]),{kind:"error",error:"Goal editing requires a replacement objective."});
 assert.deepEqual(dshCommandAction("/native-goal EDIT",[fullGoal]),{kind:"error",error:"Goal editing requires a replacement objective."});
 for(const bad of ["/native-goal\npause","/native-goal\nresume","/native-goal\nclear"]){
  assert.equal(dshCommandAction(bad,[fullGoal]).kind,"error");
 }
 assert.equal(dshCommandAction("/native-goal ship",[fullGoal],true).kind,"error");
 const html=render(h(SlashCommandMenu,{t:key=>key,commands:[fullGoal],nativeControls:true,activeIndex:0,onActiveIndex(){},onSelect(){}}));
 assert.match(html,/lucide-goal/);assert.match(html,/edit &lt;objective&gt;\|pause\|resume/);assert.doesNotMatch(html,/lucide-minimize/);
});
