// swift-tools-version: 5.9
import PackageDescription

let package = Package(
    name: "BuddyGatewayApp",
    platforms: [
        .macOS(.v14)
    ],
    products: [
        .executable(name: "BuddyGateway", targets: ["BuddyGatewayApp"])
    ],
    targets: [
        .executableTarget(
            name: "BuddyGatewayApp",
            path: "Sources/BuddyGatewayApp"
        )
    ]
)
