import com.cloudgeek.spool.android.NativeIUIProbeEngine;
import java.nio.file.Files;
import java.nio.file.Path;

/** 可复用的主机 JNI 契约检查，不依赖 Android SDK 类或设备访问。 */
public final class IUIProbeHostCheck {
    private static int assertions;

    private static void equal(String expected, String actual) {
        assertions++;
        if (!expected.equals(actual))
            throw new AssertionError("Case " + assertions + ": expected " + expected + "; got " + actual);
    }

    private static void failure(String text, Runnable action) {
        assertions++;
        try {
            action.run();
            throw new AssertionError("Case " + assertions + ": missing RuntimeException");
        } catch (RuntimeException error) {
            if (error.getMessage() == null || !error.getMessage().contains(text))
                throw new AssertionError("Case " + assertions + ": " + error.getMessage(), error);
        }
    }

    private static String evaluate(long handle, String source) {
        return NativeIUIProbeEngine.evaluate(handle, source, 1000);
    }

    private static String quote(String source) {
        return "\"" + source.replace("\\", "\\\\").replace("\"", "\\\"")
            .replace("\n", "\\n").replace("\r", "\\r") + "\"";
    }

    public static void main(String[] paths) throws Exception {
        long guest = NativeIUIProbeEngine.create(16 * 1024 * 1024, 512 * 1024);
        long trusted = NativeIUIProbeEngine.create(128 * 1024 * 1024, 2 * 1024 * 1024);
        try {
            equal("3", evaluate(guest, "1+2"));
            String unicode = "\u4e2d\u6587" + new String(Character.toChars(0x1f600));
            equal(unicode, evaluate(guest, quote(unicode)));
            equal("a" + (char) 0 + "b", evaluate(guest, "\"a\\u0000b\""));
            equal(String.valueOf((char) 0xd800), evaluate(guest, "\"\\ud800\""));
            equal(String.valueOf((char) 0xdc00), evaluate(guest, "\"\\udc00\""));
            equal(String.valueOf((char) 0xd800), evaluate(guest, quote(String.valueOf((char) 0xd800))));
            equal("undefined", evaluate(guest, "void 0"));
            equal("undefined,undefined,undefined,undefined,undefined,undefined", evaluate(guest,
                "[typeof console,typeof fetch,typeof require,typeof Java,typeof std,typeof os].join(',')"));
            equal("7", evaluate(guest, "globalThis.marker=7"));
            equal("undefined", evaluate(trusted, "typeof marker"));
            equal("262144", String.valueOf(evaluate(guest, "'x'.repeat(262144)").length()));
            failure("256 KiB", () -> evaluate(guest, "'x'.repeat(262145)"));
            failure("Error: " + unicode, () -> evaluate(guest, "throw new Error(" + quote(unicode) + ")"));
            failure("SyntaxError", () -> evaluate(guest, "let ="));
            long before = System.nanoTime();
            failure("timed out", () -> NativeIUIProbeEngine.evaluate(guest, "for(;;){}", 30));
            if (System.nanoTime() - before > 2_000_000_000L)
                throw new AssertionError("Infinite loop exceeded deadline tolerance");
            equal("42", evaluate(guest, "6*7"));
            failure("timed out", () -> NativeIUIProbeEngine.evaluate(guest, "({toString(){for(;;){}}})", 30));
            failure("timed out", () -> NativeIUIProbeEngine.evaluate(guest, "throw {toString(){for(;;){}}}", 30));
            failure("cannot block", () -> evaluate(guest,
                "Atomics.wait(new Int32Array(new SharedArrayBuffer(4)),0,0)"));
            failure("stack overflow", () -> evaluate(guest, "(function recurse(){return recurse()})()"));
            failure("out of memory", () -> evaluate(guest, "new ArrayBuffer(32*1024*1024)"));
            equal("42", evaluate(guest, "42"));
            long function = NativeIUIProbeEngine.retain(guest,
                "(()=>{let secret=3;return x=>JSON.stringify({sum:secret+x,text:" + quote(unicode) + "})})()", 1000);
            equal("{\"sum\":7,\"text\":" + quote(unicode) + "}",
                NativeIUIProbeEngine.call(guest, function, "[4]", 1000));
            equal("undefined", evaluate(guest, "typeof secret"));
            failure("another handle", () -> NativeIUIProbeEngine.call(trusted, function, "[]", 1000));
            failure("JSON array", () -> NativeIUIProbeEngine.call(guest, function, "{}", 1000));
            failure("SyntaxError", () -> NativeIUIProbeEngine.call(guest, function, "[", 1000));
            failure("256 KiB", () -> NativeIUIProbeEngine.call(guest, function,
                "[\"" + "x".repeat(262144) + "\"]", 1000));
            failure("64 positional", () -> NativeIUIProbeEngine.call(guest, function,
                "[" + "0,".repeat(64) + "0]", 1000));
            failure("function", () -> NativeIUIProbeEngine.retain(guest, "42", 1000));
            NativeIUIProbeEngine.release(guest, function);
            failure("released", () -> NativeIUIProbeEngine.call(guest, function, "[]", 1000));
            long loop = NativeIUIProbeEngine.retain(guest, "()=>{for(;;){}}", 1000);
            failure("timed out", () -> NativeIUIProbeEngine.call(guest, loop, "[]", 30));
            failure("positive", () -> NativeIUIProbeEngine.evaluate(guest, "1", 0));
            failure("must not be null", () -> NativeIUIProbeEngine.evaluate(guest, null, 1000));

            NativeIUIProbeEngine.evaluate(trusted, Files.readString(Path.of(paths[0])), 10000);
            String counter = "export default function Counter(){const[count,setCount]=useValue('count',0);"
                + "const[name,setName]=useValue('name','');return <Stack>"
                + "<Button label={'Count '+count} onClick={()=>setCount(count+1)}/>"
                + "<Input label='Name' value={name} onChange={setName}/>";
            String compiled = NativeIUIProbeEngine.evaluate(trusted,
                "(()=>{const r=JSON.parse(iuiCompile(" + quote(counter) + ",true));"
                + "if(typeof r.code!=='string'||r.completed!==false)throw Error('Invalid streaming result');"
                + "return JSON.stringify({codeBytes:r.code.length,completed:r.completed})})()", 3000);
            System.out.println("Open-outer-Counter compiler result: " + compiled);
            equal("true", evaluate(trusted,
                "(()=>{const r=JSON.parse(iuiValidate({type:'Text',text:'probe'},{}));"
                + "return !!r.tree&&r.tree.type==='Text'&&!!r.values})()"));
            NativeIUIProbeEngine.evaluate(guest, Files.readString(Path.of(paths[1])), 3000);
            equal("function", evaluate(guest, "typeof Error.isError"));
            equal("true", evaluate(guest, "Error.isError(new Error('probe'))"));

            // 只验证新原语的共享编译/客体/树协议，不代表原生 View 已支持这些控件。
            String choices = "export default function Choices(){return <Stack>"
                + "<RadioGroup label='Plan' value='basic' options={['basic','pro']} onChange={()=>{}}/>"
                + "<Checkbox label='Backups' checked={true} onChange={()=>{}}/>"
                + "<Switch label='Mirror' checked={false} onChange={()=>{}}/>"
                + "<CheckboxGroup label='Extras' value={['backup']} options={['backup','audit']} onChange={()=>{}}/>"
                + "<NumberInput label='Amount' value={1.25} onChange={()=>{}}/>"
                + "<Textarea label='Notes' value='probe' onChange={()=>{}}/>"
                + "<Segmented label='View' value='summary' options={['summary','details']} onChange={()=>{}}/></Stack>}";
            String choiceFactory = evaluate(trusted,
                "JSON.parse(iuiCompile(" + quote(choices) + ",false)).code");
            String prelude = Files.readString(Path.of(paths[1]));
            String choiceTree = NativeIUIProbeEngine.evaluate(guest,
                "(()=>{const controller=(" + prelude + ")(()=> 'null',()=>{},"
                + "()=>{throw Error('resource limit')},'host-choices');"
                + "controller.mountFactory(" + choiceFactory + ");return controller.renderComponent()})()", 3000);
            equal("RadioGroup,Checkbox,Switch,CheckboxGroup,NumberInput,Textarea,Segmented", evaluate(guest,
                "JSON.parse(" + quote(choiceTree) + ").children.map(node=>node.type).join(',')"));
            equal("RadioGroup,Checkbox,Switch,CheckboxGroup,NumberInput,Textarea,Segmented", evaluate(trusted,
                "JSON.parse(iuiValidate(JSON.parse(" + quote(choiceTree)
                + "),{})).tree.children.map(node=>node.type).join(',')"));
        } finally {
            NativeIUIProbeEngine.close(guest);
            NativeIUIProbeEngine.close(trusted);
        }
        failure("closed", () -> NativeIUIProbeEngine.evaluate(guest, "1", 1000));
        failure("closed", () -> NativeIUIProbeEngine.close(guest));
        NativeIUIProbeEngine.close(0);
        failure("positive", () -> NativeIUIProbeEngine.create(0, 1));
        System.out.println("PASS " + assertions + " JNI assertions, streaming compiler and production prelude");
    }
}
