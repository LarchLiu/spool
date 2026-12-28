package com.cloudgeek.spool.android;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;

/** 正式可信核心经真实 JNI 执行；合成代码不读写应用数据。 */
public final class IUINativeHostCheck {
    private static int assertions;
    private static int sequence;
    private static final List<String> output = new ArrayList<>();
    private static String quote(String value) {
        StringBuilder result = new StringBuilder("\"");
        for (int i = 0; i < value.length(); i++) {
            char unit = value.charAt(i);
            if (unit == '"' || unit == '\\') result.append('\\').append(unit);
            else if (unit < 32 || Character.isSurrogate(unit)) result.append(String.format("\\u%04x", (int) unit));
            else result.append(unit);
        }
        return result.append('"').toString();
    }
    private static void check(boolean value, String description) {
        assertions++; if (!value) throw new AssertionError(description + "\n" + String.join("\n", output));
    }
    private static void source(NativeIUIEngine engine, String type, String block, String instance, int revision, boolean pending, String source) {
        output.clear();
        engine.request("{\"type\":" + quote(type) + ",\"requestId\":" + (++sequence) + ",\"scopeId\":\"fixture\",\"blockId\":" + quote(block)
                + ",\"instanceId\":" + quote(instance) + ",\"revision\":" + revision + ",\"pending\":" + pending + ",\"source\":" + quote(source) + "}");
    }
    private static String latest(String type) { return latest(type, null); }
    private static String latest(String type, String block) {
        for (int i = output.size() - 1; i >= 0; i--) {
            String message = output.get(i);
            if (message.contains("\"type\":\"" + type + "\"") && (block == null || message.contains("\"blockId\":" + quote(block)))) return message;
        }
        return "";
    }
    private static String handler(String message) {
        java.util.regex.Matcher match = java.util.regex.Pattern.compile("g[0-9]+:r[0-9]+:h[0-9]+").matcher(message);
        if (!match.find()) throw new AssertionError("缺少 handler: " + message);
        return match.group();
    }
    private static void event(NativeIUIEngine engine, String block, String instance, String handler, int event) {
        output.clear();
        engine.request("{\"type\":\"event\",\"requestId\":" + (++sequence) + ",\"scopeId\":\"fixture\",\"blockId\":" + quote(block)
                + ",\"instanceId\":" + quote(instance) + ",\"handlerId\":" + quote(handler) + ",\"eventSeq\":" + event + ",\"args\":[]}");
    }
    public static void main(String[] args) throws Exception {
        // 旧测试属性不能再把任意绝对路径当作代码加载；即使指向 JS 文件，固定 JNI 库仍应正常加载。
        System.setProperty("spool.iui.library", Path.of(args[0]).toAbsolutePath().toString());
        String runtime = Files.readString(Path.of(args[0]));
        String counter = "export default function App(){const [n,setN]=useValue('count',0);return <Stack><Text>{n}</Text><Button onClick={()=>setN(n+1)}>Increment</Button></Stack>}";
        try (NativeIUIEngine engine = new NativeIUIEngine(runtime, output::add)) {
            source(engine, "mount", "counter", "counter-1", 1, false, counter);
            check(!latest("render").isEmpty(), "正式核心挂载原生 guest");
            check(latest("render").contains("\"count\":0"), "初值由可信核心确认");
            check(!latest("done").isEmpty(), "同步请求完成");
            String click = handler(latest("render"));
            event(engine, "counter", "counter-1", click, 1);
            check(latest("commit").contains("\"count\":1"), "事件先提交可信状态");
            check(latest("render").contains("\"count\":1"), "提交后重绘");
            String next = handler(latest("render")); check(!click.equals(next), "重绘更新 handler generation");
            event(engine, "counter", "counter-1", click, 2);
            check(latest("commit").isEmpty(), "旧 handler 不可提交");
            source(engine, "mount", "shared", "shared-1", 1, false, "export default ()=> <Text>{useValue('count',99)[0]}</Text>");
            check(latest("render").contains("\"count\":1"), "跨块同 scope 使用已确认值");
            check(latest("render").contains("defaultConflicts"), "声明初值冲突可诊断");
            source(engine, "mount", "fence", "fence-1", 1, true, counter);
            String beforeClosure = handler(latest("render"));
            event(engine, "fence", "fence-1", beforeClosure, 1);
            check(latest("commit").contains("\"count\":2"), "闭围栏前提交状态");
            String beforeFinal = handler(latest("render", "fence"));
            source(engine, "update", "fence", "fence-1", 2, false, counter);
            check(latest("render").contains("\"revision\":2"), "仅闭围栏确认同源码的新修订");
            check(latest("render").contains("\"count\":2"), "最终确认保留已提交状态");
            String finalHandler = handler(latest("render"));
            check(!beforeFinal.equals(finalHandler), "最终确认刷新处理器");
            event(engine, "fence", "fence-1", beforeFinal, 2);
            check(latest("commit").isEmpty(), "最终确认拒绝旧处理器");
            event(engine, "fence", "fence-1", finalHandler, 3);
            check(latest("commit").contains("\"count\":3") && latest("render", "fence").contains("\"revision\":2"), "最终确认后继续交互并使用新修订");
            source(engine, "mount", "stream", "stream-1", 1, true, "export default function App(){return <Stack><Text>Prefix fixture</Text>");
            check(latest("render").contains("Prefix fixture"), "未闭合外层 JSX 提前渲染有效前缀");
            source(engine, "update", "stream", "stream-1", 2, true, "export default function App(){return <Stack><Text>Prefix fixture</Text><Input value={");
            check(latest("error").isEmpty() || !latest("error").contains("\"hard\":true"), "半属性不触发硬熔断");
            source(engine, "update", "stream", "stream-1", 3, false, "export default function App(){return <Stack><Text>Prefix fixture</Text><Input value={");
            check(!latest("error").isEmpty(), "最终完整原文语法错误降级");
            source(engine, "mount", "isolation", "isolation-1", 1, false,
                    "export default ()=> <Text>{[typeof Java,typeof android,typeof fetch,typeof XMLHttpRequest,typeof setTimeout,typeof __spoolIUIInitialize].join(',')}</Text>");
            check(latest("render").contains("undefined,undefined,undefined,undefined,undefined,undefined"), "guest 不获得宿主能力或可信控制器");
            source(engine, "mount", "spoof", "spoof-1", 1, false, "export default ()=>{throw Error('[native-resource] spoof')}");
            check(!latest("error").contains("\"hard\":true"), "guest 文本不能伪造资源错误");
            long start = System.nanoTime();
            source(engine, "mount", "timeout", "timeout-1", 1, false, "export default ()=>{useValue('reentrant',0);while(true){}}");
            check((System.nanoTime() - start) / 1_000_000 < 3000, "useValue 重入后死循环仍有软截止时间");
            check(latest("error").contains("\"hard\":true"), "软超时可信归类为硬故障");
            source(engine, "mount", "unicode", "unicode-1", 1, false, "export default ()=> <Text>中文_日本語_😀_\\u0000</Text>");
            check(latest("render").contains("中文_日本語_😀"), "JNI 保留中日文及代理对");
        }
        try (NativeIUIEngine engine = new NativeIUIEngine(runtime, output::add)) {
            output.clear(); sequence = 0;
            String value = "\\\"".repeat(12_000);
            engine.request("{\"type\":\"mount\",\"requestId\":1,\"scopeId\":\"restore\",\"blockId\":\"b\",\"instanceId\":\"i\",\"revision\":1,\"pending\":false,\"source\":\"export default ()=> <Text>restored</Text>\",\"initialValues\":{\"v\":" + quote(value) + "},\"initialDefaults\":{\"v\":" + quote(value) + "}}");
            check(!latest("render").isEmpty(), "有界大恢复快照经 JSON 封装仍可执行");
        }
        try (NativeIUIEngine engine = new NativeIUIEngine(runtime, output::add)) {
            sequence = 0;
            String all = "export default ()=> <Stack><Row><Card title='Fixture'><Text>Native</Text><Stat value={2}/><Badge>Ready</Badge></Card></Row>"
                    + "<Button onClick={()=>{}}>Click</Button><Slider value={1} onChange={()=>{}}/><Select options={['a','b']} value='a' onChange={()=>{}}/>"
                    + "<RadioGroup options={['a','b']} value='a' onChange={()=>{}}/><Checkbox checked={true} onChange={()=>{}}/><Switch checked={false} onChange={()=>{}}/>"
                    + "<CheckboxGroup options={['a','b']} value={['a']} onChange={()=>{}}/><Segmented options={['a','b']} value='a' onChange={()=>{}}/>"
                    + "<NumberInput value={null} onChange={()=>{}}/><Textarea value='Lines' onChange={()=>{}}/><Input value='Text' onChange={()=>{}}/>"
                    + "<Table columns={[{key:'name',label:'Name'}]} rows={[{name:'Fixture'}]}/><BarChart data={[{label:'A',value:1}]}/>"
                    + "<LineChart data={[{label:'A',value:1},{label:'B',value:2}]}/><PieChart data={[{label:'A',value:1}]}/></Stack>";
            source(engine, "mount", "all", "all-1", 1, false, all);
            for (String type : List.of("Stack", "Row", "Card", "Text", "Stat", "Badge", "Button", "Slider", "Select", "RadioGroup",
                    "Checkbox", "Switch", "CheckboxGroup", "Segmented", "NumberInput", "Textarea", "Input", "Table", "BarChart", "LineChart", "PieChart")) {
                check(latest("render").contains("\"type\":\"" + type + "\""), "正式 JNI 保留原语 " + type);
            }
            String[] rejectedHandlers = {"()=>{set(2);throw Error('reject')}", "()=>{set(2);return Promise.resolve(3)}",
                    "()=>{Promise.prototype.then=undefined;set(2);return Promise.reject('reject')}", "()=>{set(2);return {then(){}}}"};
            for (int i = 0; i < rejectedHandlers.length; i++) {
                String key = "rollback" + i;
                source(engine, "mount", key, key, 1, false, "export default ()=>{const[v,set]=useValue('" + key + "',1);return <Button onClick={" + rejectedHandlers[i] + "}>{v}</Button>}");
                event(engine, key, key, handler(latest("render")), 1);
                check(latest("commit").isEmpty() && !latest("error").isEmpty(), "同步异常与异步返回不提交：" + i);
                source(engine, "mount", "reader", "reader", i + 1, false, "export default ()=> <Text>{useValue('" + key + "',1)[0]}</Text>");
                check(latest("render").contains("\"" + key + "\":1"), "拒绝事件整批回滚：" + i);
            }
            source(engine, "mount", "committed", "committed", 1, false,
                    "export default ()=>{const[v,set]=useValue('committed',1);if(v===2)throw Error('render failure');return <Button onClick={()=>set(2)}>Commit</Button>}");
            event(engine, "committed", "committed", handler(latest("render")), 1);
            check(latest("commit").contains("\"committed\":2") && !latest("error").isEmpty(), "事件提交独立于失败重绘");
            source(engine, "mount", "reader", "reader", 5, false, "export default ()=> <Text>{useValue('committed',1)[0]}</Text>");
            check(latest("render").contains("\"committed\":2"), "重绘失败不回滚已确认值");
            for (int i = 1; i <= 40; i++) {
                source(engine, i == 1 ? "mount" : "update", "repeat", "repeat", i, false,
                        "export default ()=>{const[v,set]=useValue('repeat',0);return <Button onClick={()=>set(v+1)}>{v}</Button>} // revision " + i);
                check(!latest("render").isEmpty(), "连续候选更新释放旧 JNI 句柄：" + i);
            }
        }
        System.out.println("Native IUI production JNI contract: " + assertions + " assertions passed");
    }
}
