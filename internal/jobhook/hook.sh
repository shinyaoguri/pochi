#!/bin/sh
# actions/runner の job hook (docs/decisions/0007・0018・0040)。ジョブの開始時と終了時にランナーから呼ばれ、
# GITHUB_* の値を 1 行の JSON にしてエージェントの受け口へ追記し、そのあとジョブの作業領域を片付ける (pochi job-clean)。
#
# このファイルは本体だけで、pochi (internal/jobhook の Install) が先頭に次の 3 つの代入を足して配置する。
#   POCHI_JOBHOOK_KIND     started か completed
#   POCHI_JOBHOOK_INBOX    受け口のディレクトリの絶対パス
#   POCHI_JOBHOOK_CLEANER  片付けに呼ぶ pochi の絶対パス。空なら片付けない
#
# 守ること:
#   - 受け口への追記を先に行う。片付けがどうなっても、状態の通知は今までどおり届く
#   - 開始 hook は、片付けられなかったときだけ 0 以外で終える。そのジョブのステップを始めさせない (docs/decisions/0040)。
#     ほかは必ず exit 0 で終える。hook の失敗はジョブの失敗になる。受け口に書けないときは黙って諦める
#   - うまくいったときは、pochi job-clean の所要時間の ::debug:: の 1 行 (デバッグログを有効にしたときだけ見える) のほかは何も出力しない。
#     hook の出力はジョブのログに載る。片付けられなかったときだけ、原因と直し方を出す
#   - /bin/sh と POSIX の標準コマンドだけで動く (macOS にも Linux にも jq は無い)

# ランナーは bash -e (無ければ sh -e) で呼ぶので、途中の失敗で止まらないようにする
set +e
status=0
trap 'exit $status' EXIT

# 値をバイト列として扱う。UTF-8 として壊れた値でも sed・tr が止まらない
LC_ALL=C
export LC_ALL

# ジョブが PATH に足したものより、標準のコマンドを先に使う
PATH=/usr/bin:/bin:$PATH
export PATH

# 受け口のファイルは、グループ (ランナーのグループ。メンバーはエージェントのユーザー) が読み書きでき、
# ほかのユーザーからは読めない形 (0660) で作る。hook はジョブのユーザー、受け口を読んで回すのはエージェントのユーザー
# (docs/decisions/0036)。ファイルのグループは、受け口のディレクトリのものを継ぐ
umask 007

# 受け口がこの大きさ (512 バイト単位。8 MiB) を超えていたら書かない。
# 読み終えた分はエージェントが片付けるので、ここまで育つのはエージェントが長く止まっているときだけ
max_blocks=16384

# json_string は値を JSON の文字列 (引用符つき) にして出力する。
# 制御文字 (改行・タブなど) は空白に置き換え、バックスラッシュと引用符はエスケープする。
json_string() {
  case $1 in
    *[!A-Za-z0-9._/@:+\ -]*)
      # 改行も 1 文字として渡るよう、tr を先に通してから sed にかける
      escaped=$(printf '%s' "$1" | tr '\000-\037' '[ *]' | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g')
      printf '"%s"' "$escaped"
      ;;
    *)
      # エスケープの要らない値は、プロセスを起こさずにそのまま出す
      printf '"%s"' "$1"
      ;;
  esac
}

main() {
  [ -n "${POCHI_JOBHOOK_INBOX:-}" ] || return 0

  # 書き先はランナーのインスタンスごとに分ける。1 つのランナーは hook を 1 つずつ順に走らせるので、
  # 1 つのファイルへ同時に書く hook は無く、行が混ざることも失われることもない (docs/decisions/0018)。
  # ファイル名に使えない名前 (ランナー名に許されない文字・空) のときだけ、共用の名前に落とす
  runner=${RUNNER_NAME:-}
  case $runner in
    "" | *[!A-Za-z0-9._-]*) runner=_ ;;
  esac
  # 受け口のディレクトリはエージェントが作る。無ければ下の追記が失敗するだけで、ここでは作らない
  inbox=$POCHI_JOBHOOK_INBOX/$runner.jsonl
  [ -z "$(find "$inbox" -prune -size +"$max_blocks" 2>/dev/null)" ] || return 0

  at=$(date -u +%Y-%m-%dT%H:%M:%SZ)
  # actor・event・ref の出どころは docs/design/state-protocol.md の「誰のジョブか」
  actor=${GITHUB_TRIGGERING_ACTOR:-${GITHUB_ACTOR:-}}
  ref=${GITHUB_HEAD_REF:-${GITHUB_REF_NAME:-}}

  # キーは internal/jobhook の読み取り側と docs/decisions/0018 の表に合わせる
  line=$(
    printf '{"v":1'
    printf ',"kind":%s' "$(json_string "${POCHI_JOBHOOK_KIND:-}")"
    printf ',"at":%s' "$(json_string "$at")"
    printf ',"runner":%s' "$(json_string "${RUNNER_NAME:-}")"
    printf ',"repo":%s' "$(json_string "${GITHUB_REPOSITORY:-}")"
    printf ',"workflow":%s' "$(json_string "${GITHUB_WORKFLOW:-}")"
    printf ',"runId":%s' "$(json_string "${GITHUB_RUN_ID:-}")"
    printf ',"runAttempt":%s' "$(json_string "${GITHUB_RUN_ATTEMPT:-}")"
    printf ',"jobKey":%s' "$(json_string "${GITHUB_JOB:-}")"
    printf ',"actor":%s' "$(json_string "$actor")"
    printf ',"event":%s' "$(json_string "${GITHUB_EVENT_NAME:-}")"
    printf ',"ref":%s' "$(json_string "$ref")"
    printf ',"sha":%s' "$(json_string "${GITHUB_SHA:-}")"
    printf '}'
  )

  { printf '%s\n' "$line" >>"$inbox"; } 2>/dev/null
  return 0
}

# clean は、ジョブの作業領域と作業ディレクトリを初期状態に戻す (pochi job-clean。docs/decisions/0040)。
# 開始 hook で片付けられなければ status を 1 にする。終了 hook では、片付けられなくても成功したジョブを失敗にしない
# (次のジョブの開始 hook がやり直す)。
clean() {
  [ -n "${POCHI_JOBHOOK_CLEANER:-}" ] || return 0
  case ${POCHI_JOBHOOK_KIND:-} in
    started) level=error ;;
    completed) level=warning ;;
    *) return 0 ;;
  esac
  if [ ! -x "$POCHI_JOBHOOK_CLEANER" ]; then
    printf '::%s::pochi (%s) が無いので、ジョブの作業領域を片付けられません。この Mac の管理者が sudo pochi setup をやり直してください\n' \
      "$level" "$POCHI_JOBHOOK_CLEANER"
  else
    # 出力 (うまくいけば ::debug:: の 1 行だけ) は、そのままジョブのログに載せる
    "$POCHI_JOBHOOK_CLEANER" job-clean "$POCHI_JOBHOOK_KIND" </dev/null 2>&1
    code=$?
    [ "$code" -ne 0 ] || return 0
    # 2 は使い方の誤り。job-clean を知らない古い pochi に戻したときもここに来る
    if [ "$code" -eq 2 ]; then
      printf '::%s::hook と pochi (%s) の版が合っていません。この Mac の管理者が sudo pochi setup をやり直してください\n' \
        "$level" "$POCHI_JOBHOOK_CLEANER"
    fi
  fi
  [ "$level" = warning ] || status=1
  return 0
}

main
clean
exit $status
