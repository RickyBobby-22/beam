#!/bin/sh
# Downloads pinned, hash-checked xterm.js + FitAddon (MIT license) into hub/shell-static/vendor/.
set -e
cd "$(dirname "$0")"
mkdir -p shell-static/vendor

fetch() {
  url="$1"; out="$2"; sha="$3"
  curl -fsSL "$url" -o "$out"
  echo "$sha  $out" | sha256sum -c - >/dev/null
}

fetch https://cdn.jsdelivr.net/npm/@xterm/xterm@5.5.0/lib/xterm.js \
      shell-static/vendor/xterm.js \
      1f991ac3b4b283ebf96e60ae23a00a52765dd3a2e46fa6fdda9f1aab032f7495

fetch https://cdn.jsdelivr.net/npm/@xterm/xterm@5.5.0/css/xterm.css \
      shell-static/vendor/xterm.css \
      ba8e6985669488981ccf40c0cefe3aba80722cb6c92de7ad628b0bd717faf2b6

fetch https://cdn.jsdelivr.net/npm/@xterm/addon-fit@0.10.0/lib/addon-fit.js \
      shell-static/vendor/addon-fit.js \
      bdaefa370b1bfc42ee88d46fe6072400902a4d4b2d45cd93438dda9b23c97089

echo "shell-static/vendor ready"
