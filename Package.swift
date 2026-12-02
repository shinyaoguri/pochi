// swift-tools-version: 6.2
// tools-version は CI の macOS ランナー (ci.yml の `swift` ジョブ) に入っている Xcode で通る版に合わせる。
// 上げるときは runs-on のイメージが持つ Xcode の Swift 版を先に確かめる。

import PackageDescription

let package = Package(
    name: "pochi",
    // 対象 OS は macOS だけ (docs/decisions/0002)
    platforms: [
        .macOS(.v15)
    ],
    products: [
        .executable(name: "pochi", targets: ["pochi"]),
        .executable(name: "PochiDisplay", targets: ["PochiDisplay"]),
        .library(name: "PochiKit", targets: ["PochiKit"]),
    ],
    dependencies: [
        .package(url: "https://github.com/apple/swift-argument-parser", from: "1.8.2")
    ],
    targets: [
        // CLI と `pochi agent` を 1 つのバイナリにまとめる (docs/design/overview.md)
        .executableTarget(
            name: "pochi",
            dependencies: [
                "PochiKit",
                .product(name: "ArgumentParser", package: "swift-argument-parser"),
            ]
        ),
        // CLI・エージェント・表示アプリが共有する型
        .target(name: "PochiKit"),
        // 表示アプリの殻 (中身は M4)
        .executableTarget(
            name: "PochiDisplay",
            dependencies: ["PochiKit"]
        ),
        .testTarget(
            name: "PochiKitTests",
            dependencies: ["PochiKit"]
        ),
    ]
)
