# 0016. GitHub App はブラウザの manifest フローだけで作り、管理者のトークンを使わない

## 状態

採用 (2026-12-04)。[0004](0004-github-app-authentication.md) の「管理者自身の `gh` 認証は、App の作成・インストールの瞬間に使う」を置き換える。経緯は #4

## 文脈

[0004](0004-github-app-authentication.md)・[0011](0011-independent-machines.md) で、マシンごとの GitHub App を `pochi app create` が manifest フローで作ると決めた。
実装にあたり、次を決める必要があった。

- 管理者の権限をどこで使うか。0004 は `gh` の認証を一時的に使う想定だった
- インストール ID をどう得るか
- App の名前。GitHub App の名前は GitHub 全体で重なれず、34 文字までである
- 作成時に 1 度だけ返る秘密鍵を、どこへ渡すか

manifest フローで pochi が呼ぶ API は `POST /app-manifests/{code}/conversions` だけで、これは認証を要らない (ブラウザから戻る 1 時間有効の code が資格になる)。
App の作成とインストールの承認は、管理者がブラウザで GitHub にログインした状態で行う。

### インストール ID の得方

| 案 | 評価 |
|---|---|
| manifest の `setup_url` をローカルのサーバーに向け、インストール後のリダイレクトで受け取る | 追加の認証が要らない。受け取る値は GitHub に確かめたものではない。App に、その場限りのアドレスが setup URL として残る |
| `gh api /orgs/{org}/installations` で引く | 管理者のトークンに `admin:org` 相当の権限が要り、pochi が管理者のトークンを扱うことになる |
| App の JWT で `GET /orgs/{org}/installation` を引く | 確実だが、JWT の署名が要る。秘密鍵の扱いは #5 の範囲 |

## 決定

- **`pochi app create` は管理者のトークンを一切扱わない。** `gh` を呼ばず、認証の付いた API も呼ばない。管理者の権限はブラウザの中だけで使われる。
  0004 の「保存しない」は、そもそも受け取らないことで満たす
- 手順は次のとおり。ローカルのサーバーは `127.0.0.1` の空きポートで待ち受け、コマンドが終わると止まる
  1. manifest を `https://github.com/organizations/<org>/settings/apps/new?state=<乱数>` へ POST するフォームを、ブラウザで開かせる
  2. `redirect_url` に戻ってきた `state` を確かめ、`code` を App の情報と交換する
  3. 秘密鍵を保存し、ブラウザをインストール画面 (`/apps/<slug>/installations/new`) へ送る
  4. `setup_url` に戻ってきた `installation_id` を受け取る
- **インストール ID は `setup_url` へのリダイレクトで受け取る。** GitHub の文書が注意するとおり、この値は偽れる。
  `pochi app create` は表示するだけにとどめ、**使う側 (エージェント) が App の JWT で確かめる**。
  インストール ID は秘密ではなく、App の JWT があればいつでも引き直せるので、設定リポジトリにもマシンにも保存しない
- **App の名前の既定は `pochi-<org>-<マシン ID>` にする。** GitHub 全体で重ならないよう organization の名前を入れる。
  34 文字を超えるときは `--name` で指定させ、その名前にもマシン ID を含めさせる ([0011](0011-independent-machines.md) の「名前にマシン ID を入れて見分ける」)
- manifest は、権限を [0010](0010-org-runners-only-in-v1.md) の 3 つだけにし、`public` を false、webhook を無効 (`hook_attributes.active` が false)、イベントの購読を無しにする。
  権限はテスト (`internal/ghapp` の `TestManifestPermissions`) で固定する
- **秘密鍵は `ghapp.KeySaver` (関数値) に 1 度だけ渡す。** `internal/ghapp` は保管の実装を持たず、表示もしない。
  交換の応答に含まれる client secret と webhook secret は使わないので、読み取らない。
  CLI は `--key-out` で指定したパスへ `ghauth.SavePrivateKey` で保存する (検証と権限は [0015](0015-app-key-storage-and-token-source.md))。
  既にあるファイルは上書きしない。既定の置き場を使うかどうかは、サービス化 (#7) と合わせて決める
- 途中で失敗しても App が GitHub に残る場合 (秘密鍵を保存できなかった・インストールを見届けられなかった) は、App の情報と後始末の手順を表示して終わる。
  自動では削除しない (削除には管理者のトークンか App の JWT が要る)

### 却下した案

- **`gh` のトークンでインストール ID を引く**: 上の表のとおり。pochi が管理者のトークンを扱う経路を作らない方が、秘密の扱いが単純になる
- **App 名を `pochi-<マシン ID>` にする**: `mac-mini-1` のような ID は、ほかの organization の pochi の利用者と重なる
- **決まったポートで待ち受ける**: setup URL がいつも同じになる利点はあるが、ポートがふさがっていると作成できない

## 影響

- ブラウザは、`pochi app create` を動かしている Mac のものを使う必要がある (戻り先が `127.0.0.1` のため)。SSH 越しに別の端末のブラウザでは進められない
- 作成した App には、もう動いていないローカルのアドレスが setup URL として残る。あとで設定リポジトリを足すなど、インストールをやり直すと、
  最後にそのアドレスへ送られて接続できない旨が表示される (インストール自体は済んでいる)。気になるなら App の設定画面で setup URL を消す
- organization の owner でない人が実行すると、インストールは owner の承認待ちになる。そのときは作成だけ済ませ、インストールを確認できなかったと報告する
- `pochi init` (#8) は、`ghapp.Create` の結果 (App ID) を使って先へ進める。インストール ID が要る箇所は、App の JWT で引く
