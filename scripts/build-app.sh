#!/usr/bin/env bash
# 表示アプリ (app/) をビルドし、同梱の renderer と合わせて app/build/pochi.app に組み立てる (docs/decisions/0029)。
# 通常は表示専用。署名済みの導入版は同じ版の本体と Developer ID を渡す (ADR-0377)。
#
#   ./scripts/build-app.sh [--version X.Y.Z]
#
# 対象は Apple シリコンの Mac だけなので (docs/decisions/0037)、どの Mac でビルドしても arm64 で作る。
# --version は .app の Info.plist の版を差し替える (app/Info.plist は変えない)。
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
package="$root/app"
bundle="$package/build/pochi.app"

version=""
while [ $# -gt 0 ]; do
  case "$1" in
    --version)
      version="${2:-}"
      if [[ ! "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
        echo "build-app: --version は X.Y.Z の形: 「${version}」" >&2
        exit 2
      fi
      shift 2
      ;;
    *)
      echo "使い方: $0 [--version X.Y.Z]" >&2
      exit 2
      ;;
  esac
done

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

swift build --package-path "$package" --configuration release --product PochiDisplay --arch arm64
cp "$(swift build --package-path "$package" --configuration release --show-bin-path --arch arm64)/PochiDisplay" "$work/PochiDisplay"

rm -rf "$bundle"
mkdir -p "$bundle/Contents/MacOS" "$bundle/Contents/Resources"
cp "$package/Info.plist" "$bundle/Contents/Info.plist"
cp "$work/PochiDisplay" "$bundle/Contents/MacOS/PochiDisplay"
# テストは実行に要らない。dev/ (モックの筋書き) は、エージェント無しで見た目を確かめるのに使うので残す
rsync -a --exclude '/test/' --exclude '.*' "$root/renderer/" "$bundle/Contents/Resources/renderer/"

if [ -n "$version" ]; then
  plutil -replace CFBundleShortVersionString -string "$version" "$bundle/Contents/Info.plist"
  plutil -replace CFBundleVersion -string "$version" "$bundle/Contents/Info.plist"
fi
# 未署名のヘルパーは登録しない。表示専用ビルドでも SDK とソースの整合を確かめる。
team="${POCHI_TEAM_ID:-}"
identity="${POCHI_DEVELOPER_ID:-}"
cli="${POCHI_BUNDLED_CLI:-}"
digest=""
label=io.github.shinyaoguri.pochi.installer
if [[ -n "$team$identity$cli" ]]; then
  [[ "$team" =~ ^[A-Z0-9]{10}$ && -n "$identity" && -n "$version" && -f "$cli" ]] || {
    echo '導入版には署名・チーム・版・同梱する本体がすべて必要です' >&2
    exit 1
  }
  requirement="anchor apple generic and certificate leaf[subject.OU] = \"$team\" and certificate leaf[field.1.2.840.113635.100.6.1.13] exists"
  codesign --verify --strict -R="$requirement" "$cli"
  [[ "$("$cli" --version)" == "pochi $version" ]] || exit 1
  cp "$cli" "$bundle/Contents/MacOS/pochi"
  digest="$(shasum -a 256 "$bundle/Contents/MacOS/pochi" | cut -d' ' -f1)"
fi
printf 'enum InstallerBuild { static let team = "%s"; static let digest = "%s" }\n' "$team" "$digest" > "$work/InstallerBuild.swift"
swiftc -O -target arm64-apple-macos15.0 -import-objc-header "$package/Installer/Membership.h" \
  "$package/Installer/main.swift" "$package/Sources/PochiDisplayCore/SetupFlow.swift" "$work/InstallerBuild.swift" -o "$work/PochiInstaller"
plutil -lint -s "$package/Installer/$label.plist"
if [[ -n "$team" ]]; then
  mkdir -p "$bundle/Contents/Library/LaunchDaemons"
  cp "$package/Installer/$label.plist" "$bundle/Contents/Library/LaunchDaemons/"
  plutil -insert PochiSetupTeam -string "$team" "$bundle/Contents/Info.plist"
  cp "$work/PochiInstaller" "$bundle/Contents/MacOS/"
  codesign --force --options runtime --timestamp --sign "$identity" --identifier "$label" "$bundle/Contents/MacOS/PochiInstaller"
  codesign --force --options runtime --timestamp --sign "$identity" "$bundle"
  codesign --verify --strict -R="$requirement" "$bundle"
  codesign --verify --strict -R="$requirement" "$bundle/Contents/MacOS/PochiInstaller"
else
  codesign --force --sign - "$bundle"
fi
plutil -lint -s "$bundle/Contents/Info.plist"
codesign --verify --strict --deep "$bundle"
test -f "$bundle/Contents/Resources/renderer/index.html"

echo "$bundle"
