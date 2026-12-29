// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "Macos",
    platforms: [.macOS(.v13)],
    products: [.library(name: "Macos", type: .dynamic, targets: ["Macos"])],
    dependencies: [],
    targets: [
        .target(
            name: "Macos",
            linkerSettings: [
                .linkedFramework("AVFoundation"),
                .linkedFramework("CoreAudio"),
                .linkedFramework("AudioToolbox"),
                .linkedFramework("IOKit"),
                .linkedFramework("CoreGraphics"),
                .linkedFramework("ApplicationServices"),
                .linkedFramework("AppKit"),
                .linkedFramework("CoreBluetooth"),
            ]
        ),
    ],
    swiftLanguageModes: [.v5]
)
