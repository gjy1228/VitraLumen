#!/bin/bash
# Rebuild CanvasApp desktop (Windows exe + Linux test binary).
# Requires Go 1.23+ (uses ~/workspace/tools/go if present) and web/index.html.
set -e
cd "$(dirname "$0")"
export PATH="$HOME/workspace/tools/go/bin:$PATH"
export CGO_ENABLED=0
if [ ! -f rsrc_windows_amd64.syso ]; then
  "$HOME/go/bin/rsrc" -ico icon.ico -o rsrc_windows_amd64.syso
fi
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H windowsgui" -o CanvasApp.exe .
GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o CanvasApp_linux .
GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o CanvasApp_mac_arm64 .
GOOS=darwin GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o CanvasApp_mac_amd64 .
chmod +x CanvasApp_mac_arm64 CanvasApp_mac_amd64 Start_Mac.command 2>/dev/null || true
ls -lh CanvasApp.exe CanvasApp_linux CanvasApp_mac_arm64 CanvasApp_mac_amd64
