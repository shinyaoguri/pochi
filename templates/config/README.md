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

CI は、その時点で最新の Go (`stable`) と pochi (公開中の最新のリリース) で検査するので、同じ設定でも実行によって版が変わることがあります。
どの版で検査したかは、ジョブのログの `Run actions/setup-go@v7` の段 (`go version` の行) と `pochi を入れる` の段 (`pochi --version` の行) で確かめられます。

## 検査を動かすランナー

`validate` は、既定では GitHub ホストのランナー (`ubuntu-latest`) で動きます。organization が GitHub ホストのランナーの枠を使い切ると、
検査が始まらず、設定の PR をマージできなくなります。そのときの逃げ道として、organization かこのリポジトリの Actions の変数
`POCHI_VALIDATE_RUNS_ON` に、`runs-on` に渡すラベルを JSON の配列で入れると、そのランナーで検査します。

```text
["self-hosted","macOS","ARM64"]
```

自分の (この設定で動かしている Mac の) ランナーに向けるときは、次のことに気を付けてください。

- そのランナーが動いていないあいだは、設定の PR を検査できません。壊れている・止まっているときだけでなく、Mac を作り直すときや
  修復するときもそうです。`pochi setup` は `pochi.yaml` が直るのを待ってからランナーを登録するので、`pochi.yaml` を直す PR の検査は、
  まだ登録されていないランナーを待ったまま始まりません。`validate` を必須のチェックにしていると、その PR をマージできず、
  Mac を復旧できなくなります。だから既定は GitHub ホストのランナーのままにし、切り替えは枠が無いあいだだけにします。
  `validate` を必須のチェックにするなら、切り替えずに GitHub ホストのランナーで検査します
- 戻すときは変数を消します。消すと `ubuntu-latest` に戻ります
- ランナーのグループが、このリポジトリからの利用を許している必要があります (public のリポジトリは、既定では許されていません)
- 管理者の権限は要りません。Go はランナーのツールキャッシュに、`pochi` はジョブを動かすユーザーのホームに入ります

## 書いてはいけないもの

トークンや秘密鍵は、このリポジトリのどこにも書きません。GitHub App の秘密鍵は Mac の中にだけ置きます。
`pochi validate` は、秘密情報らしき文字列を見つけると失敗にします。

書式の詳細は [設定リポジトリ](https://github.com/shinyaoguri/pochi/blob/main/docs/design/config-repo.md) を参照してください。
