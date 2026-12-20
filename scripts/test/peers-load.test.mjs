// 実際のビルドや待ち受けをせず、起動案内と EXIT 時の後片付けまで通す。
import { test } from "node:test";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

const script = fileURLToPath(new URL("../../scripts/peers-load.sh", import.meta.url));

function run(t, locale, { buildStatus = 0, unset = false } = {}) {
  const dir = mkdtempSync(join(tmpdir(), "peers-load-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  writeFileSync(join(dir, "go"), `#!/bin/sh
set -eu
[ "$1" = build ] && [ "$2" = -o ] || exit 2
[ "$BUILD_STATUS" = 0 ] || exit "$BUILD_STATUS"
cp /usr/bin/true "$3"
`, { mode: 0o755 });
  // macOS の /bin/sh は set -u の失敗時に EXIT トラップへ 0 を渡す場合がある。
  // テスト用のコピーに未定義変数の展開を差し込み、ロケールによらずこの経路を通す。
  const path = unset ? join(dir, "script.sh") : script;
  if (unset) writeFileSync(path, readFileSync(script, "utf8").replace('echo "エージェント ', 'echo "$UNSET_VAR '));
  const result = spawnSync("/bin/sh", [path, unset ? "0" : "1", "busy", "lottie"], {
    env: { PATH: dir + ":/usr/bin:/bin", TMPDIR: dir, LC_ALL: locale,
      BUILD_STATUS: String(buildStatus) },
    encoding: "utf8", timeout: 10000,
  });
  assert.ifError(result.error);
  assert.deepEqual(readdirSync(dir).sort(), unset ? ["go", "script.sh"] : ["go"]);
  return result;
}

for (const locale of ["C", "C.UTF-8"]) {
  test(`peers-load: ${locale} で起動案内まで進む`, t => {
    const r = run(t, locale);
    assert.equal(r.status, 0, r.stderr);
    assert.match(r.stdout, /仲間 1 台・busy・lottie/);
    assert.match(r.stdout, /^ブラウザで開く: http:\/\/127\.0\.0\.1:27800\/$/m);
    assert.match(r.stdout, /止めるときは Ctrl-C/);
  });
}

test("peers-load: 後片付けをしてもビルド失敗の終了コードを保つ", t => {
  const r = run(t, "C.UTF-8", { buildStatus: 42 });
  assert.equal(r.status, 42, r.stderr);
  assert.doesNotMatch(r.stdout, /起こしました/);
});

test("peers-load: 起動途中でシェルの展開が失敗しても成功扱いしない", t => {
  const r = run(t, "C", { unset: true });
  assert.match(r.stderr, /UNSET_VAR/);
  assert.notEqual(r.status, 0, r.stderr);
  assert.doesNotMatch(r.stdout, /起こしました/);
});
