#!/usr/bin/env bash
# dist/ の配布物を、受け取る人と同じように展開して確かめる (docs/decisions/0031)。macOS の上で動かす。
#
#   ./scripts/verify-release.sh X.Y.Z
set -euo pipefail
export LC_ALL=C # ファイルの並びを、動かす人の言語の設定に依らせない

version="${1:?使い方: verify-release.sh X.Y.Z}"
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
dist="$root/dist"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

# expect <確かめること> <期待> <実際>
expect() {
  if [ "$2" != "$3" ]; then
    echo "NG: $1 = 「$3」 (期待は「$2」)" >&2
    exit 1
  fi
  echo "OK: $1 = $3"
}

# 最低の macOS の版を、入っている CPU のぶんだけ並べる
minimum_macos() {
  vtool -show-build "$1" | awk '$1 == "minos" { printf "%s%s", sep, $2; sep = " " }'
}

cd "$dist"
files=(*)
expect "配布物" "SHA256SUMS pochi-app-macos-universal.zip pochi-macos-universal.tar.gz" "${files[*]}"
shasum -a 256 -c SHA256SUMS
expect "SHA256SUMS の行数" 2 "$(wc -l < SHA256SUMS | xargs)"

expect "pochi-macos-universal.tar.gz の中身" "pochi" "$(tar -tzf pochi-macos-universal.tar.gz)"
tar -xzf pochi-macos-universal.tar.gz -C "$work"
pochi="$work/pochi"
expect "pochi の CPU" "x86_64 arm64" "$(lipo -archs "$pochi")"
expect "pochi の最低の macOS" "13.0 13.0" "$(minimum_macos "$pochi")"
codesign --verify --strict --all-architectures "$pochi"
expect "pochi --version" "pochi $version" "$("$pochi" --version)"
# もう片方の CPU の側は、Rosetta 2 が入っているときだけ動かせる
if [ "$(uname -m)" = arm64 ] && arch -x86_64 /usr/bin/true 2> /dev/null; then
  expect "pochi --version (x86_64)" "pochi $version" "$(arch -x86_64 "$pochi" --version)"
else
  echo "--: x86_64 の側は、この Mac では動かせない"
fi

ditto -x -k pochi-app-macos-universal.zip "$work"
app="$work/pochi.app"
expect "pochi.app の CPU" "x86_64 arm64" "$(lipo -archs "$app/Contents/MacOS/PochiDisplay")"
expect "pochi.app の最低の macOS" "15.0 15.0" "$(minimum_macos "$app/Contents/MacOS/PochiDisplay")"
for key in CFBundleShortVersionString CFBundleVersion; do
  expect "pochi.app の $key" "$version" "$(plutil -extract "$key" raw "$app/Contents/Info.plist")"
done
codesign --verify --strict --deep --all-architectures "$app"
echo "OK: 配布物は $version として揃っている"
