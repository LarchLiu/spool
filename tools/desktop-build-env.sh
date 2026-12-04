#!/bin/sh
set -eu

target=$1
shift
case "$target" in
  native) [ "$(uname -s)" = Darwin ] || exec "$@" ;;
  darwin/*) ;;
  *) exec "$@" ;;
esac

export CGO_ENABLED="${CGO_ENABLED:-1}"
if [ "$CGO_ENABLED" = 1 ]; then
  # MyGo transfers this config into Info.plist, but not into the Go build.
  if [ -z "${MACOSX_DEPLOYMENT_TARGET:-}" ]; then
    MACOSX_DEPLOYMENT_TARGET=$(bun -e '
      const minimum = require("./mygo.json").macos?.minimumSystemVersion;
      if (!/^\d+\.\d+(\.\d+)?$/.test(minimum)) throw new Error("Missing or invalid macOS minimumSystemVersion");
      console.log(minimum);
    ')
  fi
  export MACOSX_DEPLOYMENT_TARGET
  # Put the version in Go's cgo cache key without replacing caller flags.
  CGO_CFLAGS=$(go env CGO_CFLAGS)
  CGO_LDFLAGS=$(go env CGO_LDFLAGS)
  case "$CGO_CFLAGS" in
    *-mmacosx-version-min=*|*-mmacos-version-min=*) ;;
    *) CGO_CFLAGS="$CGO_CFLAGS -mmacosx-version-min=$MACOSX_DEPLOYMENT_TARGET" ;;
  esac
  case "$CGO_LDFLAGS" in
    *-mmacosx-version-min=*|*-mmacos-version-min=*) ;;
    *) CGO_LDFLAGS="$CGO_LDFLAGS -mmacosx-version-min=$MACOSX_DEPLOYMENT_TARGET" ;;
  esac
  export CGO_CFLAGS CGO_LDFLAGS
fi
exec "$@"
