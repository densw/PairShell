#!/bin/sh
set -eu
version=${PAIRSHELL_VERSION:-1.1.15}
# Inputs: arm64 Go executable, x86_64 Go executable, Swift source, output DMG.
test "$#" -eq 4
test ! -e "$4"
zip=${4%.dmg}.zip
test "$zip" != "$4"
test ! -e "$zip"
repo=$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)
bundle=${PAIRSHELL_EASYTIER_BUNDLE_DIR:-"$repo/.tools/easytier-bundle/macos-universal"}
python3 - "$bundle" <<'PY'
from pathlib import Path
import hashlib, json, sys
bundle=Path(sys.argv[1]).resolve()
manifest=json.loads((bundle/'bundle-manifest.json').read_text(encoding='utf-8'))
if manifest.get('core_version')!='2.6.4':
    raise SystemExit('Expected pinned EasyTier Core 2.6.4')
required=['easytier-core-arm64','easytier-core-x86_64']
required += ['licenses/easytier/'+name for name in ['LICENSE','COPYING.LESSER','COPYING','SOURCE.json','EasyTier-v2.6.4-source.tar.gz']]
for relative in required:
    candidate=bundle/relative
    if candidate.is_symlink() or not candidate.is_file() or not candidate.resolve().is_relative_to(bundle):
        raise SystemExit('Missing or unsafe EasyTier bundle input: '+relative)
    expected=manifest.get('files',{}).get(relative)
    if not isinstance(expected,str) or hashlib.sha256(candidate.read_bytes()).hexdigest()!=expected.lower():
        raise SystemExit('EasyTier bundle checksum mismatch: '+relative)
print('EASYTIER_BUNDLE_INPUTS_VERIFIED',manifest['core_version'])
PY
work=$(mktemp -d "${TMPDIR:-/tmp}/pairshell-window.XXXXXXXX")
trap 'rm -rf "$work"' EXIT HUP INT TERM
app="$work/image/PairShell.app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Helpers" "$app/Contents/Resources"
cp "$(dirname "$0")/../docs/THIRD_PARTY_NOTICES.md" "$app/Contents/Resources/THIRD_PARTY_NOTICES.md"
mkdir -p "$app/Contents/Resources/licenses"
cp -R "$bundle/licenses/easytier" "$app/Contents/Resources/licenses/easytier"
brand="$(dirname "$0")/../assets/brand"
iconutil -c icns "$brand/PairShell.iconset" -o "$app/Contents/Resources/PairShell.icns"
lipo -create "$1" "$2" -output "$app/Contents/Helpers/PairShellBackend"
lipo "$bundle/easytier-core-arm64" -verify_arch arm64
lipo "$bundle/easytier-core-x86_64" -verify_arch x86_64
lipo -create "$bundle/easytier-core-arm64" "$bundle/easytier-core-x86_64" -output "$app/Contents/Helpers/easytier-core"
lipo "$app/Contents/Helpers/easytier-core" -verify_arch arm64 x86_64
for arch in arm64 x86_64; do
  xcrun swiftc -swift-version 5 -target "$arch-apple-macosx13.0" -O -framework Cocoa -framework WebKit "$3" -o "$work/window-$arch"
done
lipo -create "$work/window-arm64" "$work/window-x86_64" -output "$app/Contents/MacOS/PairShellCustomer"
cat > "$app/Contents/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?><!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd"><plist version="1.0"><dict>
<key>CFBundleName</key><string>PairShell</string><key>CFBundleDisplayName</key><string>PairShell</string>
<key>CFBundleIdentifier</key><string>org.pairshell.desktop</string><key>CFBundleExecutable</key><string>PairShellCustomer</string>
<key>CFBundleIconFile</key><string>PairShell.icns</string>
<key>CFBundlePackageType</key><string>APPL</string><key>CFBundleShortVersionString</key><string>1.0.0</string><key>CFBundleVersion</key><string>100</string>
<key>LSMinimumSystemVersion</key><string>13.0</string><key>NSHighResolutionCapable</key><true/>
<key>NSAppTransportSecurity</key><dict><key>NSAllowsLocalNetworking</key><true/></dict>
</dict></plist>
PLIST
/usr/libexec/PlistBuddy -c "Set :CFBundleShortVersionString $version" "$app/Contents/Info.plist"
/usr/libexec/PlistBuddy -c "Set :CFBundleVersion $(printf '%s' "$version" | tr -d .)" "$app/Contents/Info.plist"
chmod 755 "$app/Contents/MacOS/PairShellCustomer" "$app/Contents/Helpers/PairShellBackend" "$app/Contents/Helpers/easytier-core"
codesign --force --sign - --timestamp=none "$app/Contents/Helpers/PairShellBackend"
codesign --force --sign - --timestamp=none "$app/Contents/Helpers/easytier-core"
python3 - "$app" <<'PY'
from pathlib import Path
import hashlib, json, subprocess, sys
app=Path(sys.argv[1])
core=app/'Contents/Helpers/easytier-core'
version=subprocess.check_output([str(core),'--version'],text=True).strip()
if not version.startswith('easytier-core 2.6.4-') and version!='easytier-core 2.6.4':
    raise SystemExit('Unexpected bundled EasyTier Core version')
metadata={'core_version':version,'architectures':['arm64','x86_64'],'signed_core_sha256':hashlib.sha256(core.read_bytes()).hexdigest()}
(app/'Contents/Resources/licenses/easytier/BUNDLED.json').write_text(json.dumps(metadata,indent=2)+'\n',encoding='utf-8')
PY
codesign --force --sign - --timestamp=none "$app"
codesign --verify --deep --strict "$app"
lipo "$app/Contents/MacOS/PairShellCustomer" -verify_arch arm64 x86_64
ditto -c -k --keepParent "$app" "$zip"
unzip -t "$zip"
ln -s /Applications "$work/image/Applications"
printf '%s\n' "PairShell $version 双端 · 独立终端客户端" '把 PairShell 拖入 Applications 后启动，在应用内切换发起协助或接受协助；客户分享配对码，商家连接后直接使用交互终端。' '关闭窗口或退出应用会结束协助。此开发包仅 ad-hoc 签名，未做 Apple 公证。' > "$work/image/安装说明.txt"
hdiutil create -volname 'PairShell 远程协助' -srcfolder "$work/image" -format UDZO -fs HFS+ "$4"
hdiutil verify "$4"
shasum -a 256 "$4" > "$4.sha256"
echo "ZIP=$zip"
