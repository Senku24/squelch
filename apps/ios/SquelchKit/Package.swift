// swift-tools-version: 6.0
import PackageDescription

// SquelchKit: everything in the iOS app that does not need UIKit-only frameworks
// (MapLibre, RevenueCat, ActivityKit). `swift build` / `swift test` run on macOS.
let package = Package(
    name: "SquelchKit",
    platforms: [.iOS(.v17), .macOS(.v14)],
    products: [
        .library(name: "SquelchCore", targets: ["SquelchCore"]),
        .library(name: "SquelchUI", targets: ["SquelchUI"]),
    ],
    dependencies: [
        .package(name: "SquelchContracts", path: "../../../packages/contracts/swift"),
    ],
    targets: [
        .target(
            name: "SquelchCore",
            dependencies: [.product(name: "SquelchContracts", package: "SquelchContracts")]
        ),
        .target(
            name: "SquelchUI",
            dependencies: ["SquelchCore"]
        ),
        .testTarget(
            name: "SquelchCoreTests",
            dependencies: ["SquelchCore"]
        ),
        .testTarget(
            name: "SquelchUITests",
            dependencies: ["SquelchUI", "SquelchCore"]
        ),
    ]
)
