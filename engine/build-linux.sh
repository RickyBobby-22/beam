#!/bin/sh
# Builds experimental Linux X11 beam-engine binary.
# Requires: libx11-dev libxext-dev libxtst-dev libavcodec-dev libavutil-dev libswscale-dev libssl-dev
set -e
cd "$(dirname "$0")"

DEPS="${BEAM_ENGINE_DEPS:?set BEAM_ENGINE_DEPS to directory containing libdatachannel and build-ldc-linux}"

cmake -S . -B build-linux -G Ninja \
  -DCMAKE_BUILD_TYPE=Release \
  -DLIBDATACHANNEL_SRC_DIR="$DEPS/libdatachannel" \
  -DLIBDATACHANNEL_BUILD_DIR="$DEPS/build-ldc-linux"

cmake --build build-linux -j$(nproc)
ls -lh build-linux/beam-engine
