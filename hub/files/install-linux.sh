#!/bin/sh
# Beam Linux shell agent installer. Served by beam-hub with a one-time enrollment code baked in.
set -e

BEAM_URL="__BEAM_URL__"
CODE="__BEAM_ENROLL_CODE__"
SHA_AMD64="__BEAM_AGENT_AMD64_SHA256__"
SHA_ARM64="__BEAM_AGENT_ARM64_SHA256__"

if [ "$(id -u)" -ne 0 ]; then
  echo "Run this installer as root (e.g. curl ... | sudo sh)." >&2
  exit 1
fi

case "$(uname -m)" in
  x86_64|amd64) ARCH="amd64"; EXPECT_SHA="$SHA_AMD64" ;;
  aarch64|arm64) ARCH="arm64"; EXPECT_SHA="$SHA_ARM64" ;;
  *) echo "Unsupported CPU architecture: $(uname -m)" >&2; exit 1 ;;
esac

BIN="beam-agent-linux-$ARCH"
TMP=$(mktemp)
trap 'rm -f "$TMP"' EXIT

echo "Downloading beam-agent ($ARCH)..."
curl -fsSL "$BEAM_URL/agent/files/$BIN?code=$CODE" -o "$TMP"

case "$EXPECT_SHA" in
  [0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]) ;;
  *) echo "Missing valid SHA-256 hash for $BIN — refusing to install." >&2; exit 1 ;;
esac
GOT=$(sha256sum "$TMP" | awk '{print $1}')
if [ "$GOT" != "$EXPECT_SHA" ]; then
  echo "SHA-256 mismatch! Expected $EXPECT_SHA, got $GOT" >&2
  exit 1
fi

systemctl stop beam-agent 2>/dev/null || true
install -m 755 "$TMP" /usr/local/bin/beam-agent
install -d -m 700 /var/lib/beam-agent

if [ ! -f /var/lib/beam-agent/agent.json ]; then
  echo "Enrolling $(hostname) with Beam..."
  /usr/local/bin/beam-agent install -dir /var/lib/beam-agent -url "$BEAM_URL" -code "$CODE" -kind shell -name "$(hostname)"
fi

cat > /etc/systemd/system/beam-agent.service <<'EOF'
[Unit]
Description=Beam Agent (Linux shell)
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=/usr/local/bin/beam-agent run -dir /var/lib/beam-agent
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
systemctl enable --now beam-agent
echo ""
echo "Done! Confirm $(hostname) in Beam to start using its terminal."
