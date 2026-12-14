# 0040. ジョブの HOME と一時ファイルの置き場をランナーごとに分ける

## 状態

採用 (2026-12-14)。経緯は #135。[0036](0036-separate-runner-user.md) の「ジョブの `HOME` は `/var/pochi/runner-home`」を改める。
#135 を 3 本の PR に分けた 1 本目で、この ADR はその決定と、残りの 2 本の向きを残す。2 本目・3 本目で決めたことは、ここへ書き足す。
**実機ではまだ確かめていない** (「まだ確かめていないこと」)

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
  ジョブにはもう渡さない
- **これまでのジョブが残した中身は、自動では消さない。** 何がどのジョブのものか分からないため (#135)。ガイドに、確かめてから消してよいことを書く
- 中に `Documents`・`Library` を作るのもやめる (作業領域の `home` に移した)。既にあるものはそのまま

### 2 本目・3 本目の向き (まだ決定ではない)

- **清掃** (2 本目): ジョブの終了後に作業領域の `home`・`tmp` を初期状態に戻し、次のジョブの開始前 (job-started hook。[0018](0018-job-hook-inbox.md)) にも確かめる。
  電源断などで清掃が途中で止まっても、次のジョブのステップの前にやり直し、戻せなければそのランナーでは次のステップを始めない。
  job-completed hook はジョブの完了前に走るので、actions/runner の後処理と競合しない時機を実機で確かめてから決める
- **キャッシュ** (3 本目): 再利用を明示したものだけを作業領域の外に置き、容量と保存期間で回収する

## 影響

- 並行して動く 2 つのランナーのジョブは、`HOME` と `TMPDIR` を共有しなくなる。片方の `~/` に書いたものは、もう片方から見えない
- 1 つのランナーの中では、まだジョブをまたいで残る (2 本目で片付ける)
- 更新した Mac では、ランナーごとの `HOME` が空から始まる。これまで共有のホームに入っていたもの (Playwright のブラウザ・`~/.npm` など) は、
  ランナーごとに取り直しになる
- `pochi doctor` の `data-permissions` は、`/var/pochi/jobs` も見る (`Dirs` に入れたので、項目の id は変えない)。`sudo pochi uninstall` は `/var/pochi` ごと消すので、作業領域も消える

## まだ確かめていないこと

- 更新した Mac で、既にあるランナーが新しい `HOME`・`TMPDIR` で起動し、ジョブの `echo $HOME $TMPDIR` がランナーごとに違うこと
- 2 つのランナーで同時に流したジョブで、片方が `~/` に書いたものがもう片方から見えないこと
- `TMPDIR` を渡しても、道具が `/var/folders` の利用者ごとの一時ディレクトリ (`confstr(_CS_DARWIN_USER_TEMP_DIR)`) を使うことがある。どの道具がそうかは実機で見る

## 根拠

- #135 の本文 (共有のホームを消すと並行ジョブを壊すので、先にランナーごとに書き込み先を分ける)
- [0036](0036-separate-runner-user.md) の `Documents`・`Library` の扱い (ジョブの持ち物は、ジョブのユーザーとして無いものだけ作る)
