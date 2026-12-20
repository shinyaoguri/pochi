# 保守の前にランナーを休止する

ランナーにした Mac を再起動したり、道具を更新したりする前に、実行中のジョブを終わらせてからランナーを止めます。
決め方の根拠は [ADR-0060](../decisions/0060-maintenance-drain.md) にあります。

`sudo pochi service stop` は実行中のジョブを待たずに止めるので、ジョブが失敗します。急いで止めたいときだけ使います。

## 始める前に

- organization が GitHub Team 以上のプランであること。runner group を追加で作るためです (Free では試していません)
- この Mac のランナーが、すべて同じ organization に登録されていること

## 休止する

```bash
sudo pochi maintenance on
```

次の順に進みます。

1. この Mac のランナーを全部、どのリポジトリからも使えない runner group `pochi-maintenance` へ移す。新しいジョブは来なくなり、実行中のジョブは続く
2. 実行中のジョブが終わり、60 秒を超えて空いたままなのを確かめる
3. ランナーを止める

**「保守してよい状態です」と出たら、保守を始められます。** それ以外で終わったときは、まだ始めないでください。

- 待つのは最長 6 時間です。変えるには `--timeout 30m` のように渡します
- 期限が来たときと、Ctrl-C で止めたときも、新しいジョブは受け取らないままです。もう一度 `on` を実行すると続きから待ち、`off` で元に戻ります
- 行う操作だけを見るには `--dry-run` を付けます
- 待っているジョブは GitHub に残ります。ほかに使えるランナーがあれば、そちらで動きます (GitHub は、24 時間始まらなかったジョブを失敗にします)

初めて使うと、organization に runner group `pochi-maintenance` が 1 つできます。ほかの Mac や、[ランナーの入れ直し](update.md#ランナーの入れ直しが要る版)でも使うので、再開しても消しません。
**この group にリポジトリを足さないでください。** 足されていると、休止できないので止まります。

## 元に戻す

```bash
sudo pochi maintenance off
```

ランナーを起こし、元の runner group に戻します。休止の前から止めてあったランナーは、止めたままです。

**再起動しても、`off` を実行するまで休止は続きます。** 戻し忘れに気付けるよう、休止している間は `pochi doctor` とローカル表示の隅の印が警告します
([設定の抜けを調べる](doctor.md))。

## 様子を見る

```bash
pochi maintenance status
```

休止を始めた時刻と、ランナーごとの様子・戻す先の runner group を表示します。
「休止の途中です」と出たら、止まっていないランナーがあります。まだ保守を始めず、もう一度 `on` を実行してください。

## 休止している間

- 設定リポジトリでランナーの台数やラベルを変えても、反映は再開したあとになります
- `sudo pochi setup` は何も変えずに止まります。pochi の更新や修復は、休止の前か、元に戻したあとに行います
- ローカル表示では、ランナーが未接続になります

## うまくいかないとき

| 表示 | すること |
|---|---|
| runner group を扱う権限が無い | GitHub App の権限 (organization の Self-hosted runners: Read and write) を確かめる。organization のプランが Free なら、runner group を追加できない見込みで、この方法は使えない |
| 別の organization に登録したランナーがある | 表示されたランナーを `pochi runner remove` で外してから、やり直す |
| 休止に使う runner group が、どのリポジトリからも使えない設定になっていない | 表示された URL を organization の管理者が開き、Repository access を Selected repositories の 0 件にしてから、やり直す |
| 期限までに、ランナーが空いたと確かめられなかった | 長いジョブが残っている。もう一度 `on` を実行して待つか、GitHub の画面でジョブを止める |
| 元の runner group が無い | 休止の間に group が消されている。表示された URL で、ランナーを使う group へ移してから、`off` をやり直す |
| ほかの pochi setup・init・maintenance が動いています、前に始めた段がまだ動いています | 終わるのを待って、やり直す |
| ランナーの入れ直しが途中で止まっています | `sudo pochi setup` が途中で止まり、受付が止まったままのランナーがある。`sudo pochi setup` をやり直して元に戻してから、`on` を実行する ([ランナーの入れ直しが要る版](update.md#ランナーの入れ直しが要る版)) |
| 起こせなかったランナーがあります | ほかのランナーは再開している。`pochi service status` で様子を見て、`sudo pochi service start runner/<名前>` で起こす |
| 休止の記録を読めない | 表示のとおりに `maintenance.json` を消して `off` を実行すると、登録したときの runner group に戻る。止まっているランナーは `sudo pochi service start runner/<名前>` で起こす |
