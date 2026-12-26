#!/usr/bin/env bash
# 一時的な検査 (main には入れない): 起動しない版からの自動の巻き戻しと、#404 の起こし直しを、使い捨ての macOS で確かめる。
# 元の版 0.90.0 -> 動く版 0.90.1 -> 起動しない版 0.90.2 の順に、エージェント自身に更新を要求させる。
set -euo pipefail
[ "${GITHUB_ACTIONS:-}" = true ] && [ "${RUNNER_ENVIRONMENT:-}" = github-hosted ] || { echo "GitHub の使い捨て環境でだけ動かす" >&2; exit 1; }
T="$RUNNER_TEMP/rollback"; S="$T/serve"; LOGS=/Library/Logs/pochi
JOB=system/io.github.shinyaoguri.pochi.update
mkdir -p "$T" "$S/repos/shinyaoguri/pochi/releases/tags"
fails=0
check() { if [ "$2" = "$3" ]; then echo "PASS $1: $2"; else echo "FAIL $1: got '$2' want '$3'"; fails=$((fails+1)); fi; }
state() { curl -fsS -m 3 http://127.0.0.1:27624/v1/state; }
res() { jq -r "$1" "$LOGS/update-result.json" 2>/dev/null || true; }
job() { sudo launchctl print "$JOB" | grep -E 'runs =|last exit|job state|properties =' || true; }
dump() {
  echo "--- update.log"; sudo cat "$LOGS/update.log" || true
  echo "--- agent.log"; sudo tail -80 "$LOGS/agent.log" || true
  echo "--- server"; cat "$T/server.log" || true
  echo "--- launch constraint"; sudo log show --last 45m --style compact --predicate 'eventMessage CONTAINS "Launch Constraint Violation" AND eventMessage CONTAINS "pochi"' | tail -30 || true
}
trap dump EXIT

echo "== 1. 3 つの版を作る"; sw_vers
ssh-keygen -q -t ed25519 -N "" -C pochi-rollback-test -f "$T/key"
perl -pi -e 's#https://api\.github\.com#http://127.0.0.1:18080# if /DefaultAPIBaseURL = /' internal/dist/dist.go
printf 'pochi-release namespaces="pochi-release" %s\n' "$(cat "$T/key.pub")" > internal/dist/allowed_signers
build() { # 版。配布物を $S/<版>/ に置き、偽のリリース情報を書く
  ./scripts/build-release.sh "$1" >/dev/null
  RELEASE_SIGNING_KEY="$(cat "$T/key")" ./scripts/sign-release.sh
  cp -R dist "$S/$1"
  python3 - "$S" "$1" <<'P'
import json, os, sys
s, v = sys.argv[1:]
n = ["pochi-macos-arm64.tar.gz", "SHA256SUMS", "SHA256SUMS.sig"]
json.dump({"tag_name": "v" + v, "assets": [{"name": x, "size": os.path.getsize(f"{s}/{v}/{x}"), "browser_download_url": f"http://127.0.0.1:18080/{v}/{x}"} for x in n]},
          open(f"{s}/repos/shinyaoguri/pochi/releases/tags/v{v}", "w"))
P
}
build 0.90.0; build 0.90.1
perl -pi -e '$_ .= "\tfmt.Fprintln(stderr, \"rollback test\")\n\tos.Exit(1)\n" if /^func runAgent\(/' cmd/pochi/agent.go
build 0.90.2
git diff --stat
mkdir "$T/base"; tar -xzf "$S/0.90.0/pochi-macos-arm64.tar.gz" -C "$T/base"
(cd "$S" && exec python3 -m http.server 18080 --bind 127.0.0.1) >"$T/server.log" 2>&1 &

echo "== 2. 元の版を置き、エージェントと更新ジョブを登録する"
ls -ld /usr/local /usr/local/bin
sudo mkdir -p /usr/local/bin; sudo chown root:wheel /usr/local /usr/local/bin; sudo chmod 755 /usr/local /usr/local/bin
sudo "$T/base/pochi" install
sudo /usr/local/bin/pochi service install agent
for _ in $(seq 60); do state >/dev/null 2>&1 && break; sleep 1; done
check "元の版" "$(state | jq -r .agent.version)" 0.90.0

pin() { # 版 と 40 桁の目印。同期が保存した設定 (last-known-good) の形で置き、エージェントに読み直させる
  local d="/var/pochi/config/revisions/$2"
  printf 'version: 1\nid: rollback-test\ngithub:\n  app_id: 1\nupdate:\n  version: v%s\nrunners: []\n' "$1" > "$T/pochi.yaml"
  sudo mkdir -p "$d"; sudo cp "$T/pochi.yaml" "$d/pochi.yaml"; echo "$2" | sudo tee /var/pochi/config/current >/dev/null
  sudo chown -R _pochi:_pochi /var/pochi/config
  sudo launchctl kickstart -k system/io.github.shinyaoguri.pochi.agent
}
echo '{"version":1,"id":"rollback-test","org":"example-org","app":{"id":1},"config_repo":{"owner":"example-org","repo":"pochi-config-rollback-test","branch":"main"}}' | sudo tee /var/pochi/machine.json >/dev/null
sudo chmod 644 /var/pochi/machine.json
settle() { # 対象の版の結果が出るまで待つ (最長 6 分)
  for _ in $(seq 360); do [ "$(res .target)" = "$1" ] && [ "$(res .outcome)" != running ] && return; sleep 1; done
  echo "時間切れ: v$1 の結果が出ない"; }

echo "== 3. 動く版 0.90.1 へ"; date -u
pin 0.90.1 1111111111111111111111111111111111111111
settle 0.90.1; cat "$LOGS/update-result.json"; echo; job
check "動く版の結果" "$(res .outcome)" applied
check "動く版の版" "$(state | jq -r .agent.version)" 0.90.1
good="$(shasum -a 256 /usr/local/bin/pochi | cut -d' ' -f1)"

echo "== 4. 起動しない版 0.90.2 へ (置き換えの直後の更新なので、#404 の拒否も起きる見込み)"; date -u
pin 0.90.2 2222222222222222222222222222222222222222
t0="$(date +%s)"
settle 0.90.2; cat "$LOGS/update-result.json"; echo; job
echo "設定を変えてから結果まで $(( $(date +%s) - t0 )) 秒"
check "結果" "$(res '[.target,.from,.outcome,.reason,.attempts]|join(" ")')" "0.90.2 0.90.1 failed rolled-back 1"
check "戻った版 (置き場)" "$(pochi --version)" "pochi 0.90.1"
check "戻った版 (エージェント)" "$(state | jq -r .agent.version)" 0.90.1
check "戻った版の SHA-256" "$(shasum -a 256 /usr/local/bin/pochi | cut -d' ' -f1)" "$good"
for f in /usr/local/bin/pochi.new "$LOGS/install-pending"; do check "残り物 $f" "$([ -e "$f" ] && echo ある || echo ない)" ない; done

echo "== 5. 10 分待ち、同じ版を要求し直さないこと"
sleep 600
state | jq .agent.update
check "様子" "$(state | jq -r .agent.update.status)" held
check "0.90.2 の照会の回数" "$(grep -c 'GET /repos/shinyaoguri/pochi/releases/tags/v0.90.2 ' "$T/server.log")" 1
check "結果が変わらない" "$(res '[.target,.outcome,.reason,.attempts]|join(" ")')" "0.90.2 failed rolled-back 1"
check "戻した版が動き続ける" "$(state | jq -r .agent.version)" 0.90.1

echo "== 6. #404: 巻き戻しで置き換わった直後の起動を、手で要求して見る (同じ版なので置き換わらない)"
job; rc=0; sudo pochi update start v0.90.1 || rc=$?; job
check "update start の終了コード" "$rc" 0
echo "失敗 $fails 件"; [ "$fails" = 0 ]
