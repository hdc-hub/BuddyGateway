// swift-tools-version: 5.9
import PackageDescription

let package = Package(
    name: "BuddyGatewayApp",
    platforms: [
        .macOS(.v14)
    ],
    products: [
        .executable(name: "BuddyGateway", targets: ["BuddyGatewayApp"]),
        .library(name: "BuddyGatewayPaths", targets: ["BuddyGatewayPaths"]),
    ],
    targets: [
        .target(
            name: "BuddyGatewayPaths",
            path: "Sources/BuddyGatewayPaths"
        ),
        .executableTarget(
            name: "BuddyGatewayApp",
            dependencies: ["BuddyGatewayPaths"],
            path: "Sources/BuddyGatewayApp"
        ),
        .testTarget(
            name: "BuddyGatewayPathsTests",
            dependencies: ["BuddyGatewayPaths"],
            path: "Tests/BuddyGatewayPathsTests"
        ),
    ]
)
