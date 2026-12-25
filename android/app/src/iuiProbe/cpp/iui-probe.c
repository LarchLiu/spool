#define _POSIX_C_SOURCE 200809L
#include <jni.h>
#include <quickjs.h>
#include <stdint.h>
#include <stdlib.h>
#include <time.h>

#define PROBE_JSON_BYTES (256u * 1024u)
#define PROBE_MAX_ARGS 64
#define PROBE_MAX_FUNCTIONS 1024

typedef struct ProbeFunction {
    jlong token;
    JSValue value;
    struct ProbeFunction *next;
} ProbeFunction;

typedef struct ProbeHandle {
    jlong token;
    JSRuntime *runtime;
    JSContext *context;
    int64_t deadline_ns;
    int interrupted;
    unsigned int function_count;
    ProbeFunction *functions;
    struct ProbeHandle *next;
} ProbeHandle;

// 验证服务在同一线程持有这些对象。使用 token 而非裸指针，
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

static jstring new_string(JNIEnv *env, const char *utf8, size_t length) {
    if (length > PROBE_JSON_BYTES) {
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
Java_com_cloudgeek_spool_android_NativeIUIProbeEngine_create(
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
Java_com_cloudgeek_spool_android_NativeIUIProbeEngine_evaluate(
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
Java_com_cloudgeek_spool_android_NativeIUIProbeEngine_retain(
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
Java_com_cloudgeek_spool_android_NativeIUIProbeEngine_call(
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
    if (length > PROBE_JSON_BYTES) {
        free(input);
        fail(env, "QuickJS JSON arguments exceed 256 KiB of UTF-8");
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
Java_com_cloudgeek_spool_android_NativeIUIProbeEngine_release(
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

JNIEXPORT void JNICALL
Java_com_cloudgeek_spool_android_NativeIUIProbeEngine_close(
    JNIEnv *env, jclass type, jlong token) {
    (void)type;
    if (token == 0) return;
    for (ProbeHandle **at = &handles; *at != NULL; at = &(*at)->next) {
        ProbeHandle *handle = *at;
        if (handle->token != token) continue;
        *at = handle->next;
        while (handle->functions != NULL) {
            ProbeFunction *item = handle->functions;
            handle->functions = item->next;
            JS_FreeValue(handle->context, item->value);
            free(item);
        }
        JS_FreeContext(handle->context);
        JS_FreeRuntime(handle->runtime);
        free(handle);
        return;
    }
    fail(env, "QuickJS handle is invalid or closed");
}
