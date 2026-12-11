# pochi-config

[pochi](https://github.com/shinyaoguri/pochi) の設定リポジトリです。Mac 1 台につき 1 つ作り、その Mac の設定の正本にします。

- `pochi.yaml` — この Mac の設定 (マシン ID・GitHub App の ID・ランナーの構成)
- `display/` — 表示側へ渡すファイル (どのキャラクターを使うか・キャラクターパック)

## 変更のしかた

1. ブランチを切って `pochi.yaml` や `display/` を直し、PR を出す
2. CI (`validate`) が `pochi validate` で設定を検査する (`runners[].scope` が、このリポジトリの owner の organization を指しているかと、
   `display/` のパックの書式・参照する画像がそろっているかも見る)
3. main にマージすると、Mac の pochi が 1 分ほどで取りに来て反映する。元に戻すときは revert する

手元で確かめるときは、このディレクトリで `pochi validate --org <organization>` を実行します。

## 書いてはいけないもの

トークンや秘密鍵は、このリポジトリのどこにも書きません。GitHub App の秘密鍵は Mac の中にだけ置きます。
`pochi validate` は、秘密情報らしき文字列を見つけると失敗にします。

書式の詳細は [設定リポジトリ](https://github.com/shinyaoguri/pochi/blob/main/docs/design/config-repo.md) を参照してください。
