// サイトの共通の値。版とページの一覧は scripts/import-guide.mjs が公開中の最新版のタグから作る (生成物)。
import release from "../generated/release.json";

export { release };

// 配る URL の根 (/pochi/)。astro.config.mjs の base から決まる
export const BASE = import.meta.env.BASE_URL.replace(/\/?$/, "/");

export const REPO_URL = `https://github.com/${release.repo}`;
export const RELEASE_URL = `${REPO_URL}/releases/tag/${release.tag}`;

export const hasGuide = (name: string) => release.pages.some((p) => p.name === name);
export const guideURL = (name: string, hash = "") => `${BASE}guide/${name}/${hash}`;
export const guideTitle = (name: string) => release.pages.find((p) => p.name === name)?.title ?? name;

// pochi のガイドがまだその版に無いときの代わり (GitHub のドキュメント)
export const GITHUB_DOCS = {
  useInWorkflow: "https://docs.github.com/ja/actions/how-tos/manage-runners/self-hosted-runners/use-in-a-workflow",
  manageAccess: "https://docs.github.com/ja/actions/how-tos/manage-runners/self-hosted-runners/manage-access",
};
