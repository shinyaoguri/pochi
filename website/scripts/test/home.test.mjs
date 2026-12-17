import assert from "node:assert/strict";
import test from "node:test";
import { organization } from "../../src/lib/organization.ts";
import { estimate, maxRuns, runnerExample } from "../../src/lib/home.ts";

test("標準 macOS を毎回 10 分使うとき、無料枠をまたぐ 1 回を正しく扱う", () => {
  assert.equal(maxRuns, 19);
  assert.deepEqual(estimate(19), { minutes: 190, total: "11.78", extra: "0.00" });
  assert.deepEqual(estimate(20), { minutes: 200, total: "12.40", extra: "0.40" });
  assert.deepEqual(estimate(50), { minutes: 500, total: "31.00", extra: "19.00" });
});

test("実行しないときはゼロ、負数・端数を回数として扱わない", () => {
  assert.deepEqual(estimate(0), { minutes: 0, total: "0.00", extra: "0.00" });
  for (const n of [-1, 1.5, NaN]) assert.throws(() => estimate(n), RangeError);
});

test("独立したジョブ 2 つの例では 1 枠だとビルドが待ち、2 枠だと並列実行", () => {
  assert.deepEqual(runnerExample(1), { status: "順番待ち", runner: "—" });
  assert.deepEqual(runnerExample(2), { status: "実行中", runner: "mac-mini-2" });
  assert.throws(() => runnerExample(0), RangeError);
});

test("Organization はコマンドに安全に渡せる名前だけを使う", () => {
  assert.equal(organization(" my-Org2 "), "my-Org2");
  assert.equal(organization("a".repeat(39)), "a".repeat(39));
  for (const invalid of [
    "",
    "-org",
    "a--b",
    "org-",
    "a".repeat(40),
    "a b",
    "org;id",
    "org\nid",
    "$(id)",
    "org/repo",
  ]) {
    assert.equal(organization(invalid), null);
  }
});
