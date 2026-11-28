#!/bin/sh
# Builds dist/: the Beam UI that beam-hub serves.
set -e
cd "$(dirname "$0")"
rm -rf dist && mkdir dist
python3 -c "
s=open('index.src.html').read(); i=open('icons.svg.txt').read()
open('dist/index.html','w').write(s.replace('<!--ICONS-->', i))"
cp beam.js beam.css bridge.js manifest.webmanifest icon.svg dist/
[ -f config.json ] && cp config.json dist/ || cp config.example.json dist/config.json
node --check dist/beam.js && node --check dist/bridge.js
echo built dist/
