#!/usr/bin/env bash
# 先行検査で見つかった異常を、使い捨ての Linux で再現する (docs/decisions/0067)。
# 2 つの版をタグ (か、コミット) からビルドし、本物の job hook と `pochi job-clean` を、検査と同じ順に動かす。
#
#   POCHI_REPRODUCE=disposable reproduce.sh <hooks|residue> <正常版> <対象版>
#
# 受け取るのは台帳にある異常コードと版だけで、報告の文章は読まない。GitHub・ランナー・実機には触れない。
# ただし、実物と同じ置き場 (/var/pochi) とユーザー (_pochirunner) を作るので、使い捨ての環境の root でだけ動かす。
#
# 標準出力: 結果の 1 行の JSON。終了コード: 0 再現した / 1 再現しない / 2 判定できない
set -euo pipefail

fail() { echo "probe reproduce $1" >&2; exit 2; }

code=${1:-} baseline=${2:-} target=${3:-}
[[ $# = 3 && $code =~ ^(hooks|residue)$ ]] || fail arguments
for v in "$baseline" "$target"; do
  [[ $v =~ ^[0-9]+\.[0-9]+\.[0-9]+$ || $v =~ ^[0-9a-f]{40}$ || $v =~ ^[0-9a-f]{64}$ ]] || fail arguments
done
[[ $baseline != "$target" ]] || fail arguments

user=_pochirunner
name=reproduce-1
# テストだけが使う差し替え。置き場を一時ディレクトリに向け、ユーザーを替えずに動かす
root=${POCHI_REPRODUCE_TEST_ROOT:-/var/pochi}
if [[ $root = /var/pochi ]]; then
  [[ ${POCHI_REPRODUCE:-} = disposable && $(uname -s) = Linux && $(id -u) = 0 ]] || fail environment
  # 本物の pochi がある所では動かさない
  if [[ -e $root ]] || id "$user" >/dev/null 2>&1; then fail environment; fi
fi

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
work=$(mktemp -d)
created=
# shellcheck disable=SC2317  # trap から呼ぶ
cleanup() {
  rm -rf "$work"
  if [[ -n $created ]]; then rm -rf "$root"; userdel "$user" 2>/dev/null || true; fi
}
trap cleanup EXIT

build() { # <版> <置き先>
  local ref=$1
  if [[ $ref = *.* ]]; then ref=refs/tags/v$ref; fi
  ref=$(git -C "$repo" rev-parse --quiet --verify "$ref^{commit}") || fail version
  mkdir -p "$2/src"
  git -C "$repo" archive "$ref" | tar -x -C "$2/src" || fail version
  (cd "$2/src" && CGO_ENABLED=0 go build -o "$2/pochi" ./cmd/pochi) >&2 || fail build
}
build "$baseline" "$work/baseline"
build "$target" "$work/target"
chmod 755 "$work" "$work/baseline" "$work/target"

if [[ $root = /var/pochi ]]; then
  created=1
  useradd --system --no-create-home --shell /usr/sbin/nologin "$user"
  as_runner() { setpriv --reuid "$user" --regid "$user" --clear-groups "$@"; }
else
  as_runner() { "$@"; }
fi

area=$root/jobs/$name
runner=$root/runners/$name
inbox=$root/inbox

hook() { # <hook を取り出す版> <pochi の版> <started|completed> <run>
  # internal/jobhook の render と同じ形。hook は /bin/sh で動く
  {
    printf "POCHI_JOBHOOK_KIND='%s'\nPOCHI_JOBHOOK_INBOX='%s'\nPOCHI_JOBHOOK_CLEANER='%s'\n" "$3" "$inbox" "$work/$2/pochi"
    cat "$work/$1/src/internal/jobhook/hook.sh"
  } >"$work/hook.sh"
  chmod 644 "$work/hook.sh"
  as_runner env -i PATH=/usr/bin:/bin HOME="$area/home" TMPDIR="$area/tmp" RUNNER_NAME="$name" \
    GITHUB_WORKSPACE="$runner/_work/repo/repo" GITHUB_REPOSITORY=example/repo GITHUB_RUN_ID="$4" GITHUB_RUN_ATTEMPT=1 \
    /bin/sh "$work/hook.sh" >&2
}

# 続けて 2 つのジョブを受けたことにして、ok・hooks・residue・error (開始の hook が止めた) のどれかを出す
observe() { # <hook の版> <pochi の版>
  rm -rf "$root/jobs" "$root/runners" "$inbox"
  mkdir -p "$area/home/Documents" "$area/home/Library" "$area/tmp" "$runner/_work/repo/repo" "$inbox"
  printf '{"version":1,"name":"%s","scope":"org:example","dir":"%s","runnerVersion":"0.0.0"}\n' "$name" "$runner" >"$runner/.pochi-runner.json"
  if [[ -n $created ]]; then chown -R "$user:$user" "$root"; chmod 700 "$area" "$area/home" "$area/tmp"; fi

  hook "$1" "$2" started 1 || { echo error; return; }
  as_runner mkdir -p "$runner/_work/repo/repo"
  as_runner touch "$area/home/mark" "$area/tmp/mark" "$runner/_work/repo/repo/mark"
  hook "$1" "$2" completed 1 || { echo error; return; }
  as_runner mkdir -p "$runner/_work/repo/repo"
  hook "$1" "$2" started 2 || { echo error; return; }
  local left=
  if [[ -e $area/home/mark || -e $area/tmp/mark || -e $runner/_work/repo/repo/mark ]]; then left=1; fi
  hook "$1" "$2" completed 2 || { echo error; return; }

  local kind run
  for run in 1 2; do
    for kind in started completed; do
      if [[ $(grep -c "\"kind\":\"$kind\".*\"runId\":\"$run\"" "$inbox/$name.jsonl" 2>/dev/null) != 1 ]]; then echo hooks; return; fi
    done
  done
  if [[ -n $left ]]; then echo residue; else echo ok; fi
}

before=$(observe baseline baseline)
# 自動更新は本体だけを替え、置いてある hook は正常版のまま残る
updated=$(observe baseline target)
# sudo pochi setup は hook も対象版に置き直す
installed=$(observe target target)

result=unreproduced status=1
if [[ $before != ok || $updated = error || $installed = error ]]; then
  result=unknown status=2
elif [[ $updated = "$code" || $installed = "$code" ]]; then
  result=reproduced status=0
fi
printf '{"code":"%s","result":"%s","baseline":"%s","updated":"%s","installed":"%s"}\n' "$code" "$result" "$before" "$updated" "$installed"
exit $status
