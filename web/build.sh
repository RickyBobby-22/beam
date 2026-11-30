#!/bin/sh
# Builds dist/: the Beam UI that beam-hub serves.
set -e
cd "$(dirname "$0")"
rm -rf dist && mkdir dist
node -e '
const fs = require("fs");
const s = fs.readFileSync("index.src.html", "utf8");
const i = fs.readFileSync("icons.svg.txt", "utf8");
fs.writeFileSync("dist/index.html", s.replace("<!--ICONS-->", i));
'
cp beam.js beam.css manifest.webmanifest icon.svg dist/
[ -f config.json ] && cp config.json dist/ || cp config.example.json dist/config.json
node --check dist/beam.js
echo built dist/
