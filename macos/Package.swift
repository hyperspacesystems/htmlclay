// swift-tools-version: 5.10
import PackageDescription

let package = Package(
    name: "HTMLClayPreview",
    platforms: [.macOS(.v14)],
    products: [
        .library(name: "HTMLFileAppHost", type: .dynamic, targets: ["HTMLFileApp"]),
    ],
    targets: [
        .target(name: "PreviewCore"),
        .target(name: "PreviewUI", dependencies: ["PreviewCore"]),
        .target(name: "AppShell", dependencies: ["PreviewCore", "PreviewUI"]),
        .target(name: "SparkleBridge", path: "Sources/SparkleBridge", publicHeadersPath: "include", linkerSettings: [.linkedFramework("AppKit")]),
        .executableTarget(name: "HTMLClayPreview", dependencies: ["PreviewCore", "PreviewUI", "AppShell"]),
        .executableTarget(name: "HTMLClay", dependencies: ["PreviewCore", "PreviewUI", "AppShell", "SparkleBridge"]),
        .target(name: "HTMLFileApp"),
        .target(name: "HTMLFileAppLoaderCore", linkerSettings: [.linkedFramework("CoreServices"), .linkedFramework("Security")]),
        .executableTarget(name: "HTMLFileAppLoader", dependencies: ["HTMLFileAppLoaderCore"]),
        .testTarget(name: "PreviewCoreTests", dependencies: ["PreviewCore"]),
        .testTarget(name: "HTMLFileAppTests", dependencies: ["HTMLFileApp"], exclude: ["Fixtures"]),
        .testTarget(name: "HTMLFileAppLoaderTests", dependencies: ["HTMLFileAppLoaderCore"]),
        .testTarget(name: "PreviewUITests", dependencies: ["PreviewCore", "PreviewUI"]),
        .testTarget(name: "SparkleBridgeTests", dependencies: ["SparkleBridge"]),
        .testTarget(name: "AppShellTests", dependencies: ["PreviewCore", "PreviewUI", "AppShell"]),
    ]
)
