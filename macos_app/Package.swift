// swift-tools-version:5.9
import PackageDescription

let package = Package(
    name: "NikonImageTransfer",
    platforms: [.macOS(.v13)],
    targets: [.executableTarget(name: "NikonImageTransfer")]
)
