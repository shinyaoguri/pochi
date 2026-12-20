// node scripts/release-advice.mjs で HEAD までの変更を試算する (ADR-0068)。
// 出力は人が読むためのもの。署名・公開・更新の判断には渡さない。
import { execFileSync } from "node:child_process";
import { pathToFileURL } from "node:url";
import { latestTag, nextTag } from "./release.mjs";

// パスは確認箇所を探すために使う。例えば hook を直しても入れ直しが要るとは限らない。
const checks = [
  ["署名・公開", /^(internal\/dist\/|scripts\/(sign-release|verify-release|build-release)\.sh$|scripts\/release(-github)?\.mjs$|\.github\/workflows\/release\.yml$)/],
  ["更新経路", /^(internal\/(dist|selfupdate|configsync)\/|cmd\/pochi\/(agent_update|update|install|install_verify|setup_fetch|display_user)\.go$|scripts\/setup\.sh$)/],
  ["手動移行", /^(internal\/(machine|service|envsetup)\/|cmd\/pochi\/(init|setup|install|service|maintenance|display_user)[_.])/],
  ["ランナーの入れ直し", /^(internal\/(jobhook|jobclean|runner|runnerenv|service|reconcile)\/|cmd\/pochi\/(runner|job_clean)[_.])/],
  ["互換性", /^(schema\/|internal\/(config|protocol|displaypack|jobhook)\/|renderer\/runtime\/|go\.(mod|sum)$|app\/Package\.swift$)/],
  ["メニューバー", /^(app\/|cmd\/pochi\/menubar.*\.go$|scripts\/build-menubar\.sh$)/],
  ["ブラウザ表示", /^(renderer\/|renderer\.go$)/],
];

function classify(path) {
  if (/^(docs|website|templates|renderer\/test|app\/Tests|scripts\/test)\//.test(path) ||
      /^(AGENTS|CLAUDE|CHANGELOG|CONTRIBUTING|README)\.md$/.test(path) ||
      /^((cmd\/pochi|internal)\/.+|renderer)_test\.go$/.test(path) ||
      /^(\.github\/workflows\/(ci|website|release-advice)\.yml|scripts\/release-advice\.mjs)$/.test(path)) return null;
  const reasons = checks.filter(([, pattern]) => pattern.test(path)).map(([reason]) => reason);
  if (reasons.length) return reasons;
  if (/^((cmd\/pochi|internal)\/.+\.go|renderer\.go)$/.test(path) || path.startsWith("internal/server/login/")) return [];
  return ["未分類のパス"];
}

function examine(sha, subject, paths) {
  const relevant = paths.map(classify).filter((result) => result !== null);
  const reasons = new Set(relevant.flat());
  if (!relevant.length) return { sha, count: 0, reasons: ["配布対象外"] };
  const match = /^([a-z]+)(?:\([a-z0-9,/-]+\))?(!)?: .+/.exec(subject);
  const minor = match?.[1] === "feat" || !!match?.[2];
  const fix = !minor && match?.[1] === "fix";
  const candidate = fix && reasons.size === 0;
  const uncertain = reasons.has("未分類のパス") || (!minor && !fix);
  if (minor) reasons.add(match[2] ? "互換性のない変更" : "機能追加");
  if (!minor && !fix) reasons.add("件名から版を判断できない");
  if (candidate) reasons.add("修正");
  return { sha, count: relevant.length, minor, uncertain, candidate, reasons: [...reasons] };
}

export function adviseRelease(cwd = process.cwd()) {
  const git = (...args) => execFileSync("git", args, { cwd, encoding: "utf8", stdio: "pipe" }).trimEnd();
  const head = git("rev-parse", "HEAD");
  const previous = latestTag(git("tag", "--list").split("\n"));
  const hold = (reason) => ({ head, previous, status: "review", next: null, changes: [], reason });
  if (git("rev-parse", "--is-shallow-repository") === "true") return hold("浅い履歴");
  if (!previous) return hold("比較元のタグなし");
  const base = "refs/tags/" + previous;
  const history = git("log", "--first-parent", "--format=%H%x00%P%x00%s", base + ".." + head)
    .split("\n").filter(Boolean).map((line) => line.split("\0"));
  // squash した直線の履歴だけで、各件名とそのコミットが変えたファイルを結び付ける。
  if (history.some(([, parent]) => !parent || parent.includes(" ")) ||
      (history.at(-1)?.[1] ?? head) !== git("rev-parse", base + "^{commit}")) {
    return hold("前のタグまでの履歴が一本道でない");
  }

  // 改名は削除と追加で両側を見る。完全に元に戻したパスは件名にかかわらず除く。
  const diff = (from, to) => git("diff", "--no-renames", "--name-only", "-z", from, to, "--").split("\0").filter(Boolean);
  const remaining = new Set(diff(base, head));
  const changes = history.map(([sha, parent, subject]) => {
    const paths = diff(parent, sha).filter((path) => remaining.has(path));
    return examine(sha, subject, paths);
  });
  const included = changes.filter((change) => change.count);
  const minor = included.some((change) => change.minor);
  const uncertain = included.some((change) => change.uncertain);
  const candidate = included.every((change) => change.candidate);
  const status = !included.length ? "skip" : candidate ? "candidate" : "review";
  const next = !included.length || (!minor && uncertain) ? null : nextTag(previous, minor ? "minor" : "patch");
  return { head, previous, status, next, changes };
}

const labels = { skip: "配布不要", candidate: "修正候補（互換性は未確認）", review: "要確認" };

export function formatAdvice({ head, previous, status, next, changes, reason }) {
  // 件名やパスは自由記述なので Markdown へ写さない。
  return [
    "## 次の版の試算",
    "",
    `比較元 \`${previous ?? "なし"}\` → 対象 \`${head}\``,
    "",
    `**${labels[status]}**　推奨版 ${next ?? (status === "skip" ? "なし" : "保留")}`,
    "",
    "自動公開は行いません。確認箇所はパスから推定したもので、移行や入れ直しの要否は差分で確認してください。",
    "",
    ...(reason ? [reason] : [
      "| コミット | 確認対象のファイル数 | 判断の根拠・確認箇所 |",
      "|---|---:|---|",
      ...changes.map(({ sha, count, reasons }) => `| \`${sha.slice(0, 12)}\` | ${count} | ${reasons.join("、")} |`),
    ]),
    "",
  ].join("\n");
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  process.stdout.write(formatAdvice(adviseRelease()));
}
