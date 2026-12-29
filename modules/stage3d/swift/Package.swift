// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "Stage3d",
    platforms: [.macOS(.v13)],
    products: [.library(name: "Stage3d", type: .dynamic, targets: ["Stage3d"])],
    targets: [
        .target(
            name: "Stage3d",
            resources: [.copy("Resources/rc003.usdz")],
            linkerSettings: [
                .linkedFramework("SceneKit"),
                .linkedFramework("Metal"),
                .linkedFramework("IOSurface"),
                .linkedFramework("CoreVideo"),
                .linkedFramework("AppKit"),
            ]
        ),
    ],
    swiftLanguageModes: [.v5]
)
