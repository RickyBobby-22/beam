#!/bin/sh
# Cross-compiles beam-engine.exe (Windows x64) from Linux using MinGW-w64.
set -e
cd "$(dirname "$0")"

DEPS="${BEAM_ENGINE_DEPS:?set BEAM_ENGINE_DEPS to directory containing nv-codec-headers, libdatachannel, build-ldc-win64, mbedtls-win64-install, opus-win64-install}"
MBED_LIB="${MBEDTLS_LIB_DIR:-$DEPS/mbedtls-win64-install/lib}"
OPUS_INC="${OPUS_INC_DIR:-$DEPS/opus-win64-install/include}"
OPUS_LIB="${OPUS_LIB_DIR:-$DEPS/opus-win64-install/lib}"

cmake -S . -B build-win64 -G Ninja \
  -DCMAKE_TOOLCHAIN_FILE=cmake/mingw-w64-x86_64.cmake \
  -DCMAKE_BUILD_TYPE=Release \
  -DNV_CODEC_HEADERS_DIR="$DEPS/nv-codec-headers/include" \
  -DLIBDATACHANNEL_SRC_DIR="$DEPS/libdatachannel" \
  -DLIBDATACHANNEL_BUILD_DIR="$DEPS/build-ldc-win64" \
  -DMBEDTLS_LIB_DIR="$MBED_LIB" \
  -DOPUS_INC_DIR="$OPUS_INC" \
  -DOPUS_LIB_DIR="$OPUS_LIB"

cmake --build build-win64 -j$(nproc)
ls -lh build-win64/beam-engine.exe
