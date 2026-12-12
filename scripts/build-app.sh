#!/usr/bin/env bash
# 表示アプリ (app/) をビルドし、同梱の renderer と合わせて app/build/pochi.app に組み立てる (docs/decisions/0029)。
# 署名は ad-hoc。Developer ID の署名と公証はしない (docs/decisions/0031)。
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
plutil -lint -s "$bundle/Contents/Info.plist"
codesign --force --sign - "$bundle"
codesign --verify --strict "$bundle"
test -f "$bundle/Contents/Resources/renderer/index.html"

echo "$bundle"
