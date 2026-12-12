#!/usr/bin/env bash
# 設定リポジトリの雛形の正本 (templates/config/) と、template リポジトリ
# pochi-config-template の中身が一致するかを確かめる (ADR-0019・#84)。
# template リポジトリへは手で写すので、写し忘れを週次の freshness で拾う。
#
# 使い方: check-template-drift.sh <template リポジトリのクローン> [雛形のディレクトリ]
# 終了コード: 0 一致 / 1 ずれている (diff を標準出力へ) / 2 比べられない
set -uo pipefail

actual="${1:?template リポジトリのクローンを渡す}"
expected="${2:-templates/config}"

for dir in "$expected" "$actual"; do
  if [[ ! -d "$dir" ]]; then
    echo "NG: ディレクトリが無い: $dir" >&2
    exit 2
  fi
done

# .git はクローンにだけあるので比べない。
diff -ru -x .git "$expected" "$actual"
status=$?
case $status in
  0) echo "OK: template リポジトリは $expected と一致する" ;;
  1) echo "NG: template リポジトリが $expected とずれている" >&2 ;;
  *) echo "NG: diff が失敗した (終了コード $status)" >&2; exit 2 ;;
esac
exit "$status"
