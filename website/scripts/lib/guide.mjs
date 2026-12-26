// 公開版のガイドを参照するための情報 (docs/decisions/0043)。
export const REPO = "shinyaoguri/pochi";
const GH = `https://github.com/${REPO}`;

// 取り込まないページ (開発者の実機確認で、使う人向けではない)
export const EXCLUDED = new Set(["real-machine-check"]);

const SEMVER = /^v(\d+)\.(\d+)\.(\d+)$/;

// latestTag は、vX.Y.Z の形のタグのうち最も新しいものを返す (無ければ null)。
// 先行版のタグも含むので、公開中の最新版とは限らない (docs/decisions/0333)。網の無い手元でだけ使う。
export function latestTag(tags) {
  let best = null;
  let bestKey = null;
  for (const t of tags) {
    const m = SEMVER.exec(t.trim());
    if (!m) continue;
    const key = m.slice(1).map(Number);
    if (!bestKey || compare(key, bestKey) > 0) {
      best = t.trim();
      bestKey = key;
    }
  }
  return best;
}

function compare(a, b) {
  for (let i = 0; i < 3; i++) if (a[i] !== b[i]) return a[i] - b[i];
  return 0;
}

// publishedTag は、公開中の最新版 (下書きと先行版を除く) のタグを GitHub に聞く。
export async function publishedTag(fetcher = fetch, token = process.env.GITHUB_TOKEN) {
  const headers = { accept: "application/vnd.github+json", "user-agent": "pochi-website" };
  if (token) headers.authorization = `Bearer ${token}`;
  const res = await fetcher(`https://api.github.com/repos/${REPO}/releases/latest`, { headers });
  if (!res.ok) throw new Error(`公開中の最新版を調べられませんでした: HTTP ${res.status}`);
  return (await res.json()).tag_name;
}

export function guideNames(files) {
  return files
    .map((f) => /^docs\/guide\/([a-z0-9-]+)\.md$/.exec(f)?.[1])
    .filter((n) => n && !EXCLUDED.has(n));
}

// ガイドの取得先や実行内容が変わった場合はコピー機能を見直してから公開する。
export function setupCommand(markdown, tag) {
  const source = `${GH}/releases/latest/download/setup.sh`;
  const expected = `curl -fsSL -o pochi-setup.sh ${source} && sh pochi-setup.sh --org <org>`;
  const commands = [...markdown.matchAll(/^```bash\r?\n(.+)\r?\n```\r?$/gm)]
    .map((match) => match[1])
    .filter((line) => line.includes("pochi-setup.sh"));
  if (commands.length !== 1 || commands[0] !== expected) {
    throw new Error(`${tag} の docs/guide/install.md の導入コマンドを確認してください`);
  }
  return commands[0].replace("latest/download", `download/${tag}`);
}
