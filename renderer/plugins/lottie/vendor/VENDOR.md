# 同梱したライブラリ

`lottie` プラグインが使う lottie-web です。決めた根拠は [ADR-0049](../../../../docs/decisions/0049-lottie-plugin.md)。手で書き換えません。

| | |
|---|---|
| ライブラリ | [lottie-web](https://github.com/airbnb/lottie-web) 5.13.0 |
| ライセンス | MIT (原文は [LICENSE.md](LICENSE.md)) |
| 取得元 | `https://registry.npmjs.org/lottie-web/-/lottie-web-5.13.0.tgz` |
| tarball の照合 | npm の registry の `dist.integrity`: `sha512-+gfBXl6sxXMPe8tKQm7qzLnUy5DUPJPKIyRHwtpCpyUEYjHYRJC/5gjUvdkuO2c3JllrPtHXH5UJJK8LRYl5yQ==` |
| 同梱したファイル | tarball の `package/build/player/esm/lottie_light.min.js` を `lottie_light.js` に、`package/LICENSE.md` を `LICENSE.md` に (中身はそのまま) |
| `lottie_light.js` の sha256 | `f25f2342b7d307ed8b59907db43328b55f2b504780c6744b023d9249a0bc1a81` |

light 版は SVG で描き、式 (expressions) を評価しません (`eval`・`new Function` を含まない)。
`lottie.version` は配布物のまま `[[BM_VERSION]]` (ESM の版は埋め込まれていない) なので、版はこの表で見ます。

## 取り直すとき

1. `npm view lottie-web@<版> dist.tarball dist.integrity` で取得元と照合値を調べる
2. tarball を取り、照合する (`openssl dgst -sha512 -binary <tarball> | base64` が `dist.integrity` の `sha512-` のあとと一致すること)
3. 上の 2 つのファイルを写し、`shasum -a 256 lottie_light.js` の値とこの表を直す
4. `node --test 'renderer/test/*.test.js'` (sha256 と、`eval`・`new Function` を含まないことを確かめる) と、`?mock=demo&display=lottie` で描けることを確かめる
