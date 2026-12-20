#!/usr/bin/env bash
# dist/ の配布物を、受け取る人と同じように展開して確かめる (docs/decisions/0031)。macOS の上で動かす。
# SHA256SUMS の署名 (scripts/sign-release.sh。docs/decisions/0045) も、pochi が確かめるのと同じ一覧で確かめる。
#
#   ./scripts/verify-release.sh X.Y.Z [<allowed_signers>]   … 一覧の既定は internal/dist/allowed_signers
set -euo pipefail
export LC_ALL=C # ファイルの並びを、動かす人の言語の設定に依らせない

version="${1:?使い方: verify-release.sh X.Y.Z [<allowed_signers>]}"
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
signers="${2:-$root/internal/dist/allowed_signers}"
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

# 最低の macOS の版を、入っている CPU のぶんだけ並べる (arm64 だけなので 1 つ)
minimum_macos() {
  vtool -show-build "$1" | awk '$1 == "minos" { printf "%s%s", sep, $2; sep = " " }'
}

cd "$dist"
files=(*)
expect "配布物" "SHA256SUMS SHA256SUMS.sig pochi-app-macos-arm64.zip pochi-macos-arm64.tar.gz setup.sh" "${files[*]}"
ssh-keygen -Y verify -f "$signers" -I pochi-release -n pochi-release -s SHA256SUMS.sig < SHA256SUMS
shasum -a 256 -c SHA256SUMS
expect "SHA256SUMS の行数" 3 "$(wc -l < SHA256SUMS | xargs)"

expect "pochi-macos-arm64.tar.gz の中身" "pochi" "$(tar -tzf pochi-macos-arm64.tar.gz)"
tar -xzf pochi-macos-arm64.tar.gz -C "$work"
pochi="$work/pochi"
expect "pochi の CPU" "arm64" "$(lipo -archs "$pochi")"
expect "pochi の最低の macOS" "13.0" "$(minimum_macos "$pochi")"
codesign --verify --strict --all-architectures "$pochi"
expect "pochi --version" "pochi $version" "$("$pochi" --version)"

# pochi (internal/dist の FetchApp) は、pochi.app の下のディレクトリと通常ファイルだけを取り出し、ほかの種類と名前を弾く (docs/decisions/0047)。
# zipinfo の 1・2 行目は見出し、最後の行は合計なので外し、各行の最初の文字 (種類) を集める
expect "pochi-app-macos-arm64.zip の項目の種類" "-d" "$(zipinfo pochi-app-macos-arm64.zip | sed '1,2d;$d' | cut -c1 | sort -u | tr -d '\n')"
expect "pochi-app-macos-arm64.zip の pochi.app の外の項目" "0" "$(zipinfo -1 pochi-app-macos-arm64.zip | grep -cv '^pochi\.app/' || true)"
ditto -x -k pochi-app-macos-arm64.zip "$work"
app="$work/pochi.app"
expect "pochi.app の CPU" "arm64" "$(lipo -archs "$app/Contents/MacOS/PochiDisplay")"
expect "pochi.app の最低の macOS" "15.0" "$(minimum_macos "$app/Contents/MacOS/PochiDisplay")"
for key in CFBundleShortVersionString CFBundleVersion; do
  expect "pochi.app の $key" "$version" "$(plutil -extract "$key" raw "$app/Contents/Info.plist")"
done
codesign --verify --strict --deep --all-architectures "$app"

if plutil -extract PochiSetupTeam raw "$app/Contents/Info.plist" >/dev/null 2>&1; then
  cmp "$pochi" "$app/Contents/MacOS/pochi"
  test -x "$app/Contents/MacOS/PochiInstaller"
  plutil -lint -s "$app/Contents/Library/LaunchDaemons/io.github.shinyaoguri.pochi.installer.plist"
  xcrun stapler validate "$app"
  spctl --assess --type execute "$app"
else
  test -z "${POCHI_DEVELOPER_ID:-}"
  test ! -e "$app/Contents/MacOS/PochiInstaller"
  test ! -e "$app/Contents/MacOS/pochi"
fi

# 取得用スクリプト: 版が埋め込まれていて、実物の配布物を取って照合し、展開した pochi に setup を渡すこと。
# sudo は差し替えて、渡された pochi の --version と引数を書き出すだけにする (何も置かない)
expect "setup.sh の版" "version='$version'" "$(grep -E "^version=" setup.sh)"
shim="$work/shim"
mkdir "$shim"
cat > "$shim/sudo" <<'SHIM'
#!/bin/sh
[ "$1" = -v ] && exit 0 # setup.sh は先に認証だけを済ませる
pochi="$1"
shift
{ "$pochi" --version; echo "$*"; } > "$SETUP_RESULT"
SHIM
chmod +x "$shim/sudo"
SETUP_RESULT="$work/setup-result" PATH="$shim:$PATH" POCHI_SETUP_BASE_URL="file://$dist" sh setup.sh --org example </dev/null
expect "setup.sh が渡した pochi と引数" "pochi $version|setup --org example --version v$version" "$(paste -sd '|' "$work/setup-result")"
echo "OK: 配布物は $version として揃っている"
