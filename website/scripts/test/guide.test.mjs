import { test } from "node:test";
import assert from "node:assert/strict";
import { guideNames, latestTag, setupCommand } from "../lib/guide.mjs";

const GH = "https://github.com/shinyaoguri/pochi";

test("最も新しい vX.Y.Z のタグを選ぶ (文字列の順ではなく版の順)", () => {
  assert.equal(latestTag(["v0.2.1", "v0.10.0", "v0.9.9", ""]), "v0.10.0");
  assert.equal(latestTag(["v1.0.0-rc.1", "v0.3.0", "nightly", "0.4.0"]), "v0.3.0", "SemVer の正式版の形だけ");
  assert.equal(latestTag([]), null);
});

test("取り込むページは docs/guide/ 直下の Markdown から、開発者向けを除いたもの", () => {
  assert.deepEqual(
    guideNames([
      "docs/guide/install.md",
      "docs/guide/real-machine-check.md",
      "docs/guide/img/a.png",
      "docs/guide/README",
      "",
    ]),
    ["install"],
  );
});

const line = `curl -fsSL -o pochi-setup.sh ${GH}/releases/latest/download/setup.sh && sh pochi-setup.sh --org <org>`;
const block = (command) => ["```bash", command, "```"].join("\n");

test("導入ガイドの 1 行だけを取り出し、取得先を公開タグに固定する", () => {
  assert.equal(
    setupCommand("説明\n" + block(line) + "\n別の手順", "v1.2.3"),
    line.replace("latest/download", "download/v1.2.3"),
  );
});

test("手順の欠落・重複・取得先の変更・追加の操作を見逃さない", () => {
  for (const md of [
    "",
    line,
    block(line) + "\n" + block(line),
    block(line.replace(GH, "https://example.org")),
    block(line + " && echo x"),
    block(line + "\necho x"),
  ]) {
    assert.throws(() => setupCommand(md, "v1.2.3"), /install.md/);
  }
});
