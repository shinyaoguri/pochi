// scripts/prepare-release.mjs が公開タグから作る。ガイドとインストーラーは同じ版を指す。
import release from "../generated/release.json";

export { release };
export const BASE = import.meta.env.BASE_URL.replace(/\/?$/, "/");
export const REPO_URL = `https://github.com/${release.repo}`;
export const RELEASE_URL = `${REPO_URL}/releases/tag/${release.tag}`;
export const GUIDES_URL = `${REPO_URL}/tree/${release.tag}/docs/guide`;
export const hasGuide = (name: string) => release.guides.includes(name);
export const guideURL = (name: string) => `${REPO_URL}/blob/${release.tag}/docs/guide/${name}.md`;
