# 0004. GitHub への認証は GitHub App を既定にする

## 状態

採用 (2026-12-02)。fine-grained PAT に対応する部分は [0009](0009-github-app-only-in-v1.md) で、repo 単位のランナーに対応する部分は [0010](0010-org-runners-only-in-v1.md) で、App を全マシンで共有して秘密鍵をマシンごとに発行する部分は [0011](0011-independent-machines.md) で、管理者の `gh` 認証を使う部分は [0016](0016-app-manifest-flow.md) で置き換え。PAT の運用を `pochi doctor` が警告する部分は [0032](0032-doctor.md) で外した

## 文脈

ランナー自体は登録時に発行される自身の認証情報で動き、誰のアカウントにも紐付かない。
GitHub の権限が要るのは、エージェントが API を呼ぶ次の用途である。

| 用途 | 権限 |
|---|---|
| 設定リポジトリを読む | Contents: read (設定リポジトリのみ) |
| ジョブ情報を補完する | Actions: read |
| org 単位のランナーを登録・削除する | Organization の Self-hosted runners: write |
| repo 単位のランナーを登録・削除する | Repository の Administration: write |

研究室ではメンバーが入れ替わるので、特定の人に紐付く認証はいずれ止まる。

### 検討した案

| 案 | 評価 |
|---|---|
| GitHub App | 人に紐付かない。権限を細かく絞れる。使うトークンは 1 時間で失効する。org のシートを消費しない |
| 個人の fine-grained PAT | 手軽だが、発行した人の卒業・異動で止まる。期限ごとに更新が要る |
| 専用アカウント (machine user) | 人から切り離せるが、メール・2FA・パスワードの管理が増え、有料プランではシートを消費する |

## 決定

- **GitHub App を既定にする。** 研究室で 1 つ作り、org (または個人アカウント) にインストールする
  - `pochi app create` が manifest フローで、必要な権限を設定済みの App を作る
- **秘密鍵はマシンごとに発行する。** 1 台を廃棄・紛失したときは、その鍵だけを失効させる
- 秘密鍵は `_pochi` ユーザーだけが読める場所に置き、設定リポジトリには書かない
- お試し・個人利用のために **fine-grained PAT も使える**ようにする。`pochi doctor` は PAT で運用していると警告する
- 管理者自身の `gh` 認証は、App の作成・インストールの瞬間に使うだけで、マシンには保存しない

## 影響

- repo 単位のランナーには Administration: write という強い権限が要る。対応はするが、可能なら org 単位と runner group を使うよう案内する
