// pochi の公式サイト (docs/decisions/0043)。GitHub Pages のプロジェクトサイトとして、サブパス /pochi/ で配る。
import { defineConfig } from "astro/config";
import starlight from "@astrojs/starlight";

export default defineConfig({
  site: "https://shinyaoguri.github.io",
  base: "/pochi",
  trailingSlash: "always",
  integrations: [
    starlight({
      title: "pochi",
      description: "Apple シリコンの Mac を GitHub Actions のセルフホストランナーにして、キャラクターで様子を見せる",
      defaultLocale: "root",
      locales: { root: { label: "日本語", lang: "ja" } },
      social: [{ icon: "github", label: "GitHub", href: "https://github.com/shinyaoguri/pochi" }],
      customCss: ["./src/styles/site.css"],
      sidebar: [
        { label: "概要", slug: "index" },
        { label: "デモ", slug: "demo" },
        { label: "はじめる", slug: "start" },
        { label: "ガイド", items: [{ autogenerate: { directory: "guide" } }] },
      ],
      pagination: false,
    }),
  ],
});
