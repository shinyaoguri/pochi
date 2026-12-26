# 0044. ランナーの標準環境は `pochi setup` が決まったインストール元からだけ揃え、ジョブのユーザーで確かめてから登録する

## 状態

採用 (2026-12-14)。経緯は #132。[0041](0041-runner-standard-environment.md) の「標準で提供」を、管理者の手作業から `pochi setup` の段に移す。
揃える段 (`internal/envsetup`) は #132 の 1 本目 (#171)、ジョブのユーザーでの確認 (`internal/envprobe`) は 2 本目で入れた。
[標準の道具が揃っている Mac での更新](https://github.com/shinyaoguri/pochi/issues/66#issuecomment-7696105781) では、2/4 で追加の導入は無く、
4/4 でランナー 2 台とも `_pochirunner` としての確認が通った。道具が足りないときの確認は残る。

## 文脈

[0041](0041-runner-standard-environment.md) は、ジョブが当てにしてよい道具 (Command Line Tools・Homebrew・gh・git-lfs・GNU tar・jq) を
「標準で提供」と決めたが、入れるのは管理者の手作業のままだった。新しい Mac で `sudo pochi setup` を終えても、Command Line Tools が無ければ
`actions/checkout` が `.git` を作らず (#103)、gh や GNU tar が無ければワークフローが止まる (#102)。ランナーが GitHub に online と出ていても、
ジョブが動くかは分からない。

道具を入れるには管理者の権限か、管理者のアカウントが要る。一方で pochi は、ジョブ (`_pochirunner`) に sudo を与えず ([0036](0036-separate-runner-user.md))、
エージェントには決まったコマンドだけを sudoers で許している ([0025](0025-init-and-machine-settings.md))。揃える仕組みが、設定リポジトリやワークフローに
書かれたものを管理者の権限で動かす道になってはいけない。

## 決定

### setup に「標準環境を揃える」段を足す

`pochi setup` の段を、1. 置く → **2. 標準環境を揃える** → 3. 初期設定 → 4. 確かめる、にする。揃わなければ要る操作を表示して終了コード 1 で止まり、
初期設定 (ランナーの登録) に進まない。どの項目も、済んでいれば何もしないので、同じコマンドをやり直せば続きから進む。
要る操作に出すやり直しのコマンドには、初期設定の前なら元の引数 (`--org`・`--tools`・init のフラグ) を付け、導入済みなら
マシン側の設定にまだ残っていないもの (`--tools` など) だけを付ける (#179。初期設定の前は organization も選んだ道具もどこにも残っていないため)。
`--dry-run` と sudo なしの実行は、調べて行うことを表示するだけで何も変えない。

対象は `internal/runnerenv` の「標準で提供」と、管理者が選んだ「管理者が選択」の項目。順は `runnerenv.Items` の並び
(Command Line Tools → Homebrew → Homebrew で入れるもの)。

### 入っているかは、ジョブの PATH で探す

- Command Line Tools は `xcode-select -p` で調べる (`DEVELOPER_DIR` を外す。`internal/doctor` と同じ判定)。`/usr/bin/git` は入っていなくてもある代わりのものなので、PATH では探さない
- ほかは、項目の `Commands` がジョブの PATH (`service.JobPath`。LaunchDaemon に渡す値と同じ正本) にあるかを、`stat` だけで調べる (`runnerenv.Find`)。
  出どころは問わない (`/usr/bin/jq` があれば Homebrew の jq は入れない)
- **入っているものは、版も設定も変えない**。brew は `HOMEBREW_NO_AUTO_UPDATE=1`・`HOMEBREW_NO_INSTALL_UPGRADE=1`・`HOMEBREW_NO_INSTALLED_DEPENDENTS_CHECK=1` で動かし、
  Homebrew 自身も、入っている formula も上げない

### インストール元と、誰の権限で動かすか

| 項目 | 入れ方 | 動かすユーザー |
|---|---|---|
| Command Line Tools | `xcode-select --install` で Apple のインストール画面を出し、`xcode-select -p` が通るまで待つ | sudo した管理者 (`SUDO_USER`)。画面はその人の GUI に出る |
| Homebrew | 公式の署名付き pkg (`https://github.com/Homebrew/brew/releases/latest/download/Homebrew.pkg`)。`pkgutil --check-signature` で、Apple の Developer ID の署名・公証・最初の証明書が Homebrew のチーム (`927JGANW46`) の Developer ID Installer であることを確かめてから `installer -pkg` | root (installer)。導入先のユーザーは、Homebrew の pkg が読む `/var/tmp/.homebrew_pkg_user.plist` (root・0600・名前 1 つ) で `SUDO_USER` にする |
| gh・git-lfs・gnu-tar・jq・ffmpeg | `brew install <名前>` | Homebrew の持ち主 (= `SUDO_USER` のときだけ) |
| google-chrome | `brew install --cask google-chrome` | 同上 |
| xcode・tex | 入れない。入れ方を示し、入るまで完了にしない | — |

- **入れるものの名前は pochi のバイナリの中の表 (`runnerenv.Item.Provision`) にだけある**。tap は足さない。設定リポジトリ・ワークフロー・管理者の入力から、
  コマンドや formula の名前を受け取らない。管理者が選ぶのは表の ID だけ
- **brew は root で動かさない**。Homebrew は管理者の持ち物で、root で動かすと持ち主が崩れる (Homebrew 自身も断る)。Homebrew の持ち主が `SUDO_USER` でない
  (別の管理者が入れた) ときは、他人のアカウントで動かさず、持ち主が打つコマンドを示して止まる
- **Homebrew の pkg は署名者を固定して確かめる**。チーム ID が変わったら入れずに止まり、管理者が https://brew.sh の手順で入れる (入っていれば pochi はそれを使う)。
  確かめた値は `envsetup.HomebrewTeamID` に、確かめた版と日付を添えて書く。導入先の plist は、無いときだけ作って入れたあとで消す。既にある (MDM などが置いた) ものは書き換えない
- **Command Line Tools の画面は、GUI にいるのが `SUDO_USER` のときだけ出す** (`/dev/console` の持ち主で見る)。SSH から打った・別の人がログインしているときは、
  画面を出さずに要る操作を示す。画面を出したら、入る・閉じられる (インストーラーのプロセスが消える)・期限 (既定 30 分、`--clt-timeout`)・中断 (Ctrl-C) のどれかまで待つ。
  入らなかったときは理由ごとに次の操作を示す。softwareupdate で無人で入れる方法は文書化されていないので使わない
- **Xcode と TeX は入れない**。数 GB〜数十 GB あり、ライセンスの同意 (`sudo xcodebuild -license accept`) や管理者の権限での pkg の導入が要る。選ばれていれば、入るまで setup を完了にしない

### 管理者が選ぶ道具は、マシン側の設定に置く

- `sudo pochi setup --tools ffmpeg,google-chrome` で選ぶ。選べるのは「管理者が選択」のうち、揃え方と確かめる実行ファイルがあるもの (`Item.Selectable`: xcode・ffmpeg・google-chrome・tex)
- 選んだものは、初期設定が済んだあとでマシン側の設定 (`/var/pochi/machine.json` の `tools`) に残し、次からは `--tools` を省ける。`--tools=` で外す (入れたものは消さない)
- **設定リポジトリ (`pochi.yaml`) には置かない**。設定リポジトリに PR を出せる人が、管理者の権限での導入を起こせないようにするため。揃えるのは、管理者が打った `sudo pochi setup` のときだけ
- 選んでいなければ `tools` のキーを書かない (知らないキーを誤りにする前の版の pochi に戻しても読めるように。LAN の設定と同じ扱い)

### 二重実行

root として動く setup は、終わるまで `/var/run/pochi-setup.lock` の flock を持つ (init の鍵とは別。setup が鍵を持ったまま init を子プロセスとして起こすため)。
重ねて実行した方は何もせずに止まる。Homebrew の pkg や brew install を二重に走らせない。

### ジョブを受け取る前に、ジョブのユーザーで確かめる (#132 の 2 本目)

- 新しいランナーは、`runner.Manager.AddLocal` で、展開のあと、登録 (`config.sh`) の前に、`_pochirunner` と実際の HOME・PATH・TMPDIR
  (`service.Layout.RunnerJob` の環境) で確かめる。失敗・未確認なら作りかけを消して登録しない。`runner-user add` の中で動くので、init からもエージェントのリコンサイルからも
  同じ確認を通り、sudoers は変えない
- 既にあるランナーは、setup の確かめる段 (4/4) で、`_pochi` としての確認の前に、root が `_pochirunner` に切り替えて `pochi runner-user probe <名前> [道具...]` を起こす。
  sudoers には足さないので、エージェントからは呼べない。通らないランナーが 1 つでもあれば、全部を見てから setup を失敗で終える
- 子プロセスへ渡す環境は `service.Layout.RunnerJob(名前, ディレクトリ).Environment` (LaunchDaemon の正本) から取り、ジョブの PATH の中に実行ファイルが無い道具は、起こさずに失敗にする
  (`runnerenv.Find`。`stat` だけで探し、空の要素や相対の要素は飛ばす)
- 確かめるのは、作業領域とキャッシュに書けること、Git の一時リポジトリを作って差分を取れること (Git は 2.18 以上。`actions/checkout` の下限)、
  「標準で提供」と選んだ道具が起動できること。どれも必須

## 検討した案

- **Homebrew の `install.sh` (`curl | bash`)**: 不採用。root を断り、対話的で、取得したスクリプトを確かめずに動かす。公式の pkg は署名と公証を確かめられる
- **道具を pochi が直接取得する**: 不採用。版の管理と更新を pochi が抱える。Homebrew は管理者が更新し続けられる
- **選んだ道具を `pochi.yaml` に置く**: 不採用 (上の理由)。台数やラベルと違い、管理者の権限での操作につながる
- **brew を Homebrew の持ち主として、`SUDO_USER` でなくても動かす**: 不採用。他人のアカウントで、本人の知らないうちに Homebrew を変える
- **揃わなくても初期設定に進む**: 不採用。Git の使えないランナーが online になり、ジョブが checkout で `.git` を失う (#103)
- **`pochi doctor` に揃える機能を持たせる**: 不採用。doctor は読むだけ ([0032](0032-doctor.md))

## 確かめたこと

GitHub の使い捨ての macOS 26.7.3 (`macos-26`) から道具を外し、GUI にいる管理者として導入した (2026-12-26、[#66](https://github.com/shinyaoguri/pochi/issues/66))。

- Homebrew が無いとき: 公式の pkg・gh・git-lfs・GNU tar が入り、`/opt/homebrew` の持ち主は sudo した管理者になった。`/var/tmp/.homebrew_pkg_user.plist` は残らない。
  2 回目は「揃っています」で終わり、`brew list --versions` は変わらない
- Command Line Tools が無いとき: インストール画面のプロセスが起き、入り終わると、同じコマンドのまま初期設定の段へ進んだ。待ち時間を過ぎると、続け方を表示して 1 で終わる
- 別の管理者が GUI にいるとき: 画面を出さず、GUI から打つよう表示して 1 で終わった
- 17 以上のグループに入っている管理者では v0.11.0 まで止まった。[#430](https://github.com/shinyaoguri/pochi/issues/430) で直した

## まだ確かめていないこと

- Apple のインストール画面で、人が「インストール」やキャンセルを押したとき (下の確認では、画面は出たが、`softwareupdate` で入れた)
- 本物の SSH から打ったとき (画面の持ち主と同じ人なら、その人の画面にインストール画面が出るはず)
- 新しく入れる formula の依存に古いものがあるとき、Homebrew が依存を上げるか (上げるなら、既にある版を変えないという約束の限界として残す)
- 新しい Mac のジョブで、`actions/checkout` のあとの `git rev-parse --is-inside-work-tree` が `true`、`git diff` が差分を出すこと
- Command Line Tools を外した Mac で、増やしたランナーが登録されず、setup の 4/4 の段が × で終わること
- 手順と記録は [real-machine-check.md](../guide/real-machine-check.md) の「標準環境を揃える段」と「checkout と Git」

## 影響

- 新しい Mac で、管理者が道具を 1 つずつ入れなくても、標準の道具が揃ってからランナーが登録される
- setup の段が 4 つになる。揃わない Mac では、初期設定に進まずに止まる (前は、道具が無いまま online になっていた)
- `internal/runnerenv` の項目に揃え方 (`Provision`) が加わる。分類を変える PR では、揃え方も一緒に決める
- マシン側の設定に `tools` が加わる。選んだ Mac を、`tools` を知らない前の版へ下げると読めない (`--tools=` で外してから下げる)
