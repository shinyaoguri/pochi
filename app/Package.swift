// swift-tools-version: 6.2
// tools-version は CI の macOS ランナー (ci.yml の `app` ジョブ) に入っている Xcode で通る版に合わせる。

import PackageDescription

// ブラウザと独立したメニューバー。依存は持たない (ADR-0386)。
let package = Package(
    name: "PochiDisplay",
    platforms: [
        .macOS(.v13)
    ],
    targets: [
        // 画面を出さずにテストできる部分
        .target(name: "PochiDisplayCore"),
        // AppKit を使うメニューバー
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
