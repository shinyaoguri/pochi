# 0392. 正式リリースが成功したら公式サイトを更新する

## 状態と文脈

採用。#392。[0043](0043-website.md) の日次実行を廃止する。
v0.8.0 は [公開](https://github.com/shinyaoguri/pochi/actions/runs/50700730662) から
[サイトの更新開始](https://github.com/shinyaoguri/pochi/actions/runs/50740061712) まで約 5 時間 37 分かかった。
この間、公式サイトの導入コマンドとガイドは旧版を案内していた。

## 決定

- Website は同じリポジトリの main で Release が完了したときに `workflow_run` で起動する。
  Release の公開に使う [GITHUB_TOKEN のイベントには制限がある](https://docs.github.com/en/actions/how-tos/write-workflows/choose-when-workflows-run/trigger-a-workflow)。
  公開側にサイト更新のための権限や秘密を追加しない。
- `workflow_dispatch` で起動した Release が成功した場合に、読み取り権限で
  [その試行のジョブ一覧](https://docs.github.com/en/rest/actions/workflow-jobs#list-jobs-for-a-workflow-run-attempt) を調べる。
  `publish` が成功したときだけ更新する。`dry_run` では `publish` が skipped になる。照会できない場合や判定できない結果はエラーにする。
- 判定ジョブは checkout を行わない。サイトは従来どおり既定ブランチのコードと公開タグからビルドする。
  Release の成果物は引き継がない。ビルドの同時実行制御は判定後に適用し、公開を伴わない試行が待機中のビルドを取り消さないようにする。
- サイト・renderer・Website 定義に関わる PR の検査、main での更新、手動実行は維持する。
  Pages への公開は main で `WEBSITE_DEPLOY` が `true` の場合に限る。

## 影響

サイトの更新に失敗してもリリースは公開済みのまま。日次実行での再試行はなくなる。
公開後に Release 自体が失敗した場合も含め、公開済みの版を確認したうえで
[Website だけを手動で再実行できる](../../CONTRIBUTING.md#公式サイトの更新)。
Release のワークフロー名・起動方法・公開ジョブ名を変更するときは Website の条件とテストも合わせる。
