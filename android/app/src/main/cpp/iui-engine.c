#define _POSIX_C_SOURCE 200809L
#include <jni.h>
#include <quickjs.h>
#include <stdint.h>
#include <stdlib.h>
#include <time.h>
#include <string.h>

#define NATIVE_IPC_BYTES (640u * 1024u)
// 可信 JSON 位置参数会再次转义，封装上限与 wire 消息上限分开。
#define NATIVE_CALL_BYTES (4u * 1024u * 1024u)

#define PROBE_JSON_BYTES (256u * 1024u)
#define PROBE_MAX_ARGS 64
#define PROBE_MAX_FUNCTIONS 1024

typedef struct ProbeFunction {
    jlong token;
    JSValue value;
    int persistent;
    struct ProbeFunction *next;
} ProbeFunction;

typedef struct NativeCallback {
    jlong token;
    JSValue callback;
    struct NativeCallback *next;
} NativeCallback;

typedef struct ProbeHandle {
    jlong token;
    JSRuntime *runtime;
    JSContext *context;
    int64_t deadline_ns;
    int interrupted;
    unsigned int function_count;
    ProbeFunction *functions;
    NativeCallback *callbacks;
    struct ProbeHandle *owner;
    int64_t phase_deadline_ns;
    JNIEnv *env;
    jobject sink;
    jmethodID emit;
    struct ProbeHandle *next;
} ProbeHandle;

// 正式隔离服务在同一线程持有这些对象。使用 token 而非裸指针，
// 无需解引用即可拒绝失效或跨 runtime 的句柄。
static ProbeHandle *handles;
static uint64_t next_token = 1;

static jlong allocate_token(void) {
    if (next_token > INT64_MAX) return 0;
    return (jlong)next_token++;
}

static void fail(JNIEnv *env, const char *message) {
    if ((*env)->ExceptionCheck(env)) return;
    jclass type = (*env)->FindClass(env, "java/lang/RuntimeException");
    if (type != NULL) {
        // 只有固定 ASCII 诊断使用 JNI 的 modified UTF-8 API。
        (*env)->ThrowNew(env, type, message);
        (*env)->DeleteLocalRef(env, type);
    }
}

static ProbeHandle *get_handle(JNIEnv *env, jlong token) {
    for (ProbeHandle *handle = handles; handle != NULL; handle = handle->next)
        if (handle->token == token) return handle;
    fail(env, "QuickJS handle is invalid or closed");
    return NULL;
}

static ProbeFunction *get_function(JNIEnv *env, ProbeHandle *handle, jlong token) {
    for (ProbeFunction *item = handle->functions; item != NULL; item = item->next)
        if (item->token == token) return item;
    fail(env, "QuickJS function is invalid, released, or belongs to another handle");
    return NULL;
}

static int64_t monotonic_now_ns(void) {
    struct timespec now;
    if (clock_gettime(CLOCK_MONOTONIC, &now) != 0) return -1;
    return (int64_t)now.tv_sec * 1000000000LL + now.tv_nsec;
}

static int interrupt_handler(JSRuntime *runtime, void *opaque) {
    ProbeHandle *handle = opaque;
    (void)runtime;
    if (handle->deadline_ns == 0) return 0;
    int64_t now = monotonic_now_ns();
    if (now < 0 || now >= handle->deadline_ns) {
        handle->interrupted = 1;
        return 1;
    }
    return 0;
}

static int begin(JNIEnv *env, ProbeHandle *handle, jint timeout_millis) {
    if (timeout_millis <= 0) {
        fail(env, "QuickJS timeout must be positive");
        return 0;
    }
    int64_t now = monotonic_now_ns();
    if (now < 0 || now > INT64_MAX - (int64_t)timeout_millis * 1000000LL) {
        fail(env, "Cannot establish QuickJS monotonic deadline");
        return 0;
    }
    JS_UpdateStackTop(handle->runtime);
    handle->interrupted = 0;
    handle->deadline_ns = now + (int64_t)timeout_millis * 1000000LL;
    return 1;
}

static void end(ProbeHandle *handle) {
    // 失败调用不得把异常或截止时间遗留到下一次求值。
    JSValue exception = JS_GetException(handle->context);
    JS_FreeValue(handle->context, exception);
    handle->deadline_ns = 0;
}

static char *copy_source(JNIEnv *env, jstring source, size_t *length) {
    if (source == NULL) {
        fail(env, "QuickJS source/arguments must not be null");
        return NULL;
    }
    jsize units = (*env)->GetStringLength(env, source);
    if ((size_t)units > (SIZE_MAX - 1) / 3) {
        fail(env, "QuickJS input is too large");
        return NULL;
    }
    char *utf8 = malloc((size_t)units * 3 + 1);
    if (utf8 == NULL) {
        fail(env, "Allocating QuickJS input");
        return NULL;
    }
    const jchar *utf16 = (*env)->GetStringChars(env, source, NULL);
    if (utf16 == NULL) {
        free(utf8);
        return NULL;
    }
    size_t used = 0;
    for (jsize i = 0; i < units; i++) {
        uint32_t c = utf16[i];
        if (c >= 0xd800 && c <= 0xdbff && i + 1 < units &&
            utf16[i + 1] >= 0xdc00 && utf16[i + 1] <= 0xdfff) {
            c = 0x10000 + ((c - 0xd800) << 10) +
                ((uint32_t)utf16[++i] - 0xdc00);
        }
        // QuickJS 以 WTF-8 接受孤立 surrogate。不能使用 GetStringUTFChars，
        // 因为 modified UTF-8 对 NUL 和 surrogate 对采用不同编码。
        if (c <= 0x7f) {
            utf8[used++] = (char)c;
        } else if (c <= 0x7ff) {
            utf8[used++] = (char)(0xc0 | (c >> 6));
            utf8[used++] = (char)(0x80 | (c & 0x3f));
        } else if (c <= 0xffff) {
            utf8[used++] = (char)(0xe0 | (c >> 12));
            utf8[used++] = (char)(0x80 | ((c >> 6) & 0x3f));
            utf8[used++] = (char)(0x80 | (c & 0x3f));
        } else {
            utf8[used++] = (char)(0xf0 | (c >> 18));
            utf8[used++] = (char)(0x80 | ((c >> 12) & 0x3f));
            utf8[used++] = (char)(0x80 | ((c >> 6) & 0x3f));
            utf8[used++] = (char)(0x80 | (c & 0x3f));
        }
    }
    (*env)->ReleaseStringChars(env, source, utf16);
    utf8[used] = '\0';
    *length = used;
    return utf8;
}

static jstring new_string_limit(JNIEnv *env, const char *utf8, size_t length, size_t limit) {
    if (length > limit) {
        fail(env, "QuickJS string exceeds 256 KiB of UTF-8");
        return NULL;
    }
    jchar *utf16 = malloc((length + 1) * sizeof(*utf16));
    if (utf16 == NULL) {
        fail(env, "Allocating Java UTF-16 result");
        return NULL;
    }
    size_t at = 0;
    jsize used = 0;
    while (at < length) {
        uint32_t c = (unsigned char)utf8[at++];
        unsigned int continuation = 0;
        uint32_t minimum = 0;
        if (c < 0x80) {
            utf16[used++] = (jchar)c;
            continue;
        } else if (c >= 0xc2 && c <= 0xdf) {
            c &= 0x1f;
            continuation = 1;
            minimum = 0x80;
        } else if (c >= 0xe0 && c <= 0xef) {
            c &= 0x0f;
            continuation = 2;
            minimum = 0x800;
        } else if (c >= 0xf0 && c <= 0xf4) {
            c &= 0x07;
            continuation = 3;
            minimum = 0x10000;
        } else {
            goto invalid;
        }
        if (continuation > length - at) goto invalid;
        for (unsigned int i = 0; i < continuation; i++) {
            unsigned char next = (unsigned char)utf8[at++];
            if ((next & 0xc0) != 0x80) goto invalid;
            c = (c << 6) | (next & 0x3f);
        }
        if (c < minimum || c > 0x10ffff) goto invalid;
        if (c <= 0xffff) {
            // 以 UTF-16 保留孤立的 JS surrogate 码元及 NUL。
            utf16[used++] = (jchar)c;
        } else {
            c -= 0x10000;
            utf16[used++] = (jchar)(0xd800 | (c >> 10));
            utf16[used++] = (jchar)(0xdc00 | (c & 0x3ff));
        }
    }
    jstring result = (*env)->NewString(env, utf16, used);
    free(utf16);
    return result;
invalid:
    free(utf16);
    fail(env, "QuickJS returned invalid UTF-8");
    return NULL;
}

static jstring new_string(JNIEnv *env, const char *utf8, size_t length) {
    return new_string_limit(env, utf8, length, PROBE_JSON_BYTES);
}

static void throw_js_exception(JNIEnv *env, ProbeHandle *handle) {
    if (handle->interrupted) {
        fail(env, "QuickJS execution timed out");
        return;
    }
    JSValue exception = JS_GetException(handle->context);
    size_t length = 0;
    // toString 可能执行 guest 代码，此处仍须保持中断截止时间生效。
    const char *message = JS_ToCStringLen(handle->context, &length, exception);
    JS_FreeValue(handle->context, exception);
    if (handle->interrupted || message == NULL || length > PROBE_JSON_BYTES) {
        if (message != NULL) JS_FreeCString(handle->context, message);
        fail(env, handle->interrupted ? "QuickJS execution timed out" :
                                       "QuickJS exception (message unavailable)");
        return;
    }
    jstring text = new_string(env, message, length);
    JS_FreeCString(handle->context, message);
    if (text == NULL) return;
    jclass type = (*env)->FindClass(env, "java/lang/RuntimeException");
    if (type != NULL) {
        jmethodID constructor = (*env)->GetMethodID(env, type, "<init>",
                                                   "(Ljava/lang/String;)V");
        if (constructor != NULL) {
            jthrowable error = (*env)->NewObject(env, type, constructor, text);
            if (error != NULL) {
                (*env)->Throw(env, error);
                (*env)->DeleteLocalRef(env, error);
            }
        }
        (*env)->DeleteLocalRef(env, type);
    }
    (*env)->DeleteLocalRef(env, text);
}

static jstring string_result(JNIEnv *env, ProbeHandle *handle, JSValue value) {
    if (JS_IsException(value)) {
        throw_js_exception(env, handle);
        return NULL;
    }
    size_t length = 0;
    const char *text = JS_ToCStringLen(handle->context, &length, value);
    JS_FreeValue(handle->context, value);
    if (text == NULL || handle->interrupted) {
        if (text != NULL) JS_FreeCString(handle->context, text);
        throw_js_exception(env, handle);
        return NULL;
    }
    jstring result = new_string(env, text, length);
    JS_FreeCString(handle->context, text);
    return result;
}

JNIEXPORT jlong JNICALL
Java_com_cloudgeek_spool_android_NativeIUIEngine_create(
    JNIEnv *env, jclass type, jint memory_bytes, jint stack_bytes) {
    (void)type;
    if (memory_bytes <= 0 || stack_bytes <= 0) {
        fail(env, "QuickJS memory and stack limits must be positive");
        return 0;
    }
    ProbeHandle *handle = calloc(1, sizeof(*handle));
    if (handle == NULL) {
        fail(env, "Allocating QuickJS handle");
        return 0;
    }
    handle->token = allocate_token();
    handle->runtime = JS_NewRuntime();
    if (handle->runtime == NULL || handle->token == 0) {
        if (handle->runtime != NULL) JS_FreeRuntime(handle->runtime);
        free(handle);
        fail(env, "Creating QuickJS runtime");
        return 0;
    }
    JS_SetMemoryLimit(handle->runtime, (size_t)memory_bytes);
    JS_SetMaxStackSize(handle->runtime, (size_t)stack_bytes);
    JS_SetCanBlock(handle->runtime, 0); // 禁止 Atomics.wait 绕过截止时间。
    JS_SetInterruptHandler(handle->runtime, interrupt_handler, handle);
    // 不安装 quickjs-libc、标准模块、模块加载器、jobs pump、console、
    // Java 桥、定时器、文件或网络绑定。
    JS_SetModuleLoaderFunc(handle->runtime, NULL, NULL, NULL);
    handle->env = env;
    handle->context = JS_NewContext(handle->runtime);
    if (handle->context == NULL) {
        JS_FreeRuntime(handle->runtime);
        free(handle);
        fail(env, "Creating QuickJS context within resource limits");
        return 0;
    }
    handle->next = handles;
    handles = handle;
    return handle->token;
}

JNIEXPORT jstring JNICALL
Java_com_cloudgeek_spool_android_NativeIUIEngine_evaluate(
    JNIEnv *env, jclass type, jlong token, jstring source, jint timeout_millis) {
    (void)type;
    ProbeHandle *handle = get_handle(env, token);
    if (handle == NULL || !begin(env, handle, timeout_millis)) return NULL;
    size_t length = 0;
    char *input = copy_source(env, source, &length);
    jstring result = NULL;
    if (input != NULL) {
        JSValue value = JS_Eval(handle->context, input, length, "<iui-probe>",
                                JS_EVAL_TYPE_GLOBAL);
        free(input);
        result = string_result(env, handle, value);
    }
    end(handle);
    return result;
}

JNIEXPORT jlong JNICALL
Java_com_cloudgeek_spool_android_NativeIUIEngine_retain(
    JNIEnv *env, jclass type, jlong token, jstring expression, jint timeout_millis) {
    (void)type;
    ProbeHandle *handle = get_handle(env, token);
    if (handle == NULL) return 0;
    if (handle->function_count >= PROBE_MAX_FUNCTIONS) {
        fail(env, "QuickJS retained function limit exceeded");
        return 0;
    }
    if (!begin(env, handle, timeout_millis)) return 0;
    jlong result = 0;
    size_t length = 0;
    char *input = copy_source(env, expression, &length);
    if (input != NULL) {
        JSValue value = JS_Eval(handle->context, input, length, "<iui-retain>",
                                JS_EVAL_TYPE_GLOBAL);
        free(input);
        if (JS_IsException(value)) {
            throw_js_exception(env, handle);
        } else if (!JS_IsFunction(handle->context, value)) {
            JS_FreeValue(handle->context, value);
            fail(env, "QuickJS retain expression must produce a function");
        } else {
            ProbeFunction *item = calloc(1, sizeof(*item));
            jlong function_token = allocate_token();
            if (item == NULL || function_token == 0) {
                free(item);
                JS_FreeValue(handle->context, value);
                fail(env, "Retaining QuickJS function");
            } else {
                item->token = function_token;
                item->value = value;
                item->next = handle->functions;
                handle->functions = item;
                handle->function_count++;
                result = function_token;
            }
        }
    }
    end(handle);
    return result;
}

JNIEXPORT jstring JNICALL
Java_com_cloudgeek_spool_android_NativeIUIEngine_call(
    JNIEnv *env, jclass type, jlong token, jlong function_token,
    jstring args_json, jint timeout_millis) {
    (void)type;
    ProbeHandle *handle = get_handle(env, token);
    if (handle == NULL) return NULL;
    ProbeFunction *function = get_function(env, handle, function_token);
    if (function == NULL || !begin(env, handle, timeout_millis)) return NULL;
    jstring result = NULL;
    JSValue array = JS_UNDEFINED;
    JSValue argv[PROBE_MAX_ARGS];
    unsigned int initialized = 0;
    size_t length = 0;
    char *input = copy_source(env, args_json, &length);
    if (input == NULL) goto cleanup;
    if (length > NATIVE_CALL_BYTES) {
        free(input);
        fail(env, "QuickJS JSON argument envelope exceeds limit");
        goto cleanup;
    }
    array = JS_ParseJSON(handle->context, input, length, "<iui-args>");
    free(input);
    if (JS_IsException(array)) {
        throw_js_exception(env, handle);
        goto cleanup;
    }
    if (JS_IsArray(handle->context, array) != 1) {
        fail(env, "QuickJS call arguments must be a JSON array");
        goto cleanup;
    }
    JSValue count_value = JS_GetPropertyStr(handle->context, array, "length");
    uint32_t count = 0;
    int count_status = JS_ToUint32(handle->context, &count, count_value);
    JS_FreeValue(handle->context, count_value);
    if (count_status < 0) {
        throw_js_exception(env, handle);
        goto cleanup;
    }
    if (count > PROBE_MAX_ARGS) {
        fail(env, "QuickJS call supports at most 64 positional arguments");
        goto cleanup;
    }
    for (; initialized < count; initialized++) {
        argv[initialized] = JS_GetPropertyUint32(handle->context, array, initialized);
        if (JS_IsException(argv[initialized])) {
            throw_js_exception(env, handle);
            goto cleanup;
        }
    }
    result = string_result(env, handle,
        JS_Call(handle->context, function->value, JS_UNDEFINED, (int)count, argv));
cleanup:
    for (unsigned int i = 0; i < initialized; i++)
        JS_FreeValue(handle->context, argv[i]);
    JS_FreeValue(handle->context, array);
    end(handle);
    return result;
}

JNIEXPORT void JNICALL
Java_com_cloudgeek_spool_android_NativeIUIEngine_release(
    JNIEnv *env, jclass type, jlong token, jlong function_token) {
    (void)type;
    ProbeHandle *handle = get_handle(env, token);
    if (handle == NULL) return;
    for (ProbeFunction **at = &handle->functions; *at != NULL; at = &(*at)->next) {
        ProbeFunction *item = *at;
        if (item->token != function_token) continue;
        *at = item->next;
        JS_FreeValue(handle->context, item->value);
        free(item);
        handle->function_count--;
        return;
    }
    fail(env, "QuickJS function is invalid, released, or belongs to another handle");
}

static void destroy_handle(JNIEnv *env, ProbeHandle *handle) {
    // 先释放 compiler 所拥有的 guest，避免跨 runtime 回调引用已释放的对象。
    for (;;) {
        ProbeHandle *child = handles;
        while (child != NULL && child->owner != handle) child = child->next;
        if (child == NULL) break;
        destroy_handle(env, child);
    }
    for (ProbeHandle **at = &handles; *at != NULL; at = &(*at)->next) {
        if (*at == handle) { *at = handle->next; break; }
    }
    while (handle->functions != NULL) {
        ProbeFunction *item = handle->functions;
        handle->functions = item->next;
        JS_FreeValue(handle->context, item->value);
        free(item);
    }
    JS_FreeContext(handle->context);
    JS_FreeRuntime(handle->runtime);
    while (handle->callbacks != NULL) {
        NativeCallback *callback = handle->callbacks;
        handle->callbacks = callback->next;
        JS_FreeValue(handle->owner->context, callback->callback);
        free(callback);
    }
    if (handle->sink != NULL) (*env)->DeleteGlobalRef(env, handle->sink);
    free(handle);
}

JNIEXPORT void JNICALL
Java_com_cloudgeek_spool_android_NativeIUIEngine_close(
    JNIEnv *env, jclass type, jlong token) {
    (void)type;
    if (token == 0) return;
    ProbeHandle *handle = get_handle(env, token);
    if (handle != NULL) destroy_handle(env, handle);
}

// 以下入口只由可信 compiler runtime 的私有 nativeGuest 闭包调用。
static ProbeHandle *lookup_handle(jlong token) {
    for (ProbeHandle *h = handles; h != NULL; h = h->next)
        if (h->token == token) return h;
    return NULL;
}
static ProbeFunction *lookup_value(ProbeHandle *h, jlong token) {
    for (ProbeFunction *v = h->functions; v != NULL; v = v->next)
        if (v->token == token) return v;
    return NULL;
}
static jlong hold_value(ProbeHandle *h, JSValue value, int persistent) {
    if (h->function_count >= PROBE_MAX_FUNCTIONS) { JS_FreeValue(h->context, value); return 0; }
    ProbeFunction *v = calloc(1, sizeof(*v));
    if (v == NULL) { JS_FreeValue(h->context, value); return 0; }
    v->token = allocate_token(); v->value = value; v->persistent = persistent;
    v->next = h->functions; h->functions = v; h->function_count++;
    return v->token;
}
static void drop_value(ProbeHandle *h, jlong token) {
    for (ProbeFunction **at = &h->functions; *at != NULL; at = &(*at)->next) {
        ProbeFunction *v = *at;
        if (v->token != token) continue;
        *at = v->next; JS_FreeValue(h->context, v->value); free(v); h->function_count--; return;
    }
}
static int64_t argument_integer(JSContext *ctx, JSValueConst array, uint32_t index) {
    JSValue v = JS_GetPropertyUint32(ctx, array, index);
    int64_t result = 0;
    JS_ToInt64(ctx, &result, v); JS_FreeValue(ctx, v); return result;
}
static JSValue native_json(JSContext *ctx, JSValue value) {
    JSValue json = JS_JSONStringify(ctx, value, JS_UNDEFINED, JS_UNDEFINED);
    JS_FreeValue(ctx, value); return json;
}
static JSValue native_token(JSContext *ctx, jlong token) {
    return native_json(ctx, JS_NewInt64(ctx, token));
}
static JSValue native_result(JSContext *ctx, ProbeHandle *guest, JSValue value) {
    int failed = JS_IsException(value);
    if (failed) value = JS_GetException(guest->context);
    jlong token = hold_value(guest, value, 0);
    if (token == 0) return JS_ThrowInternalError(ctx, "[native-resource] Value handle limit exceeded");
    JSValue result = JS_NewObject(ctx);
    JS_SetPropertyStr(ctx, result, failed ? "error" : "value", JS_NewInt64(ctx, token));
    JS_SetPropertyStr(ctx, result, "interrupted", JS_NewBool(ctx, guest->interrupted));
    return native_json(ctx, result);
}
static JSValue callback_into_compiler(JSContext *ctx, JSValueConst self, int argc,
                                     JSValueConst *argv, int magic, JSValue *data) {
    (void)self; (void)magic;
    int64_t runtime_token = 0, callback_token = 0;
    JS_ToInt64(ctx, &runtime_token, data[0]); JS_ToInt64(ctx, &callback_token, data[1]);
    ProbeHandle *guest = lookup_handle(runtime_token);
    if (guest == NULL || guest->owner == NULL || argc > PROBE_MAX_ARGS)
        return JS_ThrowInternalError(ctx, "Invalid private callback");
    NativeCallback *callback = guest->callbacks;
    while (callback != NULL && callback->token != callback_token) callback = callback->next;
    if (callback == NULL) return JS_ThrowInternalError(ctx, "Released private callback");
    JSContext *trusted = guest->owner->context;
    JSValue args[PROBE_MAX_ARGS]; jlong tokens[PROBE_MAX_ARGS]; int initialized = 0;
    for (; initialized < argc; initialized++) {
        tokens[initialized] = hold_value(guest, JS_DupValue(ctx, argv[initialized]), 1);
        if (tokens[initialized] == 0) break;
        args[initialized] = JS_NewInt64(trusted, tokens[initialized]);
    }
    JSValue result = initialized == argc
        ? JS_Call(trusted, callback->callback, JS_UNDEFINED, argc, args)
        : JS_ThrowInternalError(trusted, "[native-resource] Callback handle limit exceeded");
    JSValue returned = JS_UNDEFINED;
    if (JS_IsException(result)) {
        JSValue error = JS_GetException(trusted);
        // 可信错误消息只在 compiler 中转换，guest 无法修改其原型或转换器。
        const char *message = JS_ToCString(trusted, error);
        returned = JS_ThrowTypeError(ctx, "%s", message != NULL ? message : "Trusted callback rejected");
        if (message != NULL) JS_FreeCString(trusted, message);
        JS_FreeValue(trusted, error);
    } else {
        int64_t token = 0; JS_ToInt64(trusted, &token, result);
        ProbeFunction *value = lookup_value(guest, token);
        if (value == NULL) returned = JS_ThrowTypeError(ctx, "Invalid callback return handle");
        else {
            returned = JS_DupValue(ctx, value->value);
            if (!value->persistent) drop_value(guest, token);
        }
    }
    JS_FreeValue(trusted, result);
    for (int i = 0; i < initialized; i++) { JS_FreeValue(trusted, args[i]); drop_value(guest, tokens[i]); }
    return returned;
}
static JSValue native_guest(JSContext *ctx, JSValueConst self, int argc,
                            JSValueConst *argv, int magic, JSValue *data) {
    (void)self; (void)magic;
    if (argc < 2) return JS_ThrowTypeError(ctx, "Invalid native operation");
    int64_t owner_token = 0; JS_ToInt64(ctx, &owner_token, data[0]);
    ProbeHandle *owner = lookup_handle(owner_token);
    if (owner == NULL || owner->context != ctx) return JS_ThrowTypeError(ctx, "Invalid compiler owner");
    const char *op = JS_ToCString(ctx, argv[0]);
    size_t json_length = 0; const char *json = JS_ToCStringLen(ctx, &json_length, argv[1]);
    JSValue args = JS_UNDEFINED, result = JS_UNDEFINED;
    ProbeHandle *guest = NULL;
    int64_t previous_deadline_ns = 0;
    int deadline_set = 0;
    if (op == NULL || json == NULL || json_length > NATIVE_IPC_BYTES) goto invalid;
    args = JS_ParseJSON(ctx, json, json_length, "<native-args>");
    if (JS_IsException(args) || JS_IsArray(ctx, args) != 1) goto invalid;
    if (!strcmp(op, "create")) {
        unsigned int count = 0;
        for (ProbeHandle *h = handles; h != NULL; h = h->next) if (h->owner == owner) count++;
        if (count >= 13) { result = JS_ThrowInternalError(ctx, "[native-resource] Guest runtime limit exceeded"); goto cleanup; }
        jlong token = Java_com_cloudgeek_spool_android_NativeIUIEngine_create(owner->env, NULL, 16 * 1024 * 1024, 512 * 1024);
        if ((*owner->env)->ExceptionCheck(owner->env)) { (*owner->env)->ExceptionClear(owner->env); goto invalid; }
        guest = lookup_handle(token);
        if (guest == NULL) goto invalid;
        guest->owner = owner; result = native_token(ctx, token); goto cleanup;
    }
    guest = lookup_handle(argument_integer(ctx, args, 0));
    if (guest == NULL || guest->owner != owner) goto invalid;
    if (!strcmp(op, "close")) { destroy_handle(owner->env, guest); guest = NULL; result = JS_NewString(ctx, "null"); goto cleanup; }
    if (!strcmp(op, "memory") || !strcmp(op, "stack")) {
        int64_t bytes = argument_integer(ctx, args, 1);
        if (bytes <= 0 || bytes > (!strcmp(op, "memory") ? 16 * 1024 * 1024 + 64 * 1024 : 512 * 1024)) goto invalid;
        if (!strcmp(op, "memory")) JS_SetMemoryLimit(guest->runtime, (size_t)bytes);
        else JS_SetMaxStackSize(guest->runtime, (size_t)bytes);
        result = JS_NewString(ctx, "null"); goto cleanup;
    }
    if (!strcmp(op, "deadline")) {
        int64_t millis = argument_integer(ctx, args, 1);
        guest->phase_deadline_ns = millis < 0 ? 0 : monotonic_now_ns() + millis * 1000000LL;
        result = JS_NewString(ctx, "null"); goto cleanup;
    }
    JS_UpdateStackTop(guest->runtime);
    // useValue 回调可重入可信 runtime；内层读取不得清除外层 guest 的截止时间。
    previous_deadline_ns = guest->deadline_ns;
    deadline_set = 1;
    guest->interrupted = 0;
    guest->deadline_ns = monotonic_now_ns() + 200000000LL;
    if (previous_deadline_ns != 0 && previous_deadline_ns < guest->deadline_ns) guest->deadline_ns = previous_deadline_ns;
    if (guest->phase_deadline_ns != 0 && guest->phase_deadline_ns < guest->deadline_ns) guest->deadline_ns = guest->phase_deadline_ns;
    if (!strcmp(op, "constant") || !strcmp(op, "string") || !strcmp(op, "number")) {
        JSValue input = JS_GetPropertyUint32(ctx, args, 1), value = JS_UNDEFINED;
        if (!strcmp(op, "number")) { double n = 0; JS_ToFloat64(ctx, &n, input); value = JS_NewFloat64(guest->context, n); }
        else {
            size_t length = 0; const char *text = JS_ToCStringLen(ctx, &length, input);
            if (text == NULL || length > PROBE_JSON_BYTES) { JS_FreeValue(ctx, input); if (text != NULL) JS_FreeCString(ctx, text); goto invalid; }
            if (!strcmp(op, "constant")) value = !strcmp(text, "true") ? JS_TRUE : !strcmp(text, "null") ? JS_NULL : JS_UNDEFINED;
            else value = JS_NewStringLen(guest->context, text, length);
            JS_FreeCString(ctx, text);
        }
        JS_FreeValue(ctx, input);
        jlong token = hold_value(guest, value, !strcmp(op, "constant"));
        result = token ? native_token(ctx, token) : JS_ThrowInternalError(ctx, "[native-resource] Value handle limit exceeded");
    } else if (!strcmp(op, "function")) {
        if (argc < 3 || !JS_IsFunction(ctx, argv[2])) goto invalid;
        NativeCallback *callback = calloc(1, sizeof(*callback));
        if (callback == NULL) goto invalid;
        callback->token = allocate_token(); callback->callback = JS_DupValue(ctx, argv[2]);
        callback->next = guest->callbacks; guest->callbacks = callback;
        JSValue callback_data[2] = { JS_NewInt64(guest->context, guest->token), JS_NewInt64(guest->context, callback->token) };
        JSValue fn = JS_NewCFunctionData(guest->context, callback_into_compiler, 0, 0, 2, callback_data);
        JS_FreeValue(guest->context, callback_data[0]); JS_FreeValue(guest->context, callback_data[1]);
        jlong token = hold_value(guest, fn, 0);
        result = token ? native_token(ctx, token) : JS_ThrowInternalError(ctx, "[native-resource] Value handle limit exceeded");
    } else if (!strcmp(op, "eval")) {
        JSValue source = JS_GetPropertyUint32(ctx, args, 1);
        size_t length = 0; const char *text = JS_ToCStringLen(ctx, &length, source);
        if (text == NULL || length > PROBE_JSON_BYTES) { JS_FreeValue(ctx, source); if (text != NULL) JS_FreeCString(ctx, text); goto invalid; }
        JSValue value = JS_Eval(guest->context, text, length, "<iui-guest>", JS_EVAL_TYPE_GLOBAL);
        JS_FreeCString(ctx, text); JS_FreeValue(ctx, source); result = native_result(ctx, guest, value);
    } else {
        ProbeFunction *value = lookup_value(guest, argument_integer(ctx, args, 1));
        if (value == NULL) goto invalid;
        if (!strcmp(op, "releaseValue")) { drop_value(guest, value->token); result = JS_NewString(ctx, "null"); }
        else if (!strcmp(op, "call")) {
            ProbeFunction *this_value = lookup_value(guest, argument_integer(ctx, args, 2));
            JSValue inputs = JS_GetPropertyUint32(ctx, args, 3);
            JSValue size = JS_GetPropertyStr(ctx, inputs, "length"); uint32_t count = 0;
            JS_ToUint32(ctx, &count, size); JS_FreeValue(ctx, size);
            JSValue positional[PROBE_MAX_ARGS]; unsigned int initialized = 0;
            if (this_value == NULL || count > PROBE_MAX_ARGS) { JS_FreeValue(ctx, inputs); goto invalid; }
            for (; initialized < count; initialized++) {
                ProbeFunction *arg = lookup_value(guest, argument_integer(ctx, inputs, initialized));
                if (arg == NULL) break;
                positional[initialized] = JS_DupValue(guest->context, arg->value);
            }
            JS_FreeValue(ctx, inputs);
            JSValue called = initialized == count ? JS_Call(guest->context, value->value, this_value->value, (int)count, positional) : JS_ThrowTypeError(guest->context, "Invalid argument handle");
            for (unsigned int i = 0; i < initialized; i++) JS_FreeValue(guest->context, positional[i]);
            result = native_result(ctx, guest, called);
        } else if (!strcmp(op, "prop")) {
            JSValue key_value = JS_GetPropertyUint32(ctx, args, 2); const char *key = JS_ToCString(ctx, key_value);
            if (key == NULL) { JS_FreeValue(ctx, key_value); goto invalid; }
            JSValue prop = JS_GetPropertyStr(guest->context, value->value, key);
            JS_FreeCString(ctx, key); JS_FreeValue(ctx, key_value);
            if (JS_IsException(prop)) { JSValue error = JS_GetException(guest->context); JS_FreeValue(guest->context, error); result = JS_ThrowInternalError(ctx, "Guest property access failed"); }
            else result = native_token(ctx, hold_value(guest, prop, 0));
        } else if (!strcmp(op, "typeof")) {
            const char *kind = JS_IsUndefined(value->value) ? "undefined" : JS_IsNull(value->value) ? "object" : JS_IsString(value->value) ? "string" : JS_IsNumber(value->value) ? "number" : JS_IsBool(value->value) ? "boolean" : JS_IsFunction(guest->context, value->value) ? "function" : "object";
            result = native_json(ctx, JS_NewString(ctx, kind));
        } else if (!strcmp(op, "getString")) {
            size_t length = 0; const char *text = JS_ToCStringLen(guest->context, &length, value->value);
            if (text == NULL || guest->interrupted || length > PROBE_JSON_BYTES) {
                if (text != NULL) JS_FreeCString(guest->context, text);
                result = JS_ThrowInternalError(ctx, "[native-resource] Guest string conversion exceeded limit");
            } else { result = native_json(ctx, JS_NewStringLen(ctx, text, length)); JS_FreeCString(guest->context, text); }
        } else if (!strcmp(op, "getNumber")) {
            double number = 0;
            if (JS_ToFloat64(guest->context, &number, value->value) < 0) result = JS_ThrowTypeError(ctx, "Invalid guest number");
            else result = native_json(ctx, JS_NewFloat64(ctx, number));
        } else if (!strcmp(op, "eq")) {
            ProbeFunction *right = lookup_value(guest, argument_integer(ctx, args, 2));
            if (right == NULL) goto invalid;
            result = native_json(ctx, JS_NewBool(ctx, JS_StrictEq(guest->context, value->value, right->value)));
        } else if (!strcmp(op, "promise")) {
            // enum 的底层可能无符号，不能用 >= 0 判断非 Promise 的 -1。
            JSPromiseStateEnum state = JS_PromiseState(guest->context, value->value);
            int promise = state == JS_PROMISE_PENDING || state == JS_PROMISE_FULFILLED || state == JS_PROMISE_REJECTED;
            result = native_json(ctx, JS_NewBool(ctx, promise));
        } else goto invalid;
    }
    goto cleanup;
invalid:
    result = JS_ThrowTypeError(ctx, "Invalid private native operation or handle");
cleanup:
    if (guest != NULL) {
        JSValue error = JS_GetException(guest->context); JS_FreeValue(guest->context, error);
        if (deadline_set) guest->deadline_ns = previous_deadline_ns;
    }
    if (op != NULL) JS_FreeCString(ctx, op);
    if (json != NULL) JS_FreeCString(ctx, json);
    JS_FreeValue(ctx, args);
    return result;
}
static JSValue native_emit(JSContext *ctx, JSValueConst self, int argc,
                           JSValueConst *argv, int magic, JSValue *data) {
    (void)self; (void)magic;
    int64_t token = 0; JS_ToInt64(ctx, &token, data[0]);
    ProbeHandle *owner = lookup_handle(token);
    if (owner == NULL || argc != 1) return JS_ThrowTypeError(ctx, "Invalid response sink");
    size_t length = 0; const char *json = JS_ToCStringLen(ctx, &length, argv[0]);
    if (json == NULL || length > NATIVE_IPC_BYTES) { if (json != NULL) JS_FreeCString(ctx, json); return JS_ThrowInternalError(ctx, "Response exceeds IPC limit"); }
    jstring text = new_string_limit(owner->env, json, length, NATIVE_IPC_BYTES);
    JS_FreeCString(ctx, json);
    if (text != NULL) { (*owner->env)->CallVoidMethod(owner->env, owner->sink, owner->emit, text); (*owner->env)->DeleteLocalRef(owner->env, text); }
    if ((*owner->env)->ExceptionCheck(owner->env)) return JS_ThrowInternalError(ctx, "Response sink failed");
    return JS_UNDEFINED;
}
JNIEXPORT jlong JNICALL
Java_com_cloudgeek_spool_android_NativeIUIEngine_initialize(
    JNIEnv *env, jclass type, jlong token, jstring source, jobject sink) {
    (void)type;
    ProbeHandle *owner = get_handle(env, token);
    if (owner == NULL || sink == NULL || owner->sink != NULL || !begin(env, owner, 5000)) return 0;
    owner->sink = (*env)->NewGlobalRef(env, sink);
    jclass sink_type = (*env)->GetObjectClass(env, sink);
    owner->emit = (*env)->GetMethodID(env, sink_type, "emit", "(Ljava/lang/String;)V");
    (*env)->DeleteLocalRef(env, sink_type);
    if (owner->emit == NULL) { end(owner); return 0; }
    size_t length = 0; char *input = copy_source(env, source, &length);
    if (input == NULL) { end(owner); return 0; }
    JSValue value = JS_Eval(owner->context, input, length, "<trusted-iui-runtime>", JS_EVAL_TYPE_GLOBAL);
    free(input);
    jlong result = 0;
    if (JS_IsException(value)) throw_js_exception(env, owner);
    else {
        JS_FreeValue(owner->context, value);
        JSValue global = JS_GetGlobalObject(owner->context);
        JSValue init = JS_GetPropertyStr(owner->context, global, "__spoolIUIInitialize");
        JSAtom name = JS_NewAtom(owner->context, "__spoolIUIInitialize");
        JS_DeleteProperty(owner->context, global, name, 0); JS_FreeAtom(owner->context, name);
        JS_FreeValue(owner->context, global);
        JSValue data[1] = { JS_NewInt64(owner->context, token) };
        JSValue args[2] = {
            JS_NewCFunctionData(owner->context, native_guest, 2, 0, 1, data),
            JS_NewCFunctionData(owner->context, native_emit, 1, 0, 1, data)
        };
        JS_FreeValue(owner->context, data[0]);
        JSValue dispatch = JS_Call(owner->context, init, JS_UNDEFINED, 2, args);
        JS_FreeValue(owner->context, init); JS_FreeValue(owner->context, args[0]); JS_FreeValue(owner->context, args[1]);
        if (JS_IsException(dispatch)) throw_js_exception(env, owner);
        else if (!JS_IsFunction(owner->context, dispatch)) { JS_FreeValue(owner->context, dispatch); fail(env, "Trusted initializer did not return a dispatcher"); }
        else result = hold_value(owner, dispatch, 0);
    }
    end(owner); return result;
}
