# 0043. 公式サイトは website/ に Astro + Starlight で作り、公開中の最新版のタグからガイドを取り込んで GitHub Pages に置く

## 状態

採用 (2026-12-14)。経緯は #142。GitHub Pages で公開中。サイトの構成とガイドの扱いは末尾の追記で変更した。
リリースの反映は [0392](0392-website-after-release.md) で日次実行から正式公開後の実行に変更した。

## 文脈

初めて pochi を知った人が、導入前にキャラクターの様子を体験し、最初のジョブまで進める入口が要る。手順は README と `docs/guide/` に揃っているが、
どちらも main の版で、次のリリースに合わせて書き換わる。たとえば v0.2.1 の配布物は `pochi-macos-universal.tar.gz` なのに、main のガイドは
`pochi-macos-arm64.tar.gz` と、まだ出していない `setup.sh` の 1 行を案内していた。サイトの訪問者は、いまダウンロードできる版の手順だけを見る必要がある。

決めることは 3 つある。どこに公開するか、公開版のガイドをどう取り込むか、版がそろっていることをどう確かめるか。

## 決定

### website/ に Astro + Starlight で作る。依存は website/ に閉じる

- サイトのソースは `website/` に置き、npm の依存 (Astro・Starlight) と `package-lock.json` もその中に置く
- **標準 renderer は npm の依存を持たないまま** ([0008](0008-replaceable-renderer.md)・[0027](0027-renderer-host-and-layer-plugins.md))。サイトはビルドのたびに `renderer/` を `public/renderer/` へ写して、デモに使う
  (`website/scripts/copy-demo.mjs`)。renderer の中身は変えない
- 状態ごとのデモの筋書き (`idle`・`working`・`busy`・`success`・`failure`) は `renderer/dev/scenarios/` に置く。サイトが名前で指すので、
  `renderer/test/scenarios.test.js` が名前と見せる状態を確かめる

### GitHub Pages に、サブパス /pochi/ で公開する

| | GitHub Pages | Cloudflare Pages |
|---|---|---|
| 秘密・外部アカウント | 要らない (`GITHUB_TOKEN` の `pages: write`・`id-token: write`) | API トークンを secrets に置く。第三者のサービスが増える |
| PR ごとのプレビュー | 無い | ある |
| URL | `https://shinyaoguri.github.io/pochi/` (サブパス) | ルート |

- PR ごとのプレビューのために、秘密と外部のアカウントを増やすほどではない。代わりに、PR でもビルドした結果を artifact に上げる
- 公開する (`deploy`) のは main だけで、リポジトリ変数 `WEBSITE_DEPLOY` が `true` のときだけ。Pages の有効化は人が行う
- 独自ドメインは後で決める (サブパスでも開けることを CI で確かめているので、移っても壊れにくい)

### 公開版のガイドは、ビルドのたびに最新のタグから取り込む。サイトに書き写さない

- `website/scripts/import-guide.mjs` が、`vX.Y.Z` の形のタグのうち最も新しいもの (= 公開中の最新版。タグは公開と同時に作られ、打ち直さない。[0031](0031-release-by-tag-and-github-releases.md)) から
  `docs/guide/*.md` を `git show` で取り出して、ページを生成する。生成物はコミットしない (`.gitignore`)
- 変えるのは機械的な部分だけで、本文は書き換えない
  - 先頭の H1 を title にする。頭に「このページは vX.Y.Z の手順です」の注記を付ける
  - ガイド同士のリンクはサイトの中へ、それ以外 (ADR・設計) はその版のタグの GitHub のページへ向ける
  - `releases/latest/download/` を `releases/download/<版>/` に、`releases/latest` を `releases/tag/<版>` に、`blob/main/` を `blob/<版>/` に固定する
- 開発者向けの `real-machine-check.md` は取り込まない。その版にまだ無いページ (v0.2.1 の `using-runners.md` など) は出さず、入口のリンクは GitHub のドキュメントに代える
- 手で書くのは、概要・デモ・「はじめる」の順路だけ。順路は各段をガイドへのリンクで示し、手順の本文は持たない
- 新しいリリースは、サイトに変更が無くても毎日の schedule で取り込む。リリースは `GITHUB_TOKEN` で公開されるので、`release` イベントでは別のワークフローが起きない

### 版がそろっていることは、ビルドした dist を検査して確かめる

`website/scripts/check-site.mjs` が、ビルドのあとに次を確かめる (どれかに当たれば CI が落ちる)。

1. 内部リンク (`href`・`src`) がすべて base (`/pochi/`) の下にあり、dist のファイルとページ内の位置 (`#…`)・デモの筋書きに解決する。サブパスで画像・デモ・ガイドが開けることをこれで確かめる
2. 取り込んだ版が、GitHub API の最新のリリース (`releases/latest`) と同じで、案内する配布物 (`releases/download/<版>/<名前>`) がすべてそのリリースにある
3. `releases/latest`・`blob/main/docs/guide` など、版を固定していないリンクが無い
4. デモの入口に、同じオリジンにしか通信させない CSP (`connect-src 'self'`) がある。`?mock` を外しても、閲覧者の Mac のエージェントや GitHub API にはつながらない

外部へのリンクの生死は、ほかの Markdown と同じく週次の freshness に任せる。

## 検討した案

- **ガイドを手で写す**: 不採用。正本が 2 つになり、リリースのたびにずれる
- **サブモジュールや、`actions/checkout` で別のパスにタグを取る**: 不採用。どのタグを指すかを手で追うか、手元で再現しにくい。`git show` なら `fetch-tags` だけで、手元でも同じに動く
- **main のガイドを載せて「開発版」と区別する**: 見送り。初回は公開版だけにする。開発版を見せるなら、別のパスに分けて検査も分ける
- **リリースのワークフローからサイトの公開を起こす**: 見送り。release.yml はまだ GitHub の上で通していない ([0031](0031-release-by-tag-and-github-releases.md) の「まだ確かめていないこと」) ので、そこに手を足さない。遅れは最大 1 日

## まだ確かめていないこと

- GitHub Pages での実際の公開と、`https://shinyaoguri.github.io/pochi/` を PC とスマートフォンで開いたときの見え方 (手元の `astro preview` では確かめた)
- Starlight の Markdown が、今後のタグのガイドの書き方 (`:` で始まる行など) をそのまま描けること。崩れたら、変換でなくガイドの側を直す

## 影響

追記 (2026-12-26、#333): サイトが案内する版は、最も新しいタグではなく GitHub の `releases/latest` から決める。[先行版](0333-candidate-release.md)にもタグが付くため。

- サイトの依存 (Astro・Starlight) の更新は `website/` の中で行う。Dependabot に npm (`/website`) を足し、まとめて 1 本の PR にする。
  renderer・監視側・表示アプリのツールチェーンは変わらない
- ガイドの見出しを変えると、「はじめる」が指すページ内の位置 (`#前提` など) が切れて CI が落ちる。そのときは `website/src/content/docs/start.mdx` を直す
- README はサイトへのリンクを持つ。サイトは公開版、README と `docs/guide/` は main の版を案内する

## 追記 (2026-12-18、#338) トップにデモと導入をまとめる

導入の順路や機能の解説をサイトと GitHub の両方で保守すると、設計変更のたびに説明がずれる。
製品紹介、標準 renderer のデモ、インストールの入口を Astro のトップページにまとめる。
詳細な手順は GitHub の公開タグの `docs/guide/` に一本化し、Starlight・サイト内検索・Markdown の変換を廃止する。

- `scripts/prepare-release.mjs` が公開タグからガイド名と `install.md` の導入コマンドを取得する。
  コピーするコマンドの取得先は同じタグに固定する。実行内容や取得先が変わったら、確認するまでビルドを止める。
- `scripts/check-site.mjs` が、案内するガイドがそのタグに存在すること、公開中の最新版と配布物、内部リンク、デモの通信制限、旧 URL の転送を検査する。
- 旧 `/demo/` と `/start/` はトップの該当箇所へ、旧 `/guide/…/` は GitHub の対応するファイルへ転送する。
  GitHub Pages での公開方法と新しいリリースを拾う日次ビルドは維持する。
