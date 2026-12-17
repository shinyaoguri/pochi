// pochi の公式サイト (docs/decisions/0043)。GitHub Pages のプロジェクトサイトとして、サブパス /pochi/ で配る。
import { defineConfig } from "astro/config";

export default defineConfig({
  site: "https://shinyaoguri.github.io",
  base: "/pochi",
  trailingSlash: "always",
});
