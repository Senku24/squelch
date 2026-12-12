// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "SquelchContracts",
    platforms: [
        .iOS(.v17),
        .macOS(.v13)
    ],
    products: [
        .library(
            name: "SquelchContracts",
            targets: ["SquelchContracts"]
        )
    ],
    targets: [
        .target(
            name: "SquelchContracts",
            path: "Sources/SquelchContracts"
        ),
        .testTarget(
            name: "SquelchContractsTests",
            dependencies: ["SquelchContracts"],
            path: "Tests/SquelchContractsTests"
        )
    ]
)
