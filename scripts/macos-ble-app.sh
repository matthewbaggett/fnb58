#!/usr/bin/env bash
# Build fnb58 with Bluetooth for macOS and wrap it in a minimal app bundle.
#
# macOS ends a process that uses Bluetooth when its app has no Bluetooth permission text. A bundle that has
# one makes macOS ask the user once instead. Run the result with `open`, because a process that `open`
# starts is its own responsible app:
#
#   scripts/macos-ble-app.sh dist/fnb58.app
#   open -W -n -a dist/fnb58.app --stdout "$PWD/scan.txt" --stderr "$PWD/scan.err" --args scan -timeout 15s
#
# Usage: scripts/macos-ble-app.sh <output.app>
set -euo pipefail
app="${1:?usage: $0 <output.app>}"
rm -rf "$app"; mkdir -p "$app/Contents/MacOS"
CGO_ENABLED=1 go build -tags ble -trimpath -ldflags "-X main.version=${VERSION:-dev}" -o "$app/Contents/MacOS/fnb58" .
cat > "$app/Contents/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>ooo.grey.fnb58</string>
<key>CFBundleName</key><string>fnb58</string>
<key>CFBundleExecutable</key><string>fnb58</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>LSUIElement</key><true/>
<key>NSBluetoothAlwaysUsageDescription</key><string>fnb58 talks to FNIRSI power meters over Bluetooth.</string>
</dict></plist>
PLIST
codesign -s - --force "$app"
echo "built $app"
