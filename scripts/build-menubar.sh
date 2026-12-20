#!/usr/bin/env bash
# リリース版の Go バイナリに埋め込む、ウィンドウを持たない Swift 実行ファイル (ADR-0386)。
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
args=(--package-path app --configuration release --arch arm64)
swift build "${args[@]}" --product PochiDisplay
src="$(swift build "${args[@]}" --show-bin-path)/PochiDisplay"
codesign --verify --strict "$src"
test "$(lipo -archs "$src")" = arm64
test "$(vtool -show-build "$src" | awk '$1 == "minos" {print $2}')" = 13.0
# go:embed は Go ファイルのあるディレクトリ以下を読む。
cp "$src" cmd/pochi/pochi-menubar
