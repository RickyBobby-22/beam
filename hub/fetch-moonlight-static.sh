#!/bin/sh
# Puts Moonlight Web's static files (pinned release, hash-checked) in hub/moonlight-static/, with Beam's bridge added
# to stream.html. Beam serves these itself, so PCs never serve HTML on Beam's origin (docs/v2-design.md, rule 3).
set -e
cd "$(dirname "$0")"
URL=https://github.com/MrCreativ3001/moonlight-web-stream/releases/download/v3.0.1/moonlight-web-x86_64-pc-windows-gnu.zip
SHA=7680f8ebb547f6bf1ba7e2056794bdd10d849685d954167fecdec79f2f240b1f
tmp=$(mktemp -d)
curl -fsSL -o "$tmp/mw.zip" "$URL"
echo "$SHA  $tmp/mw.zip" | sha256sum -c - >/dev/null
rm -rf moonlight-static && mkdir moonlight-static
python3 -c "
import zipfile,sys
z=zipfile.ZipFile(sys.argv[1])
for n in z.namelist():
    if n.startswith('package/static/') and not n.endswith('/'):
        data=z.read(n); out='moonlight-static/'+n[len('package/static/'):]
        import os; os.makedirs(os.path.dirname(out) or '.', exist_ok=True); open(out,'wb').write(data)
" "$tmp/mw.zip"
sed -i 's#<head>#<head><script src="beam/bridge.js"></script>#' moonlight-static/stream.html
rm -rf "$tmp"
echo "moonlight-static ready ($(ls moonlight-static | wc -l) files)"
