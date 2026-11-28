#!/usr/bin/env bash
# Fetches pinned source dependencies for building beam-engine (Windows & Linux).
# Usage: BEAM_ENGINE_DEPS=/path/to/deps ./engine/fetch-deps.sh
set -euo pipefail

DEPS="${BEAM_ENGINE_DEPS:-$(pwd)/beam-engine-deps}"
mkdir -p "$DEPS"

clone_tag() {
  local name="$1" url="$2" tag="$3"
  if [ -d "$DEPS/$name" ]; then
    echo "[$name] already present in $DEPS/$name"
    return
  fi
  echo "[$name] cloning $tag..."
  git clone --depth 1 --branch "$tag" --recurse-submodules --shallow-submodules "$url" "$DEPS/$name"
}

clone_tag nv-codec-headers https://github.com/FFmpeg/nv-codec-headers.git n12.2.72.0
clone_tag libdatachannel   https://github.com/paullouisageneau/libdatachannel.git v0.22.6
clone_tag mbedtls          https://github.com/Mbed-TLS/mbedtls.git v3.6.2
clone_tag opus             https://github.com/xiph/opus.git v1.5.2

cat <<EOF

Dependencies fetched into: $DEPS

Next steps:
  1. For Windows x64 cross-compile (MinGW-w64 + Ninja + CMake):
     - Build MbedTLS 3.6.2 for win64 with MBEDTLS_SSL_DTLS_SRTP enabled -> $DEPS/mbedtls-win64-install
     - Build Opus 1.5.2 for win64 -> $DEPS/opus-win64-install
     - Build libdatachannel v0.22.6 for win64 against MbedTLS -> $DEPS/build-ldc-win64
     - Run: BEAM_ENGINE_DEPS="$DEPS" ./engine/build-win64.sh

  2. For experimental Linux X11 build:
     - Build libdatachannel v0.22.6 for Linux -> $DEPS/build-ldc-linux
     - Run: BEAM_ENGINE_DEPS="$DEPS" ./engine/build-linux.sh
EOF
