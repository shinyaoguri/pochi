#!/usr/bin/env bash
# クラウドのセッション (Claude Code on the web。Ubuntu 24.04 の x86_64) に、標準では入っていない道具を揃える (docs/decisions/0402)。
# 環境の setup script から root で呼ぶ。貼り付ける文は CONTRIBUTING.md の「クラウドで開発する」。
# 開発者個人の設定 (~/.claude) には触れない。
#
# 使い方: cloud-setup.sh [置くディレクトリ]   (既定は /usr/local/bin。actionlint を置く)
# 終了コード: 0 終わった (入れられなかったものは最後に示す) / 2 クラウドの環境ではない (何もしない)
#
# 入れられないものがあっても 0 で終わる。setup script が 0 以外で終わると、セッションが始まらないことがあるため。
# 段ごとの期限は、合計が 5 分 (環境がキャッシュされる上限の目安) を超えないように切る。
set -uo pipefail

if [ "$(uname -s)/$(uname -m)" != "Linux/x86_64" ]; then
  echo "NG: クラウドのセッション (Linux の x86_64) で使う。この環境は $(uname -s)/$(uname -m) なので何もしない" >&2
  exit 2
fi

root=$(cd "$(dirname "$0")/.." && pwd)
dest="${1:-/usr/local/bin}"
missing=()

install_shellcheck() {
  timeout 60 apt-get update && DEBIAN_FRONTEND=noninteractive timeout 60 apt-get install -y shellcheck
}

install_actionlint() {
  timeout 60 "$root/scripts/install-actionlint.sh" "$dest"
}

# go.mod の版の Go を先に取り、環境のキャッシュに載せる (GOTOOLCHAIN の既定の auto が取る)
prepare_go() {
  (cd "$root" && timeout 100 go version)
}

command -v shellcheck >/dev/null || install_shellcheck || missing+=("shellcheck")
command -v actionlint >/dev/null || install_actionlint || missing+=("actionlint")
prepare_go || missing+=("go.mod の版の Go")

if [ ${#missing[@]} -gt 0 ]; then
  echo "注意: 入れられなかったもの:" >&2
  printf '  - %s\n' "${missing[@]}" >&2
  echo "これらを使う検査は、CI の結果で確かめる" >&2
else
  echo "OK: 道具が揃った"
fi
exit 0
