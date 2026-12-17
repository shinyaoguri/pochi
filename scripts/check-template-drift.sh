#!/usr/bin/env bash
# 設定リポジトリの雛形の正本 (templates/config/) と、template リポジトリ
# pochi-config-template の中身が一致するかを確かめる (ADR-0019・#84)。
# template リポジトリへは手で写すので、写し忘れを週次の freshness で拾う。
# クローンのハッシュの形式も見る。SHA-256 形式だと、GitHub が template から作るリポジトリ (SHA-1 形式) へ
# 中身を複製できず、空のまま残る (#295)。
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
  0) ;;
  1) echo "NG: template リポジトリが $expected とずれている" >&2 ;;
  *) echo "NG: diff が失敗した (終了コード $status)" >&2; exit 2 ;;
esac

# --git-dir で指す (壊れた .git のときに、外側のリポジトリの形式を答えないように)
if [[ -e "$actual/.git" ]]; then
  if ! format="$(git --git-dir="$actual/.git" rev-parse --show-object-format)"; then
    echo "NG: template リポジトリのハッシュの形式を読めない" >&2
    exit 2
  fi
  if [[ "$format" != sha1 ]]; then
    echo "template リポジトリのハッシュの形式が $format (sha1 でないと、GitHub が template から中身を複製できない。#295)"
    echo "NG: template リポジトリが SHA-1 形式でない" >&2
    status=1
  fi
fi

if [[ "$status" = 0 ]]; then
  echo "OK: template リポジトリは $expected と一致する"
fi
exit "$status"
