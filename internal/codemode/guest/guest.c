#include <stddef.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

#include "quickjs.h"

#define MAX_CALLS 16
#define MAX_NAME 128
// 与宿主的 MaxCallBytes 和最终结果预算保持一致。
#define MAX_MESSAGE (256 * 1024)
#define MAX_RESULT (512 * 1024)
#define HEAP_LIMIT (16 * 1024 * 1024)
#define STACK_LIMIT (256 * 1024)

// The host owns one instance per execution. Closing it frees all guest memory.
static JSRuntime *runtime;
static JSContext *context;
static JSValue execution;
static uint8_t buffer[MAX_RESULT];

// WASI libc does not expose malloc_usable_size. Store each allocation's size
// so QuickJS can enforce its heap limit and account for reallocations.
union allocation {
    max_align_t alignment;
    size_t size;
};

static size_t allocation_size(const void *ptr) {
    return ptr ? ((const union allocation *)ptr - 1)->size : 0;
}

static void *resize(JSMallocState *state, void *ptr, size_t size) {
    union allocation *old = ptr ? (union allocation *)ptr - 1 : NULL;
    size_t used = state->malloc_size;
    if (old) {
        used -= old->size + sizeof *old;
    }
    if (!size) {
        state->malloc_size = used;
        state->malloc_count -= old != NULL;
        free(old);
        return NULL;
    }
    if (used > state->malloc_limit || state->malloc_limit - used < sizeof *old ||
            size > state->malloc_limit - used - sizeof *old) {
        return NULL;
    }
    int fresh = old == NULL;
    union allocation *block = realloc(old, sizeof *block + size);
    if (!block) {
        return NULL;
    }
    block->size = size;
    state->malloc_size = used + sizeof *block + size;
    state->malloc_count += fresh;
    return block + 1;
}

static void *allocate(JSMallocState *state, size_t size) {
    return resize(state, NULL, size);
}

static void release(JSMallocState *state, void *ptr) {
    resize(state, ptr, 0);
}

static const JSMallocFunctions allocator = { allocate, release, resize, allocation_size };

struct request {
    const char *name;
    const char *args;
    uint32_t name_len;
    uint32_t args_len;
    JSValue resolve[2]; // success and rejection handlers
};

static struct request requests[MAX_CALLS];
static unsigned head, tail, attempted;

// Every step returns (status << 32) | buffer length. A call frame starts with
// a little-endian uint32 name length, followed by name bytes and JSON args.
enum status { DONE = 1, FAILED, CALL, UNSETTLED, CALL_LIMIT, RESULT_LIMIT };

static uint64_t pack(enum status status, size_t length) {
    return ((uint64_t)status << 32) | length;
}

uint32_t codemode_buffer(void) {
    return (uintptr_t)buffer;
}

static uint64_t message(const char *str) {
    size_t len = strlen(str);
    memcpy(buffer, str, len);
    return pack(FAILED, len);
}

static uint64_t failure(JSValue value) {
    size_t len;
    const char *str = JS_ToCStringLen(context, &len, value);
    JS_FreeValue(context, value);
    if (!str) {
        return message("could not describe JavaScript error");
    }
    if (len > 1024) {
        len = 1024;
    }
    memcpy(buffer, str, len);
    JS_FreeCString(context, str);
    return pack(FAILED, len);
}

static JSValue enqueue(JSContext *ctx, JSValueConst self, int argc, JSValueConst *argv) {
    if (attempted >= MAX_CALLS) {
        attempted = MAX_CALLS + 1;
        return JS_ThrowRangeError(ctx, "api.call limit exceeded");
    }
    attempted++;
    if (argc < 1 || !JS_IsString(argv[0])) {
        return JS_ThrowTypeError(ctx, "api.call name must be a string");
    }
    size_t name_len, args_len;
    const char *name = JS_ToCStringLen(ctx, &name_len, argv[0]);
    if (!name) {
        return JS_EXCEPTION;
    }
    if (!name_len || name_len > MAX_NAME || memchr(name, 0, name_len)) {
        JS_FreeCString(ctx, name);
        return JS_ThrowRangeError(ctx, "invalid api.call name");
    }

    JSValue json = argc < 2 || JS_IsUndefined(argv[1])
        ? JS_NewString(ctx, "{}")
        : JS_JSONStringify(ctx, argv[1], JS_UNDEFINED, JS_UNDEFINED);
    const char *args = NULL;
    if (JS_IsString(json)) {
        args = JS_ToCStringLen(ctx, &args_len, json);
    } else if (!JS_IsException(json)) {
        JS_ThrowTypeError(ctx, "api.call arguments must be JSON-serializable");
    }
    JS_FreeValue(ctx, json);
    if (!args) {
        JS_FreeCString(ctx, name);
        return JS_EXCEPTION;
    }
    if (args_len > MAX_MESSAGE) {
        JS_FreeCString(ctx, name);
        JS_FreeCString(ctx, args);
        return JS_ThrowRangeError(ctx, "api.call arguments exceed 256 KiB");
    }

    // Stringification can call enqueue recursively through user-defined toJSON,
    // so only take the queue slot once this request is ready.
    struct request *request = &requests[tail];
    JSValue promise = JS_NewPromiseCapability(ctx, request->resolve);
    if (JS_IsException(promise)) {
        JS_FreeCString(ctx, name);
        JS_FreeCString(ctx, args);
        return promise;
    }
    request->name = name;
    request->args = args;
    request->name_len = name_len;
    request->args_len = args_len;
    tail++;
    return promise;
}

static uint64_t finish(void) {
    JSValue value = JS_PromiseResult(context, execution);
    if (JS_IsUndefined(value)) {
        memcpy(buffer, "null", 4);
        return pack(DONE, 4);
    }
    JSValue json = JS_JSONStringify(context, value, JS_UNDEFINED, JS_UNDEFINED);
    JS_FreeValue(context, value);
    if (attempted > MAX_CALLS) {
        return pack(CALL_LIMIT, 0);
    }
    if (JS_IsException(json)) {
        return failure(JS_GetException(context));
    }
    if (!JS_IsString(json)) {
        JS_FreeValue(context, json);
        return message("result must be JSON-serializable");
    }
    size_t len;
    const char *str = JS_ToCStringLen(context, &len, json);
    JS_FreeValue(context, json);
    if (!str) {
        return failure(JS_GetException(context));
    }
    if (len > sizeof buffer) {
        JS_FreeCString(context, str);
        return pack(RESULT_LIMIT, 0);
    }
    memcpy(buffer, str, len);
    JS_FreeCString(context, str);
    return pack(DONE, len);
}

static uint64_t advance(void) {
    for (;;) {
        if (attempted > MAX_CALLS) {
            return pack(CALL_LIMIT, 0);
        }
        switch (JS_PromiseState(context, execution)) {
            case JS_PROMISE_FULFILLED:
                return finish();
            case JS_PROMISE_REJECTED:
                return failure(JS_PromiseResult(context, execution));
            case JS_PROMISE_PENDING:
                break;
            default:
                return message("expected a JavaScript promise");
        }
        // Give guest microtasks a chance to finish the script before dispatching
        // queued requests. Requests left queued at completion are discarded.
        JSContext *job_context;
        int ran = JS_ExecutePendingJob(runtime, &job_context);
        if (ran < 0) {
            return failure(JS_GetException(job_context));
        }
        if (ran > 0) {
            continue;
        }
        if (head == tail) {
            return pack(UNSETTLED, 0);
        }
        struct request *request = &requests[head];
        memcpy(buffer, &request->name_len, 4);
        memcpy(buffer + 4, request->name, request->name_len);
        memcpy(buffer + 4 + request->name_len, request->args, request->args_len);
        return pack(CALL, 4 + request->name_len + request->args_len);
    }
}

uint64_t codemode_start(uint32_t length) {
    if (length > sizeof buffer) {
        return message("invalid source length");
    }
    runtime = JS_NewRuntime2(&allocator, NULL);
    if (!runtime) {
        return message("could not initialize QuickJS runtime");
    }
    JS_SetMemoryLimit(runtime, HEAP_LIMIT);
    JS_SetMaxStackSize(runtime, STACK_LIMIT);
    // Use core builtins only. No quickjs-libc, module loader or OS bindings.
    context = JS_NewContext(runtime);
    if (!context) {
        return message("could not initialize QuickJS context");
    }

    // Build an async function from a source string, rather than interpolating
    // untrusted source into the bridge's own JavaScript.
    const char constructor_src[] = "(async function () {}).constructor";
    JSValue constructor = JS_Eval(context, constructor_src, sizeof constructor_src - 1,
                                  "<codemode>", JS_EVAL_TYPE_GLOBAL);
    if (JS_IsException(constructor)) {
        return failure(JS_GetException(context));
    }
    JSValue params[] = { JS_NewString(context, "api"),
                         JS_NewStringLen(context, (const char *)buffer, length) };
    if (JS_IsException(params[0]) || JS_IsException(params[1])) {
        return failure(JS_GetException(context));
    }
    JSValue script = JS_CallConstructor(context, constructor, 2, params);
    JS_FreeValue(context, constructor);
    JS_FreeValue(context, params[0]);
    JS_FreeValue(context, params[1]);
    if (JS_IsException(script)) {
        return failure(JS_GetException(context));
    }

    JSValue api = JS_NewObject(context);
    if (JS_IsException(api) ||
        JS_DefinePropertyValueStr(context, api, "call",
            JS_NewCFunction(context, enqueue, "call", 2), JS_PROP_ENUMERABLE) < 0 ||
        JS_PreventExtensions(context, api) < 0) {
        return failure(JS_GetException(context));
    }
    execution = JS_Call(context, script, JS_UNDEFINED, 1, &api);
    JS_FreeValue(context, script);
    JS_FreeValue(context, api);
    if (JS_IsException(execution)) {
        return failure(JS_GetException(context));
    }
    return advance();
}

uint64_t codemode_resume(uint32_t length, uint32_t rejected) {
    if (head == tail || length > MAX_MESSAGE || rejected > 1) {
        return message("invalid callback response");
    }
    struct request *request = &requests[head++];
    JS_FreeCString(context, request->name);
    JS_FreeCString(context, request->args);
    JSValue value;
    if (rejected) {
        value = JS_NewError(context);
        JSValue text = JS_NewStringLen(context, (const char *)buffer, length);
        if (JS_IsException(value) || JS_IsException(text) ||
            JS_DefinePropertyValueStr(context, value, "message", text,
                JS_PROP_CONFIGURABLE | JS_PROP_WRITABLE) < 0) {
            return failure(JS_GetException(context));
        }
    } else {
        // QuickJS's parser expects a NUL byte just past the explicit length.
        buffer[length] = 0;
        value = JS_ParseJSON(context, (const char *)buffer, length, "<api.call response>");
        if (JS_IsException(value)) {
            return failure(JS_GetException(context));
        }
    }
    JSValue settled = JS_Call(context, request->resolve[rejected], JS_UNDEFINED, 1, &value);
    JS_FreeValue(context, value);
    JS_FreeValue(context, request->resolve[0]);
    JS_FreeValue(context, request->resolve[1]);
    if (JS_IsException(settled)) {
        return failure(JS_GetException(context));
    }
    JS_FreeValue(context, settled);
    return advance();
}
