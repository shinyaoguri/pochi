// Website の起動条件と、Release の公開判定を実際のワークフローから確かめる。
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { test } from "node:test";

const read = name => readFileSync(new URL(`../../.github/workflows/${name}.yml`, import.meta.url), "utf8");
const website = read("website");
const release = read("release");
const job = name => website.split(`\n  ${name}:\n`)[1]?.split(/^  [\w-]+:$/m)[0] ?? "";

test("Website は main の Release 完了を受け、日次実行はしない", () => {
  assert.match(release, /^name: Release$/m);
  assert.match(release, /^  publish:\n(?:    .*\n)*?    if: \$\{\{ !inputs\.dry_run \}\}/m);
  assert.match(website, /workflow_run:\s+workflows: \[Release\]\s+types: \[completed\]\s+branches: \[main\]/);
  assert.doesNotMatch(website, /^  schedule:|cron:/m);
  const check = job("release");
  for (const condition of [
    "github.event_name == 'workflow_run'",
    "github.event.workflow_run.event == 'workflow_dispatch'",
    "github.event.workflow_run.conclusion == 'success'",
    "github.event.workflow_run.head_repository.full_name == github.repository",
  ]) assert.ok(check.includes(condition), condition);
  assert.match(check, /permissions:\s+actions: read/);
  assert.doesNotMatch(check, /uses:|write|secrets\./);
  assert.match(check, /RUN_ID: \$\{\{ github.event.workflow_run.id \}\}/);
  assert.match(check, /ATTEMPT: \$\{\{ github.event.workflow_run.run_attempt \}\}/);
  assert.match(check, /working-directory: \./);
});

// gh だけを差し替え、ジョブの取得元とシェルの分岐を確認する。
function checkRelease(result) {
  const script = job("release").split("        run: |\n")[1];
  assert.ok(script, "Release の公開判定が無い");
  const mock = `GITHUB_OUTPUT=$(mktemp)
  trap 'cat "$GITHUB_OUTPUT"; rm -f "$GITHUB_OUTPUT"' EXIT
  gh() {
    [[ "$1" == api && "$2" == "repos/example/pochi/actions/runs/42/attempts/3/jobs" ]] || return 2
    [[ "$3" == --jq && "$4" == '.jobs[] | select(.name == "publish") | .conclusion' ]] || return 2
    [[ "$RESULT" != error ]] || return 1
    printf '%s\\n' "$RESULT"
  }`;
  return spawnSync("bash", ["-eo", "pipefail", "-c", mock + "\n" + script], {
    encoding: "utf8",
    env: { PATH: process.env.PATH, GITHUB_REPOSITORY: "example/pochi", RUN_ID: "42", ATTEMPT: "3", RESULT: result },
  });
}

test("正式公開だけがビルドを許可し、dry-run では終了する", () => {
  for (const [status, expected] of [["success", "true"], ["skipped", "false"]]) {
    const r = checkRelease(status);
    assert.equal(r.status, 0, r.stderr);
    assert.equal(r.stdout.trim(), "published=" + expected);
  }
});

test("照会失敗・欠落・重複・失敗・キャンセルでは公開を許可しない", () => {
  for (const status of ["error", "", "success\nsuccess", "failure", "cancelled"]) {
    const r = checkRelease(status);
    assert.notEqual(r.status, 0, status);
    assert.doesNotMatch(r.stdout, /published=true/);
  }
});

test("従来の PR・main・手動実行を保ち、判定を通ったビルドだけを公開する", () => {
  assert.match(website, /^  workflow_dispatch:$/m);
  assert.match(website, /^  pull_request:\s+paths:/m);
  assert.match(website, /^  push:\s+branches: \[main\]\s+paths:/m);
  for (const path of ["website/**", "renderer/**", ".github/workflows/website.yml"]) {
    assert.equal(website.split("- " + path + "\n").length - 1, 2);
  }
  const build = job("build");
  assert.match(build, /needs: release/);
  assert.match(build, /!cancelled\(\) &&\s*\(github.event_name != 'workflow_run' \|\|\s*\(needs.release.result == 'success' && needs.release.outputs.published == 'true'\)\)/);
  assert.match(build, /concurrency:/);
  assert.match(build, /fetch-tags: true/);
  assert.doesNotMatch(build, /workflow_run\.head_sha|download-artifact/);
  const deploy = job("deploy");
  assert.match(deploy, /needs: build/);
  assert.match(deploy, /!cancelled\(\) && needs.build.result == 'success'/);
  assert.match(deploy, /github.ref == 'refs\/heads\/main' &&\s*github.event_name != 'pull_request' && vars.WEBSITE_DEPLOY == 'true'/);
});
