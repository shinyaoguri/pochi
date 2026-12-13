#!/usr/bin/env bash
# リリースの配布物を dist/ に作る (docs/decisions/0031)。macOS の上で動かす (cgo と Swift を使う)。
# できたものは scripts/verify-release.sh で確かめる。
#
#   ./scripts/build-release.sh X.Y.Z
set -euo pipefail

version="${1:-}"
if [ $# -ne 1 ] || [[ ! "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "使い方: $0 X.Y.Z" >&2
  exit 2
fi

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
dist="$root/dist"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

cd "$root"
rm -rf "$dist"
mkdir -p "$dist"

# 下限を渡さないと、cgo を使うバイナリはビルドした Mac の macOS より古い版で動かなくなる。
# 13.0 は go.mod の Go (1.27) が対応する下限。環境変数 MACOSX_DEPLOYMENT_TARGET ではなくフラグで渡すのは、
# Go のビルドキャッシュが環境変数の違いを見ず、別の下限で作ったものを使い回すため
min="-mmacosx-version-min=13.0"
# 対象は Apple シリコンの Mac だけ (docs/decisions/0037)。arm64 にはリンカが ad-hoc 署名を付ける
CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 CGO_CFLAGS="-O2 -g $min" CGO_LDFLAGS="-O2 -g $min" \
  go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$work/pochi" ./cmd/pochi
# COPYFILE_DISABLE: 拡張属性を ._pochi として混ぜない
COPYFILE_DISABLE=1 tar -czf "$dist/pochi-macos-arm64.tar.gz" -C "$work" pochi

./scripts/build-app.sh --version "$version"
# --norsrc --noextattr: 拡張属性を ._ のファイルとして混ぜない (unzip で展開すると署名が壊れる)
ditto -c -k --norsrc --noextattr --keepParent app/build/pochi.app "$dist/pochi-app-macos-arm64.zip"

# 取得用スクリプト (docs/decisions/0039)。取得元をこのリリースに固定するため、雛形の版を置き換える
grep -c "'@POCHI_VERSION@'" scripts/setup.sh | grep -qx 1 || { echo "scripts/setup.sh に版の置き場がちょうど 1 つ無い" >&2; exit 1; }
sed "s/'@POCHI_VERSION@'/'$version'/" scripts/setup.sh > "$dist/setup.sh"
chmod 755 "$dist/setup.sh"

cd "$dist"
shasum -a 256 pochi-macos-arm64.tar.gz pochi-app-macos-arm64.zip setup.sh > SHA256SUMS
cat SHA256SUMS
