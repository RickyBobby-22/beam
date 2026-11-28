#!/bin/sh
# Cross-compiles beam-ps5-bridge.exe for Windows x64 against cross-compiled libchiaki.
set -e
cd "$(dirname "$0")"
CHIAKI_SRC="${CHIAKI_SRC:?set CHIAKI_SRC to a chiaki-ng checkout (see README)}"
CHIAKI_BUILD="${CHIAKI_BUILD:-$CHIAKI_SRC/build-win64}"
DEPS_WIN64="${DEPS_WIN64:-$CHIAKI_SRC/deps-win64}"
GO_BIN="${GO_BIN:-$(command -v go || echo "$HOME/.local/go/bin/go")}"

if [ ! -f "$CHIAKI_BUILD/lib/libchiaki.a" ]; then
    echo "Missing $CHIAKI_BUILD/lib/libchiaki.a - build chiaki-lib for win64 first." >&2
    exit 1
fi

# Collect all static archives produced by chiaki-ng's win64 build.
LIBS=""
for a in \
    "$CHIAKI_BUILD/lib/libchiaki.a" \
    "$CHIAKI_BUILD/third-party/libjerasure.a" \
    "$CHIAKI_BUILD/third-party/libgf_complete.a" \
    "$CHIAKI_BUILD/third-party/nanopb/libprotobuf-nanopb.a" \
    "$CHIAKI_BUILD/third-party/curl/lib/libcurl.a" \
    "$CHIAKI_BUILD/_deps/mbedtls-build/library/libmbedtls.a" \
    "$CHIAKI_BUILD/_deps/mbedtls-build/library/libmbedx509.a" \
    "$CHIAKI_BUILD/_deps/mbedtls-build/library/libmbedcrypto.a" \
    "$CHIAKI_BUILD/_deps/json-c-build/libjson-c.a" \
    "$CHIAKI_BUILD/_deps/miniupnpc-build/libminiupnpc.a" \
    "$DEPS_WIN64/lib/libevent.a"
do
    [ -f "$a" ] && LIBS="$LIBS $a"
done

export GOOS=windows
export GOARCH=amd64
export CGO_ENABLED=1
export CC=x86_64-w64-mingw32-gcc-posix
export CGO_CFLAGS="-I$CHIAKI_SRC/lib/include -I$CHIAKI_BUILD/lib/include -I$CHIAKI_BUILD/_deps/mbedtls-src/include -DCHIAKI_LIB_ENABLE_MBEDTLS"
export CGO_LDFLAGS="-Wl,--start-group $LIBS -Wl,--end-group -Wl,-Bstatic -lpthread -Wl,-Bdynamic -lws2_32 -lwsock32 -lbcrypt -liphlpapi -lcrypt32 -lsecur32 -lwinmm -static-libgcc"

"$GO_BIN" mod tidy
"$GO_BIN" build -trimpath -ldflags "-s -w" -o ../hub/files/beam-ps5-bridge.exe .
ls -lh ../hub/files/beam-ps5-bridge.exe
