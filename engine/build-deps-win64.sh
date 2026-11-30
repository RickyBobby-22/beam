#!/usr/bin/env bash
# Cross-compiles pinned static dependencies (MbedTLS, Opus, libdatachannel) for Windows x64 via MinGW-w64.
# Usage: BEAM_ENGINE_DEPS=/path/to/deps ./engine/build-deps-win64.sh
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
TOOLCHAIN="$SCRIPT_DIR/cmake/mingw-w64-x86_64.cmake"
DEPS="${BEAM_ENGINE_DEPS:-$(pwd)/beam-engine-deps}"
NPROC="$(nproc)"

if [ ! -d "$DEPS/mbedtls" ] || [ ! -d "$DEPS/opus" ] || [ ! -d "$DEPS/libdatachannel" ] || [ ! -d "$DEPS/nv-codec-headers" ]; then
  BEAM_ENGINE_DEPS="$DEPS" "$SCRIPT_DIR/fetch-deps.sh"
fi

if [ ! -f "$DEPS/mbedtls-win64-install/lib/libmbedtls.a" ]; then
  echo "[mbedtls] configuring DTLS-SRTP and building..."
  sed -i 's|^//#define MBEDTLS_SSL_DTLS_SRTP|#define MBEDTLS_SSL_DTLS_SRTP|' "$DEPS/mbedtls/include/mbedtls/mbedtls_config.h"
  cmake -S "$DEPS/mbedtls" -B "$DEPS/build-mbedtls-win64" -G Ninja \
    -DCMAKE_TOOLCHAIN_FILE="$TOOLCHAIN" \
    -DCMAKE_BUILD_TYPE=Release \
    -DMBEDTLS_FATAL_WARNINGS=OFF \
    -DENABLE_TESTING=OFF \
    -DENABLE_PROGRAMS=OFF \
    -DCMAKE_INSTALL_PREFIX="$DEPS/mbedtls-win64-install"
  cmake --build "$DEPS/build-mbedtls-win64" -j"$NPROC"
  cmake --install "$DEPS/build-mbedtls-win64"
fi

if [ ! -f "$DEPS/opus-win64-install/lib/libopus.a" ]; then
  echo "[opus] building..."
  cmake -S "$DEPS/opus" -B "$DEPS/build-opus-win64" -G Ninja \
    -DCMAKE_TOOLCHAIN_FILE="$TOOLCHAIN" \
    -DCMAKE_BUILD_TYPE=Release \
    -DBUILD_SHARED_LIBS=OFF \
    -DOPUS_BUILD_PROGRAMS=OFF \
    -DOPUS_BUILD_TESTING=OFF \
    -DCMAKE_INSTALL_PREFIX="$DEPS/opus-win64-install"
  cmake --build "$DEPS/build-opus-win64" -j"$NPROC"
  cmake --install "$DEPS/build-opus-win64"
fi

if [ ! -f "$DEPS/build-ldc-win64/libdatachannel.a" ]; then
  echo "[libdatachannel] building..."
  cmake -S "$DEPS/libdatachannel" -B "$DEPS/build-ldc-win64" -G Ninja \
    -DCMAKE_TOOLCHAIN_FILE="$TOOLCHAIN" \
    -DCMAKE_BUILD_TYPE=Release \
    -DCMAKE_POLICY_VERSION_MINIMUM=3.5 \
    -DBUILD_SHARED_LIBS=OFF \
    -DBUILD_SHARED_DEPS_LIBS=OFF \
    -DNO_EXAMPLES=ON \
    -DNO_TESTS=ON \
    -DUSE_MBEDTLS=ON \
    -DSCTP_USE_MBEDTLS_SHA1=OFF \
    -DCMAKE_FIND_ROOT_PATH="/usr/x86_64-w64-mingw32;$DEPS/mbedtls-win64-install" \
    -DCMAKE_PREFIX_PATH="$DEPS/mbedtls-win64-install" \
    -DMbedTLS_INCLUDE_DIR="$DEPS/mbedtls-win64-install/include" \
    -DMbedTLS_LIBRARY="$DEPS/mbedtls-win64-install/lib/libmbedtls.a" \
    -DMbedCrypto_LIBRARY="$DEPS/mbedtls-win64-install/lib/libmbedcrypto.a" \
    -DMbedX509_LIBRARY="$DEPS/mbedtls-win64-install/lib/libmbedx509.a"
  cmake --build "$DEPS/build-ldc-win64" -j"$NPROC"
fi

echo "All win64 engine dependencies ready in $DEPS"
