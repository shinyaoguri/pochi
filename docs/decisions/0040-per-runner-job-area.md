# 0040. ジョブの HOME と一時ファイルの置き場をランナーごとに分ける

## 状態

採用 (2026-12-14)。経緯は #135。[0036](0036-separate-runner-user.md) の「ジョブの `HOME` は `/var/pochi/runner-home`」を改める。
#135 を 3 本の PR に分けた 1 本目で、この ADR はその決定と、残りの 2 本の向きを残す。2 本目・3 本目で決めたことは、ここへ書き足す。
2 本目 (ジョブの前後の片付け) を「[ジョブの前後の片付け](#ジョブの前後の片付け-2-本目)」に書き足した (2026-12-14)。
3 本目 (道具のキャッシュの上限) を「[道具のキャッシュ](#道具のキャッシュ-3-本目)」に書き足した (2026-12-14)。これで #135 の 3 本はそろった。
片付けの所要時間の測り方と、多数の小さいファイルを消す処理を見直さない判断を「[片付けの所要時間](#片付けの所要時間-254)」に書き足した (2026-12-16。#254)。
[v0.2.1 から手元ビルドへの更新](https://github.com/shinyaoguri/pochi/issues/66#issuecomment-7696105781) で、ランナー 2 台分の作業領域ができ、
既存のランナーが新しい `HOME`・`TMPDIR` で入れ直された。開始 hook にも `POCHI_JOBHOOK_CLEANER` が入った。

## 文脈

ランナーは常駐させたまま、ジョブをまたいで残るものを毎回片付けたい (#135)。前のジョブが入れた道具や変えた設定に次のジョブが頼ったり、
不要なファイルがたまり続けたりするのを防ぐため。片付けは JIT ランナー (#22) とは別に進める ([0034](0034-defer-jit-runners.md))。

いまの置き方では、片付ける単位が無い。

- どのランナーにも同じ `HOME=/var/pochi/runner-home` を渡している (`service.Layout.RunnerJob`)。ジョブが `~/.gitconfig`・`~/.npm`・`~/Library` に書いたものは、
  同じ Mac のすべてのランナーのジョブから見える。片付けのためにこのホームを消すと、並行して動いている別のランナーのジョブを壊す
- `TMPDIR` を渡していない。LaunchDaemon には launchd が入れないので、ジョブの一時ファイルは誰でも書ける `/tmp` に落ちる
- 作業ディレクトリ (`<ランナーのディレクトリ>/_work`) と `RUNNER_TEMP` (`_work/_temp`) は、actions/runner がランナーごとに分けている

## 決定

### ランナーごとの作業領域

ランナー 1 つにつき 1 つ、ジョブの作業領域を置く。

| パス | 所有者 | mode | 中身 |
|---|---|---|---|
| `/var/pochi/jobs` | `_pochirunner:_pochirunner` | 0700 | 作業領域の置き場。`service.Layout.Dirs` に入れ、`pochi init` が用意し、`pochi doctor` の `data-permissions` が見る |
| `/var/pochi/jobs/<ランナー名>` | `_pochirunner` | 0700 | そのランナーの作業領域の根。ランナーを消すときに丸ごと消す |
| `…/<ランナー名>/home` | `_pochirunner` | 0700 | ジョブの `HOME`。中に `Documents`・`Library` (0700。#105) を用意する |
| `…/<ランナー名>/tmp` | `_pochirunner` | 0700 | ジョブの `TMPDIR` |

- ランナーの LaunchDaemon (と、同じ環境で動かす `config.sh`) に、その名前の `HOME` と `TMPDIR` を渡す
- 同じ場所を `CFFIXED_USER_HOME` としても渡す (#240)。macOS の `NSHomeDirectory()` は `HOME` を見ずに、アカウントのホーム (`/var/pochi/runner-home`) を返す。
  これを使う道具 (JDK の `user.home`・Swift や Objective-C の `FileManager`) は、渡さないと作業領域の外に書く。そこはランナーをまたいで共有され、片付けにも入らない。
  Processing は `user.home` の下に `Documents` が無いとビルドできず、`/var/pochi` を作り直した Mac で落ちた
- **ランナーのディレクトリ (`/var/pochi/runners/<名前>`) の中には置かない。** ランナー本体と登録情報 (`.credentials` など) を、2 本目で丸ごと消すものと同じ木に入れない
- 作業領域の中はジョブの持ち物として扱い、[0036](0036-separate-runner-user.md) の `Documents`・`Library` と同じく、root は辿らず、doctor も見ない
  (ジョブがいつでも消したり、権限を変えたり、シンボリックリンクに差し替えたりできる。#90)

### 作る・消す

作るのも消すのも `_pochirunner` 自身が行う。

- **ランナーを足すとき** (`runner.Manager.AddLocal`。`pochi runner-user add` として動く): 名前を確保したあと、登録 (`config.sh`) の前に作る。
  登録も同じ `HOME` で動くので、先に要る。同じ名前の領域が残っていたら、消してから作る (名前を確保できた = 同じ名前のランナーはいないので、
  前に同じ名前だったランナーの消し残し。その中身を新しいランナーのジョブへ引き継がない)。導入に失敗したら、領域も消す。
  置き場 (`/var/pochi/jobs`) が無ければ、登録の前に止まり、`sudo pochi setup` をやり直すよう伝える (`_pochirunner` は `/var/pochi` に書けないので作れない)
- **既にあるランナーを置き直すとき** (`pochi init`。`pochi setup` から呼ばれる。と、root で動かす `pochi service install runner/<名前>`):
  LaunchDaemon を置く前に、領域のうち無いものだけを `sudo -n -u _pochirunner mkdir -p -m 700` で作る (`service.Layout.JobAreaSteps`)。
  前の版で足したランナーが、`HOME` と `TMPDIR` の無いまま起動しないため。あるものには、権限が変わっていても、ディレクトリでなくても触らない
- **ランナーを消すとき** (`runner.Manager.RemoveLocal`): ランナーのディレクトリを消したあとで、領域を丸ごと消す。消せなかったときは誤りを返すが、
  ランナーはもう消えているので、残った領域は同じ名前のランナーを足すときに消える

### `/var/pochi/runner-home` は残す

- `_pochirunner` のアカウントのホーム (`NFSHomeDirectory`) として残す。`sudo -u _pochirunner -H` で道具を確かめるときに使う ([using-runners.md](../guide/using-runners.md))。
  ジョブにはもう渡さない。`CFFIXED_USER_HOME` を渡すので、`NSHomeDirectory()` でホームを決める道具も、ここではなく作業領域の `home` を使う (#240)
- **これまでのジョブが残した中身は、自動では消さない。** 何がどのジョブのものか分からないため (#135)。ガイドに、確かめてから消してよいことを書く
- 中に `Documents`・`Library` を作るのもやめる (作業領域の `home` に移した)。既にあるものはそのまま

### ジョブの前後の片付け (2 本目)

#### 時機: 終了 hook と開始 hook の両方で、同じ片付けをする

actions/runner (75697f7) のソースで、job hooks が走る時機と、その前後でランナーが何をするかを確かめた。

| 時機 | ランナーがすること | 根拠 |
|---|---|---|
| 「Set up job」 | 作業ディレクトリ `_work/<p>/<w>` を無ければ作る。`_work/_actions` を丸ごと消して action を取り直す。`_work/_temp` の中身を消す | `PipelineDirectoryManager.PrepareDirectory`・`ActionManager.PrepareActionsAsync`・`TempDirectoryManager.InitializeTempDirectory` |
| **開始 hook** | 最初の pre-job step (「Set up runner」)。条件は `always()` で、0 以外で終わると、既定の条件 `success()` のステップは走らない | `JobExtension.InitializeJob`・公式の文書 |
| ステップ・action の post | ユーザーのステップのあと、action の post (checkout の後片付け・cache の保存) が走る | `StepsRunner` |
| **終了 hook** | post-job step (「Complete runner」)。条件は `always()` で、成功・失敗・キャンセルのどれでも走る。post-job step は `Stack` で、hook は「Set up job」の中で積まれ、action の post はそのあとに積まれるので、**action の post がすべて終わったあとに走る** | `JobExtension.InitializeJob` の `RegisterPostJobStep`・`ExecutionContext.PostJobSteps` |
| 「Complete job」 | job outputs の評価、**孤児プロセスの kill** (`RUNNER_TRACKING_ID` の付いたもの) | `JobExtension.FinalizeJob` |
| 結果の送信 | `_work/_temp` の中身を消し、結果を送る。このあとで次のジョブを受け取る | `JobRunner.CompleteJobAsync` |

- ランナー自身は、終了 hook のあとで `_work/<p>`・HOME・TMPDIR を使わない (`Path.GetTempPath` と `HOME` を使うのはコンテナの機能だけで、macOS では動かない)。
  ランナーが自分のファイルを置くのは、`_work` の直下の `_temp`・`_actions`・`_tool`・`_PipelineMapping`・`_update` と、ランナーのディレクトリの `_diag` など。
  **終了 hook で片付けても、ランナーの後処理とは競合しない**
- ただし、終了 hook の時点では孤児プロセス (ジョブが裏で起こして残したもの) がまだ生きていて、片付けのあとに書き足すことがある。孤児は次のジョブの前に kill されている。
  そこで、**開始 hook でも同じ片付けをする**。強制終了・電源断で終了 hook の片付けが途中で止まったときも、ここで済む
- 片付けは「初期状態に戻す」だけで、印 (済んだかどうかのファイル) を持たない。何度やっても同じ状態になる
- 終了 hook: 片付けに失敗しても `exit 0` で終える (成功したジョブを失敗にしない)。原因は `::warning::` でジョブのログに出す
- 開始 hook: 受け口への `started` の追記を先に済ませ (状態の通知は今までどおり)、そのあと片付ける。片付けられなければ、原因と直し方を `::error::` でジョブのログに出し、
  0 以外で終える。**そのランナーでは、片付くまでジョブのステップを始めない** (ジョブは「Set up runner」で失敗になる)
- 再起動 (電源断) だけでは片付けない。次のジョブの開始 hook が片付ける。ジョブが来るまでは、中断したときのものが残る

#### 片付けるもの

ランナー `<名前>` について、パスはすべて `service.Layout` から決める (ジョブの指定したパスは使わない)。

| 場所 | 扱い |
|---|---|
| 作業領域 `/var/pochi/jobs/<名前>` | 根の中は `home`・`tmp` だけにする。`home`・`tmp` の中身を消し、`home/Documents`・`home/Library` を作り直す (すべて 0700)。無い・リンク・ファイルなら、名前だけ消して作り直す |
| 作業ディレクトリ `/var/pochi/runners/<名前>/_work` | 直下の、ランナーが管理するもの (`_actions`・`_temp`・`_tool`・`_PipelineMapping`・`_update`) のほかを消す (ソース・成果物・`node_modules`・仮想環境)。開始 hook では、いまのジョブの作業ディレクトリ `_work/<p>/<w>` とその親は残して中身を消す (ランナーが直前に作ったもので、消すとステップが作業ディレクトリを失う) |
| 触らないもの | ランナー本体と登録情報 (ランナーのディレクトリの `_work` 以外)・ほかのランナーの作業領域と作業ディレクトリ・`/var/pochi/runner-home`・標準環境 (#131・#132)。`_work/_tool` は消さずに、上限で回収する (3 本目) |

#### 外を消さない

- 消すのは `jobclean.Reset` (`internal/jobclean`) で、木を `os.Root` で開いて辿る。シンボリックリンクはたどらずリンクそのものを消し、根の外へ出る名前は拒まれる
  (リンクを差し替える競合があっても外へ出ない)
- 降りる前にボリューム (デバイス番号) を比べ、別のボリュームの mount 先には降りない (誤りにする)
- ジョブのユーザー (`_pochirunner`) として動き、root では動かない。ジョブが権限を絞ったディレクトリは、自分の持ち物なので 0700 に戻してから消す。
  それでも消せないもの (`chflags uchg` など) は誤りにして、ほかのものは消し続ける

#### どのランナーを片付けるか

- 共有の hook スクリプトから、隠しサブコマンド `pochi job-clean started|completed` (`/usr/local/bin/pochi`。配置のときにスクリプトの先頭へ書き込む) を呼ぶ。
  hook はもともと `_pochirunner` として走るので sudo は使わず、sudoers も変えない。`job-clean` は、`_pochirunner` として動いていなければ止まる
- ランナーは `RUNNER_NAME` で決める。hook の環境は、空の辞書に `runner`・`github` の文脈 (`RUNNER_NAME`・`GITHUB_WORKSPACE` など) を最後に上書きして作られ、
  ジョブの `GITHUB_ENV` は入らない (`JobHookProvider.RunHook`・`ScriptHandler`)。**ジョブは hook の `RUNNER_NAME`・`GITHUB_WORKSPACE` を変えられない**
- そのうえで、名前が pochi の付ける形で、印 (`runner.Manager.Get`) があり、`GITHUB_WORKSPACE` がそのランナーの作業ディレクトリの 2 段下にあることを確かめる。
  比べるのは作業ディレクトリ同士を、リンクを解いた形で行う (ランナーは自分の場所を `/private/var/...` で持つことがある)。合わなければ何も消さない

#### 既にある Mac

hook スクリプトは、これまでランナーを足すとき (`runner.Manager.Add`) にしか書き直されなかった。`pochi init` の隠しユーザーの段 (`pochi setup` から毎回通る) でも置き直す。
`.env` が指すパスは変わらず、ランナーは hook をジョブのたびに読むので、ランナーを起こし直さなくても次のジョブから効く。

### 道具のキャッシュ (3 本目)

#### 調べたこと (actions/runner 75697f7・actions/toolkit 0c3a9c3 の tool-cache)

- tool cache の場所はランナーのプロセスが決める。環境変数 `RUNNER_TOOL_CACHE` (などの別名) が無ければ `_work/_tool` で、
  「Set up job」で作ってから `runner.tool_cache` に入れる (`HostContext.GetDirectory(WellKnownDirectory.Tools)`・`JobRunner.cs`)
- ステップへ渡す `RUNNER_TOOL_CACHE` は、runner の文脈から、**ワークフローの `env:` を入れたあとで上書き**される
  (`NodeScriptActionHandler`・`ScriptHandler` の `GetRuntimeEnvironmentVariables`)。ワークフローからは差し替えられない
- toolkit の書式は `<tool>/<version>/<arch>/` と、入れ終わりの印 `<tool>/<version>/<arch>.complete`。入れる前に両方を消してから作り、
  `find` は印のあるものだけを返す。同じ版を 2 つのジョブが同時に入れると、片方が使っているものをもう片方が消す
- tool cache は `PATH` に入らない。setup-* の action が版を指定して呼ばれたときだけ、そのジョブの `PATH` に足される
- npm・pip・Go のモジュールとビルドのキャッシュは、ジョブの `HOME` (`~/.npm`・`~/Library/Caches/*`・`~/go`) に入り、2 本目の片付けで毎回消える

#### 残すもの

- **残すキャッシュは tool cache (`_work/_tool`) だけ。** ワークフローが setup-* に版を書いて初めて効くので、再利用を明示した形になっている。
  前のジョブが入れたものでも、版を指定した setup-* を通さなければ `PATH` に入らない
- npm・pip・Go などのパッケージのキャッシュは手元に残さない。ジョブをまたいで使うときは、ワークフローに `actions/cache` (と setup-* の `cache:`) を書き、
  GitHub の cache から戻す。戻すかどうかがワークフローに見えている
- `/var/folders` の利用者ごとの一時ディレクトリ (`confstr(_CS_DARWIN_USER_CACHE_DIR)` など) は片付けの外のまま。すべてのランナーのジョブが同じユーザーなので共有で、
  並行するジョブが使っているものを消さずに分ける手段が無い
- 中身が正しいかは確かめない (印と書式だけを見る)。研究室の信頼できるリポジトリを流す前提 (#135) で、tool cache に置かれたものは版を指定した setup-* を通してだけ効く

#### 置き場: ランナーごと、いまの `_work/_tool` のまま

- 共有にしない。toolkit は入れる前に同じ版を消すので、並行する 2 つのランナーが同じ版を入れると、使っているものを消し合う
- ランナーごとなら、回収する hook の時点で、そのキャッシュを使うジョブは動いていない (開始 hook はステップの前、終了 hook はステップと action の post のあと)。
  回収が使用中のものに当たらず、別のランナーのキャッシュには触らない
- 移さない。`RUNNER_TOOL_CACHE` で別の場所へ移すと、LaunchDaemon の作り直しと移行が要り、得るものが無い。
  作業領域 (`HOME`・`TMPDIR`) と、作業ディレクトリの片付けからは、もう分かれている (2 本目で `_tool` を残している)

#### 回収

`jobclean.Reset` が、片付けのあとで、`Target.ToolCache` の上限に収める。

| 項目 | 決めたこと |
|---|---|
| 単位 | `<tool>/<version>/<arch>` と印 `<arch>.complete` の組。入れた時刻は印の mtime。大きさは、中のファイル (とリンクそのもの) の大きさの和 |
| 書式に合わないもの | 印の無い `<arch>` (入れかけ)・ディレクトリの無い印・各段のファイルやリンク・知らない名前のファイルは消す。hook の時点では誰も入れていない。消えても次のジョブが入れ直すだけ。空になった `<version>`・`<tool>` も消す |
| 期限 | 入れてから **7 日** を過ぎたものを消す (ちょうどは残す)。使っていても消す。版の範囲指定 (`node-version: 24`) が古いパッチに留まり続けないため。公式のイメージも週ごとに更新される。atime は当てにならないので、最後に使った時刻は見ない |
| 容量 | ランナー 1 つにつき **5 GiB**。超えていれば、入れた時刻の古いもの (同じなら名前順) から、上限以下になるまで消す。Node・Go は 1 つ 200〜300 MB なので、ふつうは期限で入れ替わり、容量は暴走の歯止め |
| 時機 | 開始 hook と終了 hook の両方で、片付けと一緒に毎回。終了 hook で回るので、ジョブが来なくても、容量はジョブの終わりで上限以下になっている。期限切れは次のジョブの hook まで残る (ジョブが無い間は増えない) |
| 失敗 | 片付けと同じ。消せないもの (`chflags uchg`)・別のボリュームの mount 先は誤りにして、ほかは消し続ける。開始 hook ならそのジョブのステップを始めない。消すときは印を先に消すので、途中で止まっても、次は入れかけとして消える |
| 外を消さない | 片付けと同じく `os.Root` の上で辿り、リンクはたどらない。`_tool` 自体がリンク・ファイルなら、名前だけ消してディレクトリを作り直す |

- エージェントからは回さない。エージェント (`_pochi`) は `_pochirunner` の持ち物に触れず、そのために sudoers を増やさない
- 上限の値は定数 (`jobclean.DefaultToolCacheMaxBytes`・`DefaultToolCacheMaxAge`) で、設定は持たない。変えたい要望が来たら、設定を足す

#### 再利用を無効にする

- ジョブ単位: 最初のステップで `find "$RUNNER_TOOL_CACHE" -mindepth 1 -delete`。そのランナーのキャッシュなので、ほかのジョブに響かない。
  ワークフローの `env:` で `RUNNER_TOOL_CACHE` を差し替える方法は効かない (上の調べ)。新しいパッチを使いたいだけなら、setup-* の `check-latest: true`
- マシン単位 (管理者): `sudo -u _pochirunner find /var/pochi/runners/<名前>/_work/_tool -mindepth 1 -delete`

### 片付けの所要時間 (#254)

ジョブの前後に片付けが足す時間を測れるようにし、多数の小さいファイルを消す処理を見直すかを、測った値で決めた。

#### 測り方

- `jobclean.ResetWithStats` が、段ごと (作業領域 `Area`・作業ディレクトリ `Work`・道具のキャッシュ `ToolCache`) の所要時間 (壁時計) と、
  消した名前の数 (`Removed`。ファイル・リンク・ディレクトリ) を返す。`ToolCache` は調べた名前の延べ数 (`Scanned`) も返す。`Reset` はそれを呼んで捨てる
- `pochi job-clean` は、片付けを始めたら成功・失敗とも次の 1 行をジョブのログに出す。`::debug::` なので、デバッグログを有効にした再実行
  (「Re-run jobs」の「Enable debug logging」) でだけ見え、ふだんの「うまくいけば何も見えない」は変わらない。
  失敗のときは 1 行目の `::error`・`::warning` を保ち、原因と直し方のあとに出す。どのランナーかを確かめられずに片付けを始めなかったときは出さない

  ```text
  ::debug::pochi job-clean completed area=0.62ms,removed=2 work=587.03ms,removed=10002 toolcache=0.18ms,removed=0,scanned=0
  ```

- 出すのは段ごとの時間 (ミリ秒) と件数だけで、パス・ランナー名・リポジトリ名は出さない
- ベンチマークは `internal/jobclean/bench_test.go` (測り方は CONTRIBUTING.md の「片付けの所要時間」)。一時ディレクトリの中だけで木を作って消す。
  CI では回さない (`go test ./...` はベンチマークを走らせない)。Go の無い Mac へは `go test -c` のテストバイナリを持っていって測る
- 継続的な集計は #256、並列度の比較は #247 で扱う

#### 最適化の関門と判断

- 最適化は、**この Mac の 10,000 ファイルで、その段が 3 割以上かつ 100 ms 以上縮む**ときだけ入れる。外を消さない約束 (上の「外を消さない」) を崩す形は候補にしない
- 候補は、消す前の `Lstat` を省くこと: 先に `unlinkat` を試し、消せなければ (中身のあるディレクトリ・消せない印) 今の `Lstat`・ボリュームの確認の経路へ落ちる。
  すべての名前で先に消す形 (A) と、一覧 (`ReadDir`) がディレクトリでないと言う名前だけ先に消す形 (B) を測った
- **どちらも関門を満たさないので入れない** (下の表)。消す時間の大半はファイル 1 つの `unlink` (この Mac で約 60 µs) で、`Lstat` を省いても 1〜2 割しか縮まない
- 並列に消す・大きさを記録する・片方の hook だけで回すことは採らない (#254)

#### 測定値

**この Mac (Apple M3 Max・Mac15,8・Go 1.27.4・内蔵 SSD の APFS) 固有の値で、しきい値には使わない。** 2026-12-16。
ファイルは 256 バイト、深さ 8 は 1 つのディレクトリに 10 個ずつ。`-benchtime 3x -count 5` の中央値 (ミリ秒)。1 回ごとのぶれは大きい (同じ条件で 1.5 倍ほど)。

| ベンチマーク | 全体 | 作業ディレクトリ | 道具のキャッシュ | 作業領域 |
|---|---|---|---|---|
| 終了 hook 相当・1,000 ファイル・深さ 1 / 8 | 84 / 101 | 83 / 100 | 0.2 / 0.2 | 0.9 / 0.8 |
| 終了 hook 相当・10,000 ファイル・深さ 1 / 8 | 635 / 658 | 634 / 657 | 0.2 / 0.1 | 0.7 / 0.7 |
| 終了 hook 相当・30,000 ファイル・深さ 1 / 8 | 1,765 / 1,960 | 1,765 / 1,960 | 0.2 / 0.1 | 0.6 / 0.6 |
| 開始 hook 相当・期限内の tool cache 1,000 / 10,000 / 30,000 ファイル | 18 / 133 / 354 | 0.2 / 0.2 / 0.2 | 17 / 132 / 353 | 0.6 / 0.5 / 0.5 |
| 同時の終了 hook・1,000 ファイル・ランナー 1 / 2 / 4 (全体はすべて終わるまで、段はランナーごとの平均) | 74 / 89 / 125 | 73 / 87 / 123 | 0.1 / 0.1 / 0.2 | 0.6 / 0.7 / 0.9 |
| 同時の終了 hook・10,000 ファイル・ランナー 1 / 2 / 4 | 1,079 / 763 / 1,267 | 1,078 / 761 / 1,262 | 0.2 / 0.1 / 0.2 | 1.0 / 0.7 / 1.3 |

- 片付けの時間は、ほぼ作業ディレクトリの段 (消すファイルの数に比例) で決まる。作業領域の段はほぼ空なので 1 ms に満たない
- 開始 hook でも、期限内の tool cache の大きさを毎回数えるので、tool cache のファイルの数に比例して時間がかかる (10,000 ファイルで約 130 ms)
- 同時の片付けはぶれが大きく、ランナーの数との関係はこの値からは言えない (#247 で見る)

関門の判断 (終了 hook 相当・10,000 ファイル。変更前と候補を同じ条件で交互に 5 回ずつ測った中央値。作業ディレクトリの段、ミリ秒):

| 深さ | 変更前 | A (すべて先に消す) | B (ディレクトリでないものだけ先に消す) |
|---|---|---|---|
| 1 | 587 | 564 (−4 %・−23 ms) | 526 (−10 %・−62 ms) |
| 8 | 755 | 640 (−15 %・−115 ms) | 620 (−18 %・−135 ms) |

## 影響

- 並行して動く 2 つのランナーのジョブは、`HOME` と `TMPDIR` を共有しなくなる。片方の `~/` に書いたものは、もう片方から見えない
- 1 つのランナーの中でも、ジョブをまたいで残らない (2 本目)。先のジョブが HOME に入れたコマンド・`git config --global`・ソース・一時ファイルは、次のジョブから見えない。
  `_work/_tool` (setup-* の action のキャッシュ) だけは、入れてから 7 日・5 GiB まで残る (3 本目)
- tool cache の容量は、ランナーの数 × 5 GiB まで使いうる。同じ道具でもランナーごとに 1 度ずつ取り、7 日ごとに取り直す
- setup-* が範囲指定の版 (`node-version: 24`) で手元のものを使うと、入れてから最大 7 日、新しいパッチが出ても古いものを使う
- ジョブの前後に、作業領域と作業ディレクトリを消す時間がかかる (`node_modules` が大きいほど長い)。開始 hook は、ほぼ空のものを確かめるだけで済む
- 片付けられない状態 (消せないファイル・mount) になると、管理者が直すまで、そのランナーのジョブは「Set up runner」で失敗し続ける。直し方はジョブのログに出る
- ランナー (.NET) のプロセスが TMPDIR に置く診断用のソケット (`dotnet-diagnostic-*`・`clr-debug-pipe-*`) も消える。ランナーに診断の道具をつなげなくなるだけで、動作には響かない
- pochi を、`job-clean` を持たない前の版へ手で戻すと、新しい hook が呼ぶコマンドが無く、ジョブが「Set up runner」で失敗する (`sudo pochi setup` をやり直すよう表示する)
- 更新した Mac では、ランナーごとの `HOME` が空から始まる。これまで共有のホームに入っていたもの (Playwright のブラウザ・`~/.npm` など) は、
  ランナーごとに取り直しになる
- `pochi doctor` の `data-permissions` は、`/var/pochi/jobs` も見る (`Dirs` に入れたので、項目の id は変えない)。`sudo pochi uninstall` は `/var/pochi` ごと消すので、作業領域も消える

## まだ確かめていないこと

- 更新後の実際のジョブで、`echo $HOME $TMPDIR` がランナーごとに違うこと
- `CFFIXED_USER_HOME` を渡したランナーで、Java の `user.home` (Processing のビルド) がジョブの `HOME` を指すこと。
  `/var/pochi/runner-home` に `Documents` が無くても通ること (#240)
- 2 つのランナーで同時に流したジョブで、片方が `~/` に書いたものがもう片方から見えないこと
- `TMPDIR` を渡しても、道具が `/var/folders` の利用者ごとの一時ディレクトリ (`confstr(_CS_DARWIN_USER_TEMP_DIR)`) を使うことがある。どの道具がそうかは実機で見る
  (そこは片付けの外。2 本目でも消さない)
- 連続する 2 つのジョブで、先のジョブが `~/`・`$TMPDIR`・作業ディレクトリに置いたもの、`~/.local/bin` に入れたコマンド、`git config --global` が後のジョブから見えないこと
- 失敗したジョブ・キャンセルしたジョブのあとも片付くこと
- 終了 hook の片付けの途中でランナーを止めた (電源断の代わり) あと、次のジョブの開始 hook で片付き、ステップが始まること
- 消せないファイル (`chflags uchg`) を置くと、次のジョブが「Set up runner」で止まり、表示された直し方で戻ること
- ジョブが裏で残したプロセスが終了 hook のあとに書き足したものが、次のジョブの開始 hook で消えること
- 実際のランナーで、`GITHUB_WORKSPACE` がどちらの形 (`/var/...`・`/private/var/...`) で届いても照合が通ること
- setup-node で入れた版を、次のジョブが取り直さずに使うこと (回収が印を消していないこと)。setup-go・setup-uv の書式も `<tool>/<version>/<arch>` と印であること
- 印の mtime を 8 日前にすると、次のジョブの開始 hook で消え、setup-node が入れ直すこと
- 上限を超える量を入れると、終了 hook で古いものから消えること (上限は定数なので、実機では大きな版をいくつか入れて mtime をずらして見る)
- 2 つのランナーで同時にジョブを流しても、互いの tool cache が消えないこと
- hook の出力の `::debug::` の行が、ランナーで「Enable debug logging」の再実行のときだけ表示されること (#254)
- 性能の違う複数の Mac と実際のジョブでの、段ごとの寄与と変更前後の比較。ファイルキャッシュが冷えた状態 (再起動の直後) での値 (#254。上の測定値は 1 台の、温まった状態のもの)

## 根拠

- GitHub の文書 [Running scripts before or after a job](https://docs.github.com/en/actions/how-tos/manage-runners/self-hosted-runners/run-scripts):
  開始 hook が 0 以外で終わるとジョブは走らず失敗になる。終了 hook はワークフローのステップがすべて走ったあと、ジョブが完了する前に走る。時間制限は無い
- actions/runner のソース (75697f7): `src/Runner.Worker/JobExtension.cs` (`InitializeJob`・`FinalizeJob`)・`JobHookProvider.cs`・`JobRunner.cs`・
  `StepsRunner.cs`・`ExecutionContext.cs` (`PostJobSteps`)・`ActionManager.cs`・`PipelineDirectoryManager.cs`・`TempDirectoryManager.cs`・`Handlers/ScriptHandler.cs`・
  `Handlers/NodeScriptActionHandler.cs`・`RunnerContext.cs`・`src/Runner.Common/HostContext.cs` (tool cache の場所)
- actions/toolkit の `packages/tool-cache/src/tool-cache.ts` (0c3a9c3。`find`・`_createToolPath`・`_completeToolPath`・`_getCacheDirectory`): tool cache の書式と印

- #135 の本文 (共有のホームを消すと並行ジョブを壊すので、先にランナーごとに書き込み先を分ける)
- [0036](0036-separate-runner-user.md) の `Documents`・`Library` の扱い (ジョブの持ち物は、ジョブのユーザーとして無いものだけ作る)
