// swift-tools-version: 6.2
// tools-version は CI の macOS ランナー (ci.yml の `app` ジョブ) に入っている Xcode で通る版に合わせる。

import PackageDescription

// 表示アプリの殻 (docs/decisions/0029)。依存は持たない。
// .app への組み立ては scripts/build-app.sh が行う。
let package = Package(
    name: "PochiDisplay",
    platforms: [
        .macOS(.v15)
    ],
    targets: [
        // 画面を出さずにテストできる部分
        .target(name: "PochiDisplayCore"),
        // AppKit・WebKit・IOKit に触る薄い部分
        .executableTarget(
            name: "PochiDisplay",
            dependencies: ["PochiDisplayCore"]
        ),
        .testTarget(
            name: "PochiDisplayCoreTests",
            dependencies: ["PochiDisplayCore"]
        ),
        .testTarget(
            name: "PochiDisplayTests",
            dependencies: ["PochiDisplay"]
        ),
    ]
)
