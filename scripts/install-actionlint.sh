#!/usr/bin/env bash
# actionlint の公式リリースの配布物を取り、ここに書いた SHA-256 と照合してから展開する (docs/decisions/0054)。
# 取得用のスクリプト (download-actionlint.bash) を取ってその場で実行することはしない。照合が合わなければ、展開も実行もしない。
# CI の lint ジョブが使う。手元 (Apple シリコンの Mac か Linux の amd64) でも同じ版を入れられる。
#
# 使い方: install-actionlint.sh <置くディレクトリ>   (<置くディレクトリ>/actionlint ができる)
# 終了コード: 0 置いた / 1 取得・照合・展開に失敗した / 2 引数か環境が合わない
#
# 版を上げるとき (Dependabot はこのファイルを追えないので、人が上げる):
#   1. https://github.com/rhysd/actionlint/releases でリリースノートを読み、版を決める
#   2. そのリリースの actionlint_<版>_checksums.txt を取り、linux_amd64 と darwin_arm64 の行の値を下に写す
#      (curl -fsSL https://github.com/rhysd/actionlint/releases/download/v<版>/actionlint_<版>_checksums.txt)
#   3. この Mac・Linux で実行して照合が通ることと、actionlint が本体と templates/config のワークフローを通すことを確かめる
#   4. PR の本文に、版・リリースノートへのリンク・checksums.txt から写したことを書く
set -euo pipefail

VERSION=1.7.12
SHA256_LINUX_AMD64=8aca8db96f1b94770f1b0d72b6dddcb1ebb8123cb3712530b08cc387b349a3d8
SHA256_DARWIN_ARM64=aba9ced2dee8d27fecca3dc7feb1a7f9a52caefa1eb46f3271ea66b6e0e6953f

dest="${1:?置くディレクトリを渡す}"

case "$(uname -s)/$(uname -m)" in
  Linux/x86_64) platform=linux_amd64 sha256=$SHA256_LINUX_AMD64 ;;
  Darwin/arm64) platform=darwin_arm64 sha256=$SHA256_DARWIN_ARM64 ;;
  *)
    echo "NG: この環境 ($(uname -s)/$(uname -m)) の照合値を持っていない" >&2
    exit 2
    ;;
esac

if command -v sha256sum >/dev/null; then
  sha256sum=(sha256sum)
elif command -v shasum >/dev/null; then
  sha256sum=(shasum -a 256)
else
  echo "NG: sha256sum も shasum も無い" >&2
  exit 2
fi

tarball="actionlint_${VERSION}_${platform}.tar.gz"
url="https://github.com/rhysd/actionlint/releases/download/v${VERSION}/${tarball}"

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

if ! curl -fsSL --retry 3 -o "$work/$tarball" "$url"; then
  echo "NG: 取得できない: $url" >&2
  exit 1
fi
if ! (cd "$work" && printf '%s  %s\n' "$sha256" "$tarball" | "${sha256sum[@]}" --check --strict --status); then
  echo "NG: $tarball の SHA-256 が、このスクリプトに書いた値と合わない (展開も実行もしない)" >&2
  echo "    期待: $sha256" >&2
  echo "    実際: $("${sha256sum[@]}" "$work/$tarball" | cut -d' ' -f1)" >&2
  exit 1
fi

mkdir -p "$dest"
tar -xzf "$work/$tarball" -C "$work" actionlint
install -m 0755 "$work/actionlint" "$dest/actionlint"
echo "OK: actionlint $VERSION ($platform) を $dest/actionlint に置いた (SHA-256 $sha256)"
