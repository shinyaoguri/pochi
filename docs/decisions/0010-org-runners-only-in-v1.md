# 0010. v1 のランナーは org 単位だけにする

## 状態

採用 (2026-12-02)。[0004](0004-github-app-authentication.md) のうち、repo 単位のランナーに対応する部分を置き換える

## 文脈

[0004](0004-github-app-authentication.md) では、org 単位と repo 単位の両方のランナーに対応することにし、repo 単位のために GitHub App へ Repository の Administration: write を求めた。
しかし想定する使い方は、Mac を organization のセルフホストランナーにして、organization のリポジトリの GitHub Actions を回すことである。
repo 単位のランナーは使わないのに、そのために強い権限を求め、登録・一覧・リコンサイルの経路も 2 通りになっている。

## 決定

- **v1 で対応するランナーは org 単位だけにする。** 使わせるリポジトリの絞り込みは runner group で行う
- 設定の `scope` は `org:<org>` の形のまま残し、v1 の `pochi validate` はそれ以外を弾く。あとで repo 単位を足すときに、設定と状態プロトコルの形を変えずに済む
- GitHub App に求める権限は次の 3 つだけにする

  | 用途 | 権限 |
  |---|---|
  | 設定リポジトリを読む | Contents: read (App をインストールしたリポジトリすべて。設定リポジトリだけに絞るには、インストール先を設定リポジトリだけにする) |
  | ジョブ情報を補完する | Actions: read |
  | ランナーを登録・削除する | Organization の Self-hosted runners: write |

- repo 単位への対応は Backlog に置き、要望が出たら足す

## 影響

- マシンに置く秘密鍵が漏れたときの被害が小さくなる
- 個人アカウントのリポジトリでは使えない。[0009](0009-github-app-only-in-v1.md) の「個人利用もこの経路で賄う」は成り立たなくなる。個人で試すときは、無料の organization を作る
- Contents: read も Actions: read も、App をインストールしたすべてのリポジトリに効く。ジョブ名を補うためにインストール先を広げると、
  秘密鍵があればそれらの中身も読める。秘密鍵はエージェント (`_pochi`) だけが読め、ジョブからは読めない ([0036](0036-separate-runner-user.md))
- Actions: read は repository 単位の権限なので、API での補完 (結果・ジョブ名・URL) が効くのは App をインストールしたリポジトリだけになる。誰の・どのリポジトリのジョブかは job hooks から取るので、表示は成り立つ
