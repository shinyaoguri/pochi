#!/bin/sh
# 仲間が多いときの表示アプリの負荷を手元で測るために、127.0.0.1 にエージェントを並べる (#80・ADR-0065)。
#
#   ./scripts/peers-load.sh [仲間の台数 (既定 16)] [idle|busy (既定 idle)] [builtin|lottie (既定 builtin)]
#
# 1 号 (load-00) が表示アプリの読み先で、ほかの台はその仲間になる。台ごとに一時ディレクトリへ
# 設定 (--config-dir)・hook の受け口・名簿を作り、閲覧のトークンは全台で共有する。名簿の種は 1 号だけで、
# つなぎ返しで全員に広がる。busy なら各台でジョブを 1 つ始めた hook を書く。lottie なら仲間の display/ を
# renderer/dev/displays/lottie/ にする (1 号は標準素材のまま)。
#
# 待ち受けは 127.0.0.1 だけ。Ctrl-C で全台を止め、一時ディレクトリを消す。
# 表示アプリは別の端末から次のように起こす (止めるときは Esc)。負荷は描く面積で変わるので、測るときは全画面にする。
# 動きを見るだけなら -windowed YES を足すと、画面を覆わないウィンドウで出る (#364):
#   open -n app/build/pochi.app --args -agentURL http://127.0.0.1:<表示されたポート>/
set -eu

peers=${1:-16}
mode=${2:-idle}
look=${3:-builtin}
case $peers in '' | *[!0-9]*) echo "仲間の台数は 0〜32 の数で指定してください" >&2; exit 2 ;; esac
[ "$peers" -le 32 ] || { echo "仲間の台数は 0〜32 の数で指定してください" >&2; exit 2; }
case $mode in idle | busy) ;; *) echo "2 つ目は idle か busy です" >&2; exit 2 ;; esac
case $look in builtin | lottie) ;; *) echo "3 つ目は builtin か lottie です" >&2; exit 2 ;; esac

# ポートは PEERS_LOAD_PORT (既定 27800) から。この Mac の中の待ち受けが 27800 + i、別の端末向けが 27900 + i
base=${PEERS_LOAD_PORT:-27800}
root=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/pochi-peers-load.XXXXXX")
pids=""
finished=false

cleanup() {
  status=$?
  trap - EXIT INT TERM
  for pid in $pids; do kill "$pid" 2>/dev/null || true; done
  for pid in $pids; do wait "$pid" 2>/dev/null || true; done
  rm -rf "$work"
  # macOS の /bin/sh は set -u の展開エラーでも EXIT に 0 を渡すことがある。
  # 最後の wait まで済んだときだけ 0 を認める。
  if [ "$status" -eq 0 ] && [ "$finished" = false ]; then status=1; fi
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

echo "pochi をビルドしています"
(cd "$root" && go build -o "$work/pochi" ./cmd/pochi)

# 閲覧のトークン (英大文字と 2〜7 の 26 文字)。自分だけが読める
(umask 077; LC_ALL=C tr -dc 'A-Z2-7' </dev/urandom | head -c 26 >"$work/lan-token")

at=$(date -u +%Y-%m-%dT%H:%M:%SZ)
i=0
while [ "$i" -le "$peers" ]; do
  id=$(printf 'load-%02d' "$i")
  dir=$work/$id
  mkdir -p "$dir/config" "$dir/inbox"
  cat >"$dir/config/pochi.yaml" <<EOF
version: 1
id: $id
display_name: 負荷 $i 号
github:
  app_id: 1
runners: []
EOF
  if [ "$look" = lottie ] && [ "$i" -gt 0 ]; then
    cp -R "$root/renderer/dev/displays/lottie" "$dir/config/display"
  fi
  # 名簿の種は 1 号だけ (1 号自身は空で始め、仲間からの名乗りで埋まる)
  if [ "$i" -gt 0 ]; then
    (umask 077; printf '{"peers":[{"id":"load-00","url":"http://127.0.0.1:%s/"}]}\n' "$((base + 100))" >"$dir/lan-peers.json")
  fi
  if [ "$mode" = busy ]; then
    printf '{"v":1,"kind":"started","at":"%s","runner":"%s-1","repo":"example/load","workflow":"load","runId":"%s","runAttempt":"1","jobKey":"build","actor":"","event":"push","ref":"main","sha":""}\n' \
      "$at" "$id" "$((1000 + i))" >"$dir/inbox/$id-1.jsonl"
  fi
  "$work/pochi" agent \
    --listen "127.0.0.1:$((base + i))" \
    --lan-listen "127.0.0.1:$((base + 100 + i))" \
    --lan-token-file "$work/lan-token" \
    --lan-peers-file "$dir/lan-peers.json" \
    --config-dir "$dir/config" \
    --hook-inbox "$dir/inbox" \
    >"$dir/agent.log" 2>&1 &
  pids="$pids $!"
  i=$((i + 1))
done

echo "エージェント $((peers + 1)) 台を起こしました (仲間 $peers 台・${mode}・${look})。作業場所: $work"
echo "表示アプリ: open -n app/build/pochi.app --args -agentURL http://127.0.0.1:$base/"
echo "  画面を覆わずに見るなら、後ろに -windowed YES を足す"
echo "名簿の確かめ: curl -s http://127.0.0.1:$base/v1/peers/events (この Mac の中の待ち受け)"
echo "止めるときは Ctrl-C"
wait
finished=true
