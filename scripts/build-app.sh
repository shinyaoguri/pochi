#!/usr/bin/env bash
# 表示アプリ (app/) をビルドし、同梱の renderer と合わせて app/build/pochi.app に組み立てる (docs/decisions/0029)。
# 署名は ad-hoc。ほかの Mac へ配るための署名と公証はしない。
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
package="$root/app"
bundle="$package/build/pochi.app"

swift build --package-path "$package" --configuration release --product PochiDisplay
bin="$(swift build --package-path "$package" --configuration release --show-bin-path)"

rm -rf "$bundle"
mkdir -p "$bundle/Contents/MacOS" "$bundle/Contents/Resources"
cp "$package/Info.plist" "$bundle/Contents/Info.plist"
cp "$bin/PochiDisplay" "$bundle/Contents/MacOS/PochiDisplay"
# テストは実行に要らない。dev/ (モックの筋書き) は、エージェント無しで見た目を確かめるのに使うので残す
rsync -a --exclude '/test/' --exclude '.*' "$root/renderer/" "$bundle/Contents/Resources/renderer/"

plutil -lint -s "$bundle/Contents/Info.plist"
codesign --force --sign - "$bundle"
codesign --verify --strict "$bundle"
test -f "$bundle/Contents/Resources/renderer/index.html"

echo "$bundle"
