#!/bin/sh
# Builds dist/: the Beam UI that beam-hub serves.
set -e
cd "$(dirname "$0")"
rm -rf dist && mkdir dist
node -e '
const fs = require("fs"), crypto = require("crypto");
const hash = f => crypto.createHash("sha256").update(fs.readFileSync(f)).digest("hex").slice(0, 8);
const s = fs.readFileSync("index.src.html", "utf8")
  .replace("<!--ICONS-->", fs.readFileSync("icons.svg.txt", "utf8"))
  .replace("href=\"beam.css\"", `href="beam.css?v=${hash("beam.css")}"`)
  .replace("src=\"beam.js\"", `src="beam.js?v=${hash("beam.js")}"`)
  .replace("href=\"favicon.png\"", `href="favicon.png?v=${hash("favicon.png")}"`)
  .replaceAll("href=\"icon.png\"", `href="icon.png?v=${hash("icon.png")}"`);
fs.writeFileSync("dist/index.html", s);
'
cp beam.js beam.css manifest.webmanifest icon.svg icon.png favicon.png dist/
[ -f config.json ] && cp config.json dist/ || cp config.example.json dist/config.json
node --check dist/beam.js
echo built dist/
