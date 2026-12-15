#!/usr/bin/env bash
# 週次の freshness の検査結果から、label:freshness の Issue に書く本文を組み立てる (#275)。
# 検査ジョブ (読み取り権限だけ) で動かし、本文は artifact で書き込みジョブへ渡す。
# 書き込みジョブはこのスクリプトも検査結果も実行せず、本文をそのまま Issue へ渡すだけ。
#
# 入力は環境変数で受け取る:
#   LYCHEE_EXIT・TEMPLATE_EXIT・IMAGE_EXIT     各検査の終了コード (0 は問題なし)
#   LYCHEE_REPORT・TEMPLATE_DIFF・IMAGE_DIFF   各検査の報告のファイル (終了コードが 0 でない検査の分だけ読む)
#   RUN_URL                                    workflow run の URL
#   DOC_URL                                    公式イメージが変わったときの手順の URL
# 終了コード: 0 何も検知しなかった (何も出さない) / 1 検知した (本文を標準出力へ) / 2 入力が欠けている
#
# 入力の欠けを「何も検知しなかった」と取り違えないよう、終了コードが空や数字でないときと、
# 報告のファイルが無いときは 2 で止める。途中で失敗したときも 1 (検知した) と混ざらないよう 2 にする。
set -Eo pipefail
trap 'exit 2' ERR

fail() {
  echo "NG: $*" >&2
  exit 2
}

lychee_exit=${LYCHEE_EXIT-}
template_exit=${TEMPLATE_EXIT-}
image_exit=${IMAGE_EXIT-}

for pair in "LYCHEE_EXIT=$lychee_exit" "TEMPLATE_EXIT=$template_exit" "IMAGE_EXIT=$image_exit"; do
  [[ ${pair#*=} =~ ^[0-9]+$ ]] || fail "${pair%%=*} が終了コードでない: '${pair#*=}'"
done
[[ -n ${RUN_URL-} ]] || fail "RUN_URL が無い"
[[ -n ${DOC_URL-} ]] || fail "DOC_URL が無い"

if [[ $lychee_exit == 0 && $template_exit == 0 && $image_exit == 0 ]]; then
  exit 0
fi

# 終了コードが 0 でない検査の報告のファイルを確かめる (中身が空なのは許す。比べられなかったときは差分が無い)。
need_file() {
  [[ -n $2 && -f $2 ]] || fail "$1 のファイルが無い: '$2'"
}
[[ $lychee_exit == 0 ]] || need_file LYCHEE_REPORT "${LYCHEE_REPORT-}"
[[ $template_exit == 0 ]] || need_file TEMPLATE_DIFF "${TEMPLATE_DIFF-}"
[[ $image_exit == 0 ]] || need_file IMAGE_DIFF "${IMAGE_DIFF-}"

echo "週次 freshness チェックがドリフトを検知した。"
echo
if [[ $lychee_exit != 0 ]]; then
  echo "## リンクチェック (lychee)"
  cat "$LYCHEE_REPORT"
  echo
fi
if [[ $template_exit != 0 ]]; then
  echo "## 雛形と template リポジトリ"
  echo
  echo "\`templates/config/\` と [pochi-config-template](https://github.com/shinyaoguri/pochi-config-template) がずれている (終了コード $template_exit。1 はずれ、2 は比べられなかった)。"
  echo "\`templates/config/\` が正本なので、template リポジトリへ写す (ADR-0019)。"
  echo
  echo '```diff'
  cat "$TEMPLATE_DIFF"
  echo '```'
  echo
fi
if [[ $image_exit != 0 ]]; then
  echo "## 公式の macOS ランナーのイメージ"
  echo
  echo "公式イメージ (actions/runner-images の macOS 26 arm64) の道具が、記録 \`docs/design/runner-environment/official-tools.txt\` から増減した (終了コード $image_exit。1 は増減、2 は比べられなかった)。"
  echo "[runner-environment.md の「公式イメージが変わったとき」]($DOC_URL) の手順で採否を決め、表・\`internal/runnerenv\`・記録を同じ PR で直す (ADR-0041)。"
  echo
  echo '```diff'
  cat "$IMAGE_DIFF"
  echo '```'
  echo
fi
echo "workflow run: $RUN_URL"
exit 1
