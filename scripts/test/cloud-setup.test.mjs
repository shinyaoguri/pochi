// scripts/cloud-setup.sh を、偽の uname・apt-get・curl・go で動かす。網にもこの環境の道具にも触れない。
import { test } from "node:test";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, mkdirSync, readFileSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

const script = fileURLToPath(new URL("../cloud-setup.sh", import.meta.url));

// installed は既に入っている道具、failing は失敗させるコマンド。calls は呼ばれたコマンドの記録
function run(t, { os = "Linux", arch = "x86_64", installed = [], failing = [] } = {}) {
  const dir = mkdtempSync(join(tmpdir(), "cloud-setup-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const bin = join(dir, "bin");
  const log = join(dir, "calls");
  mkdirSync(bin);
  const fake = (name, body) => writeFileSync(join(bin, name), `#!/bin/sh\n${body}\n`, { mode: 0o755 });
  fake("uname", `[ "$1" = -s ] && echo ${os} || echo ${arch}`);
  fake("timeout", 'shift; exec "$@"');
  for (const name of ["apt-get", "curl", "go"]) {
    fake(name, `echo "${name} $*" >> "${log}"; exit ${failing.includes(name) ? 1 : 0}`);
  }
  for (const name of installed) fake(name, "exit 0");
  // この環境に入っている shellcheck や actionlint を拾わないよう、要るコマンドだけを並べる
  for (const name of ["bash", "dirname", "mktemp", "rm", "cut"]) {
    const found = ["/bin", "/usr/bin"].map((d) => join(d, name)).find(existsSync);
    symlinkSync(found, join(bin, name));
  }
  const result = spawnSync(join(bin, "bash"), [script, join(dir, "dest")], {
    env: { PATH: bin, TMPDIR: dir },
    encoding: "utf8",
    timeout: 10000,
  });
  assert.ifError(result.error);
  return { ...result, calls: existsSync(log) ? readFileSync(log, "utf8") : "" };
}

for (const env of [{ os: "Darwin", arch: "arm64" }, { arch: "aarch64" }]) {
  test(`cloud-setup: ${env.os ?? "Linux"}/${env.arch} では何もせずに 2 で止まる`, (t) => {
    const r = run(t, env);
    assert.equal(r.status, 2, r.stderr);
    assert.equal(r.calls, "");
  });
}

test("cloud-setup: 入っている道具は入れ直さず、Go だけを先に取る", (t) => {
  const r = run(t, { installed: ["shellcheck", "actionlint"] });
  assert.equal(r.status, 0, r.stderr);
  assert.equal(r.calls, "go version\n");
  assert.match(r.stdout, /OK: 道具が揃った/);
});

test("cloud-setup: shellcheck が無ければ apt で入れる", (t) => {
  const r = run(t, { installed: ["actionlint"] });
  assert.equal(r.status, 0, r.stderr);
  assert.match(r.calls, /^apt-get update\napt-get install -y shellcheck\n/);
  assert.match(r.stdout, /OK: 道具が揃った/);
});

test("cloud-setup: 失敗しても残りを続けて 0 で終わり、足りないものを示す", (t) => {
  const r = run(t, { failing: ["apt-get", "curl", "go"] });
  assert.equal(r.status, 0, r.stderr);
  assert.match(r.calls, /^go version$/m);
  for (const name of ["shellcheck", "actionlint", "go.mod の版の Go"]) assert.ok(r.stderr.includes(`  - ${name}\n`), r.stderr);
  assert.doesNotMatch(r.stdout, /OK: 道具が揃った/);
});
