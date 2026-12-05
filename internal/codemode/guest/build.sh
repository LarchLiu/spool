#!/bin/sh
set -eu

# Run from the repo root: sh tools/run.sh codemode-guest sh internal/codemode/guest/build.sh
: "${SPOOL_RUN_ROOT:?run through tools/run.sh}"
here=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
mkdir "$SPOOL_RUN_ROOT/quickjs-source" "$SPOOL_RUN_ROOT/wasi-sdk" "$SPOOL_RUN_ROOT/guest-build"
source_dir=$SPOOL_RUN_ROOT/quickjs-source
sdk_dir=$SPOOL_RUN_ROOT/wasi-sdk
out=$SPOOL_RUN_ROOT/guest-build

# Pinned upstream sources and toolchain. Only the resulting stripped reactor
# and license notices are checked in; Go builds need neither SDK nor upstream C.
quickjs_version=2026-06-04
quickjs_hash=b376e839b322978313d929fd20663b11ba58b75df5a46c126dd19ea2fa70ad2a
archive=quickjs-$quickjs_version.tar.xz
curl -fsSL --retry 2 "https://bellard.org/quickjs/$archive" -o "$source_dir/$archive"
printf '%s  %s\n' "$quickjs_hash" "$source_dir/$archive" | shasum -a 256 -c -
tar -xJf "$source_dir/$archive" -C "$source_dir"
src=$source_dir/quickjs-$quickjs_version
# WASI preview1 has no pthreads, malloc_usable_size, or setjmp. The latter
# header is unused by dtoa. Keep QuickJS's normal stack checks enabled.
patch -s -d "$src" -p0 <<'PATCH'
--- quickjs.c
+++ quickjs.c
@@ -68,7 +68,7 @@

 /* define to include Atomics.* operations which depend on the OS
    threads */
-#if !defined(__EMSCRIPTEN__)
+#if !defined(__EMSCRIPTEN__) && !defined(__wasi__)
 #define CONFIG_ATOMICS
 #endif

@@ -2140,7 +2140,7 @@
     return malloc_size(ptr);
 #elif defined(_WIN32)
     return _msize((void *)ptr);
-#elif defined(__EMSCRIPTEN__)
+#elif defined(__EMSCRIPTEN__) || defined(__wasi__)
     return 0;
 #elif defined(__linux__) || defined(__GLIBC__)
     return malloc_usable_size((void *)ptr);
--- dtoa.c
+++ dtoa.c
@@ -30,7 +30,6 @@
 #include <ctype.h>
 #include <sys/time.h>
 #include <math.h>
-#include <setjmp.h>

 #include "cutils.h"
 #include "dtoa.h"
PATCH

if [ -z "${WASI_SDK_PATH:-}" ]; then
    case "$(uname -s)-$(uname -m)" in
        Darwin-arm64) platform=arm64-macos; sdk_hash=e11552913e3f99e834d7fe7da1bd081abaf764759ed76b6097a34c63fc83665e ;;
        *) printf '%s\n' 'Set WASI_SDK_PATH to an installation of wasi-sdk 29.0.' >&2; exit 1 ;;
    esac
    sdk=wasi-sdk-29.0-$platform
    curl -fsSL --retry 2 "https://github.com/WebAssembly/wasi-sdk/releases/download/wasi-sdk-29/$sdk.tar.gz" -o "$sdk_dir/$sdk.tar.gz"
    printf '%s  %s\n' "$sdk_hash" "$sdk_dir/$sdk.tar.gz" | shasum -a 256 -c -
    tar -xzf "$sdk_dir/$sdk.tar.gz" -C "$sdk_dir"
    WASI_SDK_PATH=$sdk_dir/$sdk
fi

cd "$out"
"$WASI_SDK_PATH/bin/clang" --sysroot="$WASI_SDK_PATH/share/wasi-sysroot" \
    --target=wasm32-wasi -mexec-model=reactor -O2 -flto -DNDEBUG -D_GNU_SOURCE \
    -DCONFIG_VERSION=\""$quickjs_version"\" -I "$src" \
    -Wl,--strip-all,--stack-first,-z,stack-size=524288,--max-memory=33554432 \
    -Wl,--export=codemode_buffer,--export=codemode_start,--export=codemode_resume \
    "$here/guest.c" "$src/quickjs.c" "$src/dtoa.c" "$src/libregexp.c" \
    "$src/libunicode.c" "$src/cutils.c" -o "$out/quickjs.wasm"
cp "$out/quickjs.wasm" "$here/quickjs.wasm"
cp "$src/LICENSE" "$here/LICENSE.quickjs"
