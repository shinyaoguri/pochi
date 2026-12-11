# display/

表示側 (pochi の表示アプリ) へ渡すファイルを置くディレクトリです。
pochi のエージェントは中身を解釈せず、この Mac の表示アプリへそのまま配ります。

- `display.json` — どのシーンとキャラクターを、どう重ねるか
- `characters/<名前>/` — キャラクターパック (`character.json` とスプライトシート)
- `scenes/<名前>/` — シーンパック (`scene.json` と背景・アイテムの画像)

置かなければ、表示アプリに同梱の標準素材で描きます。置くのは JSON と画像だけにします (コードは動きません)。
書式は [キャラクターパックとシーンパック](https://github.com/shinyaoguri/pochi/blob/main/docs/design/character-pack.md) を参照してください。
書き方の誤りや、参照する画像が無いことは `pochi validate` が見つけます。

トークンや秘密鍵はここにも置きません (`pochi validate` が弾きます)。
