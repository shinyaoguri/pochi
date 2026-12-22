#!/bin/sh
# 対象の Mac で、検査用の 2 つの run の観測を 1 行の JSON にする (docs/decisions/0330)。読むだけで、何も書かない。
#
#   sudo -u _pochi /bin/sh observe.sh <ランナー名> <owner/repo> <1 回目の run ID> <2 回目の run ID>
#
# 出すのは決めた項目だけ。リポジトリ名・照合用のハッシュ・記録の行・状態 JSON は出さない。分からないものは null にする。
set -u
LC_ALL=C
PATH=/usr/bin:/bin:/usr/sbin:/sbin
export LC_ALL PATH

stop() {
  echo "probe observe $1" >&2
  exit 2
}

# 次の 3 つはテストだけが使う (sudo は環境変数を引き継がない)
root="${POCHI_PROBE_ROOT:-}"
state="${POCHI_PROBE_STATE:-http://127.0.0.1:27624/v1/state}"
delay="${POCHI_PROBE_WAIT:-30}"

[ "$(id -u)" -ne 0 ] || stop root
[ $# -eq 4 ] || stop arguments
runner=$1 repo=$2 first=$3 second=$4
case $runner in '' | *[!A-Za-z0-9_-]*) stop arguments ;; esac
case $repo in */*/* | /* | */ | *[!A-Za-z0-9._/-]*) stop arguments ;; */*) ;; *) stop arguments ;; esac
for run in "$first" "$second"; do
  case $run in '' | 0* | *[!0-9]*) stop arguments ;; esac
done
[ "$first" != "$second" ] || stop arguments
[ -x /usr/bin/jq ] || stop jq

# internal/jobstats の JobHash と同じ式。最初の試行だけを探す
job() {
  printf '%s\0%s\0%s' "$repo" "$1" 1 | shasum -a 256 | cut -c 1-12
}
a=$(job "$first")
b=$(job "$second")

# 片方だけ、と言えるのは記録をすべて読めたときだけ。読めない行があれば、欠けて見える hook がそこにあったかもしれない。
# 同じ hook が 2 つあるときは、どちらと対応するか決められない。
hooks() {
  stats="$root/var/pochi/home/stats/stats.jsonl"
  [ -r "$stats" ] || { echo '[null,null]'; return; }
  { [ ! -e "$stats.1" ] || cat "$stats.1"; cat "$stats"; } 2>/dev/null |
    jq -Rnc --arg r "$runner" --arg a "$a" --arg b "$b" '
      reduce (inputs | select(length > 0) | (fromjson? // false)) as $x ({bad: false, n: {}};
        if ($x | type) != "object" then .bad = true
        elif ($x.k == "start" or $x.k == "end") and $x.r == $r and $x.a == 1 and ($x.j == $a or $x.j == $b)
        then .n[$x.j + $x.k] += 1 else . end)
      | . as $s | [$a, $b] | map(
          [($s.n[. + "start"] // 0), ($s.n[. + "end"] // 0)] as $n
          | if $n == [1, 1] then "both"
            elif $s.bad then null
            elif $n == [1, 0] then "start-only"
            elif $n == [0, 1] then "end-only"
            else null end)' 2>/dev/null || echo '[null,null]'
}

# エージェントが hook を記録するまでの遅れを、欠けたことと取り違えない。1 秒おきに $delay 回まで読み直す。
# macOS の seq は 1 から 0 へ逆に数えるので、0 から始める
seen=
for count in $(seq 0 "$delay"); do
  [ "$count" -eq 0 ] || sleep 1
  seen=$(hooks)
  [ "$seen" != '["both","both"]' ] || break
done

snapshot=$(curl -q -fsS --noproxy '*' --max-time 5 "$state" 2>/dev/null) || stop state

ready=true
for record in maintenance.json reload.json; do
  if [ -e "$root/var/pochi/$record" ] || [ -L "$root/var/pochi/$record" ]; then ready=false; fi
done
binary=$(shasum -a 256 "$root/usr/local/bin/pochi" 2>/dev/null | cut -c 1-64)

printf '%s' "$snapshot" | jq -c --arg r "$runner" --arg binary "$binary" --argjson ready "$ready" \
  --argjson hooks "$seen" --argjson now "$(date +%s)" '
  def text($re): if type == "string" and test($re) then . else null end;
  def time: (fromdateiso8601? // null);
  {
    v: 1,
    observedAt: $now,
    machine: (.machine.id | text("\\A[a-z0-9-]{1,64}\\z")),
    version: (.agent.version | text("\\A[0-9]+\\.[0-9]+\\.[0-9]+\\z")),
    agentStartedAt: (.agent.startedAt | time),
    sync: {status: (.sync.status | text("\\A(ok|syncing|error)\\z")), checkedAt: (.sync.checkedAt | time)},
    ready: ($ready and ([.runners[]? | select(.name == $r and (.status == "idle" or .status == "busy"))] | length) == 1),
    binary: ($binary | text("\\A[a-f0-9]{64}\\z")),
    hooks: $hooks
  }' 2>/dev/null || stop state
