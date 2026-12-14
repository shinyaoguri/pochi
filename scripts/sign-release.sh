#!/usr/bin/env bash
# dist/SHA256SUMS に、リリースの署名 (dist/SHA256SUMS.sig) を付ける (docs/decisions/0045)。
# 署名は OpenSSH の ed25519 (ssh-keygen -Y sign)。付けたあと、確かめる公開鍵の一覧で確かめ直す。
#
#   RELEASE_SIGNING_KEY="$(cat 秘密鍵)" ./scripts/sign-release.sh [--allowed-signers <ファイル>]
#   ./scripts/sign-release.sh --ephemeral   … 使い捨ての鍵で署名する (dry_run で手順だけを確かめる)。
#                                             その鍵の allowed_signers を dist の外 (標準出力に示す場所) に書く
#
# 確かめる一覧の既定は、pochi に埋め込む internal/dist/allowed_signers。
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
dist="$root/dist"
namespace=pochi-release
principal=pochi-release
signers="$root/internal/dist/allowed_signers"
ephemeral=false
while [ $# -gt 0 ]; do
  case "$1" in
    --allowed-signers) signers="${2:?--allowed-signers にファイルを渡す}"; shift 2 ;;
    --ephemeral) ephemeral=true; shift ;;
    *) echo "使い方: $0 [--allowed-signers <ファイル>] [--ephemeral]" >&2; exit 2 ;;
  esac
done

[ -f "$dist/SHA256SUMS" ] || { echo "$dist/SHA256SUMS が無い (先に scripts/build-release.sh)" >&2; exit 1; }
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
key="$work/key"
umask 077
if [ "$ephemeral" = true ]; then
  ssh-keygen -q -t ed25519 -N "" -C "pochi-release ephemeral" -f "$key"
  signers="${RUNNER_TEMP:-${TMPDIR:-/tmp}}/pochi-ephemeral-allowed_signers"
  printf '%s namespaces="%s" %s\n' "$principal" "$namespace" "$(cat "$key.pub")" > "$signers"
  echo "使い捨ての鍵で署名します。確かめる一覧: $signers"
else
  if [ -z "${RELEASE_SIGNING_KEY:-}" ]; then
    echo "RELEASE_SIGNING_KEY (リリースの署名の秘密鍵) が無い。environment release の secret を確かめる (docs/decisions/0045)" >&2
    exit 1
  fi
  printf '%s\n' "$RELEASE_SIGNING_KEY" > "$key"
fi

rm -f "$dist/SHA256SUMS.sig"
ssh-keygen -q -Y sign -n "$namespace" -f "$key" "$dist/SHA256SUMS"
# 埋め込む一覧で確かめられない署名は出さない (鍵と一覧の食い違いを、公開する前に止める)
if ! ssh-keygen -Y verify -f "$signers" -I "$principal" -n "$namespace" -s "$dist/SHA256SUMS.sig" < "$dist/SHA256SUMS"; then
  echo "NG: $signers の鍵で、付けた署名を確かめられない (秘密鍵と、pochi に埋め込む公開鍵が食い違っている)" >&2
  rm -f "$dist/SHA256SUMS.sig"
  exit 1
fi
echo "OK: SHA256SUMS に署名した ($dist/SHA256SUMS.sig)"
