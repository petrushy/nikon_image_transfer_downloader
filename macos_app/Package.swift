// swift-tools-version:5.9
import PackageDescription

let package = Package(
    name: "ImageTransferForNikon",
    platforms: [.macOS(.v13)],
    targets: [.executableTarget(name: "ImageTransferForNikon")]
)
