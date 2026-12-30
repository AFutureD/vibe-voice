import AppKit
import CoreVideo
import Darwin
import Foundation
import ImageIO
import IOSurface
import Metal
import SceneKit
import simd

func makeStage() throws -> any Stage {
    try NativeStage3d()
}

private final class SurfaceSlot: @unchecked Sendable {
    let surface: IOSurfaceRef
    let texture: MTLTexture
    var inFlight: Bool = false

    init(surface: IOSurfaceRef, texture: MTLTexture) {
        self.surface = surface
        self.texture = texture
    }
}

final class NativeStage3d: Stage, @unchecked Sendable {
    private static let ringSize = 5
    private static let minRenderDimension = 64
    private static let maxRenderDimension = 1600
    private static let standardPressDepthMeters: Float = 0.00055
    private static let rockerPressDepthMeters: Float = 0.00025
    private static let dpadTiltRadians: Float = 2.5 * .pi / 180.0
    private static let volumeTiltRadians: Float = 2.2 * .pi / 180.0
    private static let dpadCenter = simd_float3(0.0, 0.04101, 0.00501)
    private static let volumeCenter = simd_float3(0.00786, 0.01048, 0.00503)

    private static let standardButtonNodes: [String: String] = [
        "power": "Btn_Power",
        "voice": "Btn_Voice",
        "ok": "Btn_OK",
        "back": "Btn_Back",
        "home": "Btn_Home",
        "menu": "Btn_Menu",
        "tv": "Btn_TV",
    ]

    private static let frostedMetalButtonNodes: Set<String> = [
        "Btn_Power",
        "Btn_Voice",
    ]

    private static let matteStandardButtonNodes: Set<String> = [
        "Btn_OK",
        "Btn_Back",
        "Btn_Home",
        "Btn_Menu",
        "Btn_TV",
    ]

    private static let nodeToStandardButton: [String: String] = [
        "Btn_Power": "power",
        "Btn_Voice": "voice",
        "Btn_OK": "ok",
        "Btn_Back": "back",
        "Btn_Home": "home",
        "Btn_Menu": "menu",
        "Btn_TV": "tv",
    ]

    private static let bodyNodeNames: Set<String> = [
        "Remote_Body_Shell",
        "Inner_Socket_Backing",
        "Bottom_EndCap",
        "Top_EndCap",
        "USBC_Cavity",
        "USBC_Tongue",
        "Bottom_LED",
    ]

    private static let hitNodeNames: Set<String> = {
        var names = bodyNodeNames
        for nodeName in nodeToStandardButton.keys {
            names.insert(nodeName)
        }
        names.insert("Btn_DPad_Ring")
        names.insert("Btn_Volume_Rocker")
        return names
    }()

    // Lock hierarchy: renderLock -> stateLock (stateLock is a strict leaf lock; never call
    // SceneKit, Metal, or Go callbacks while holding stateLock, preventing any ABBA deadlock
    // between SCNRenderer's internal in-flight semaphore and Metal's completion queue).
    private let renderLock = NSLock()
    private let stateLock = NSLock()
    private let device: MTLDevice
    private let commandQueue: MTLCommandQueue
    private let scene: SCNScene
    private let pivotNode: SCNNode
    private let cameraNode: SCNNode
    private let camera: SCNCamera
    private let renderer: SCNRenderer
    private let tileStorageMode: MTLStorageMode

    private var cachedNodes: [String: SCNNode] = [:]
    private var baseTransforms: [String: simd_float4x4] = [:]
    private var cachedMaterials: [String: [SCNMaterial]] = [:]

    private var attachedTexture: NativeTexture?
    private var slots: [SurfaceSlot] = []
    private var nextSlotIndex: Int = 0
    private var msaaTexture: MTLTexture?
    private var depthTexture: MTLTexture?
    private var ringWidth: Int = 0
    private var ringHeight: Int = 0
    private var lastViewportWidth: Int = 0
    private var lastViewportHeight: Int = 0
    private var frameTime: CFTimeInterval = 0
    private var renderGeneration: UInt64 = 0
    private var closed: Bool = false

    init() throws {
        guard let device = MTLCreateSystemDefaultDevice(),
              let queue = device.makeCommandQueue() else {
            throw Stage3dError.metalUnavailable
        }
        self.device = device
        self.commandQueue = queue
        self.tileStorageMode = device.supportsFamily(.apple1) ? .memoryless : .private

        guard let modelURL = Self.resolveModelURL() else {
            throw Stage3dError.modelNotFound
        }

        let loadedScene: SCNScene
        do {
            loadedScene = try SCNScene(url: modelURL, options: [.checkConsistency: true])
        } catch {
            throw Stage3dError.modelNotFound
        }
        self.scene = loadedScene

        // Wrap all USDZ root children inside a dedicated pivot node for clean orbit rotation.
        let pivot = SCNNode()
        pivot.name = "RemotePivot"
        for child in loadedScene.rootNode.childNodes {
            pivot.addChildNode(child)
        }
        loadedScene.rootNode.addChildNode(pivot)
        self.pivotNode = pivot

        // Transparent premultiplied background + calibrated 360° studio light-tent IBL.
        loadedScene.background.contents = NSColor.clear
        if let envImage = Self.makeStudioEnvironment(width: 512, height: 256) {
            loadedScene.lightingEnvironment.contents = envImage
            loadedScene.lightingEnvironment.intensity = 2.38
        }

        // Balanced 360° directional studio lights calibrated for bead-blasted anodized aluminum
        // + matte-black buttons. Front key sits high-left for velvety diagonal satin sheen and crisp
        // button bevel catchlights; gentle high-rear rim light stays well above grazing half-vectors
        // so side-3/4 views (yaw ≈ ±105°..±120°) never blow out into mirror glare or drop to charcoal.
        Self.addDirectionalLight(
            to: loadedScene.rootNode,
            position: SCNVector3(-0.48, 0.38, 0.28),
            intensity: 450,
            color: NSColor(red: 0.998, green: 0.999, blue: 1.0, alpha: 1.0)
        )
        Self.addDirectionalLight(
            to: loadedScene.rootNode,
            position: SCNVector3(0.42, -0.04, 0.24),
            intensity: 245,
            color: NSColor(red: 0.985, green: 0.992, blue: 1.0, alpha: 1.0)
        )
        Self.addDirectionalLight(
            to: loadedScene.rootNode,
            position: SCNVector3(0.0, -0.40, 0.24),
            intensity: 240,
            color: NSColor(red: 0.995, green: 0.997, blue: 1.0, alpha: 1.0)
        )
        Self.addDirectionalLight(
            to: loadedScene.rootNode,
            position: SCNVector3(0.0, 0.58, -0.32),
            intensity: 180,
            color: NSColor(red: 0.99, green: 0.995, blue: 1.0, alpha: 1.0)
        )

        // HDR camera with deterministic fixed exposure (wantsExposureAdaptation = false prevents
        // transparent-backdrop auto-exposure from creeping up over time and blowing out the silver).
        let cam = SCNCamera()
        cam.fieldOfView = 30
        cam.zNear = 0.005
        cam.zFar = 5.0
        cam.wantsHDR = true
        cam.wantsExposureAdaptation = false
        cam.exposureOffset = -0.24
        cam.minimumExposure = -1.0
        cam.maximumExposure = 1.0

        let camNode = SCNNode()
        camNode.name = "StageCamera"
        camNode.camera = cam
        camNode.position = SCNVector3(0, 0, 0.33)
        camNode.look(at: SCNVector3Zero)
        loadedScene.rootNode.addChildNode(camNode)
        self.camera = cam
        self.cameraNode = camNode

        let scnRenderer = SCNRenderer(device: device, options: nil)
        scnRenderer.scene = loadedScene
        scnRenderer.pointOfView = camNode
        scnRenderer.autoenablesDefaultLighting = false
        self.renderer = scnRenderer

        applyFrostedAluminumFinish()
        cacheInteractiveNodes()
        installButtonHighlightShaders()
    }

    // MARK: - Stage Protocol

    func attach(tex: NativeTexture) throws {
        stateLock.lock()
        defer { stateLock.unlock() }
        guard !closed else { throw NativeError.closed }
        attachedTexture = tex
    }

    func render(params: RenderParams) throws {
        renderLock.lock()
        defer { renderLock.unlock() }

        stateLock.lock()
        let isClosed = closed
        let targetTexture = attachedTexture
        stateLock.unlock()

        guard !isClosed else { throw NativeError.closed }
        guard let targetTexture else {
            throw Stage3dError.notAttached
        }
        guard params.widthPx > 0, params.heightPx > 0 else {
            throw Stage3dError.invalidSize
        }

        let width = Self.clampInt(params.widthPx, min: Self.minRenderDimension, max: Self.maxRenderDimension)
        let height = Self.clampInt(params.heightPx, min: Self.minRenderDimension, max: Self.maxRenderDimension)

        try ensureRenderTargetsLocked(width: width, height: height)
        guard let msaaTex = msaaTexture, let depthTex = depthTexture else {
            throw Stage3dError.metalUnavailable
        }

        let (slot, generation) = try acquireSlotLocked()

        applySceneStateLocked(cameraState: params.camera, buttons: params.buttons)

        let rpd = MTLRenderPassDescriptor()
        rpd.colorAttachments[0].texture = msaaTex
        rpd.colorAttachments[0].resolveTexture = slot.texture
        rpd.colorAttachments[0].loadAction = .clear
        rpd.colorAttachments[0].storeAction = .multisampleResolve
        rpd.colorAttachments[0].clearColor = MTLClearColorMake(0, 0, 0, 0)
        rpd.depthAttachment.texture = depthTex
        rpd.depthAttachment.loadAction = .clear
        rpd.depthAttachment.storeAction = .dontCare
        rpd.depthAttachment.clearDepth = 1.0

        guard let cb = commandQueue.makeCommandBuffer() else {
            stateLock.lock()
            slot.inFlight = false
            stateLock.unlock()
            throw Stage3dError.metalUnavailable
        }

        frameTime += 1.0 / 60.0
        lastViewportWidth = width
        lastViewportHeight = height

        renderer.render(
            atTime: frameTime,
            viewport: CGRect(x: 0, y: 0, width: width, height: height),
            commandBuffer: cb,
            passDescriptor: rpd
        )

        cb.addCompletedHandler { [weak self] completedBuffer in
            self?.presentCompletedSlot(
                slot: slot,
                texture: targetTexture,
                generation: generation,
                status: completedBuffer.status
            )
        }
        cb.commit()
    }

    func hitTest(nx: Double, ny: Double) -> HitResult {
        renderLock.lock()
        defer { renderLock.unlock() }

        stateLock.lock()
        let isClosed = closed
        stateLock.unlock()

        guard !isClosed,
              lastViewportWidth > 0,
              lastViewportHeight > 0,
              nx.isFinite, ny.isFinite,
              nx >= 0.0, nx <= 1.0,
              ny >= 0.0, ny <= 1.0 else {
            return HitResult(button: "", onBody: false)
        }

        // SCNRenderer.hitTest uses bottom-left viewport origin; MyGo pointer coords are top-left.
        let point = CGPoint(
            x: nx * Double(lastViewportWidth),
            y: (1.0 - ny) * Double(lastViewportHeight)
        )
        let options: [SCNHitTestOption: Any] = [
            .searchMode: SCNHitTestSearchMode.closest.rawValue,
        ]
        guard let hit = renderer.hitTest(point, options: options).first else {
            return HitResult(button: "", onBody: false)
        }

        guard let (matchedNode, nodeName) = Self.findKnownAncestor(from: hit.node) else {
            return HitResult(button: "", onBody: true)
        }

        if let standardID = Self.nodeToStandardButton[nodeName] {
            return HitResult(button: standardID, onBody: true)
        }

        if nodeName == "Btn_DPad_Ring" {
            let local = matchedNode === hit.node
                ? hit.localCoordinates
                : matchedNode.convertPosition(hit.localCoordinates, from: hit.node)
            let dx = Double(local.x) - Double(Self.dpadCenter.x)
            let dy = Double(local.y) - Double(Self.dpadCenter.y)
            let angleDeg = atan2(dy, dx) * 180.0 / .pi
            let direction: String
            if angleDeg >= 45.0 && angleDeg <= 135.0 {
                direction = "up"
            } else if angleDeg >= -135.0 && angleDeg <= -45.0 {
                direction = "down"
            } else if angleDeg > -45.0 && angleDeg < 45.0 {
                direction = "right"
            } else {
                direction = "left"
            }
            return HitResult(button: direction, onBody: true)
        }

        if nodeName == "Btn_Volume_Rocker" {
            let local = matchedNode === hit.node
                ? hit.localCoordinates
                : matchedNode.convertPosition(hit.localCoordinates, from: hit.node)
            let button = Double(local.y) >= Double(Self.volumeCenter.y) ? "vol_up" : "vol_down"
            return HitResult(button: button, onBody: true)
        }

        if Self.bodyNodeNames.contains(nodeName) {
            return HitResult(button: "", onBody: true)
        }

        return HitResult(button: "", onBody: false)
    }

    func close() throws {
        stateLock.lock()
        if closed {
            stateLock.unlock()
            return
        }
        closed = true
        renderGeneration &+= 1
        attachedTexture = nil
        stateLock.unlock()

        renderLock.lock()
        slots.removeAll(keepingCapacity: false)
        msaaTexture = nil
        depthTexture = nil
        ringWidth = 0
        ringHeight = 0
        lastViewportWidth = 0
        lastViewportHeight = 0
        renderLock.unlock()
    }

    // MARK: - Scene Setup & Mutation

    private struct FrostedMetalSpec {
        let nodeName: String
        let materialName: String
        let sourceBaseRoughness: Float
        let sourceInkRoughness: Float
        let targetBaseRoughness: Float
        let targetInkRoughness: Float
        let roughnessNoiseAmp: Float
        let triplanarScaleMeters: Float
        let normalIntensity: Float
    }

    private static let frostedMetalSpecs: [FrostedMetalSpec] = [
        FrostedMetalSpec(
            nodeName: "Remote_Body_Shell",
            materialName: "Mat_Aluminum_Body",
            sourceBaseRoughness: 0.28,
            sourceInkRoughness: 0.55,
            targetBaseRoughness: 0.46,
            targetInkRoughness: 0.64,
            roughnessNoiseAmp: 0.025,
            // 260 tiles/m => ~10 tiles across 38mm width, ~39 tiles along 150mm length,
            // and perfectly isotropic micro-grains around the curved side rails and back.
            triplanarScaleMeters: 260.0,
            normalIntensity: 0.28
        ),
        FrostedMetalSpec(
            nodeName: "Btn_Power",
            materialName: "Mat_Btn_Power",
            sourceBaseRoughness: 0.27,
            sourceInkRoughness: 0.55,
            targetBaseRoughness: 0.45,
            targetInkRoughness: 0.64,
            roughnessNoiseAmp: 0.022,
            triplanarScaleMeters: 300.0,
            normalIntensity: 0.24
        ),
        FrostedMetalSpec(
            nodeName: "Btn_Voice",
            materialName: "Mat_Btn_Voice",
            sourceBaseRoughness: 0.27,
            sourceInkRoughness: 0.55,
            targetBaseRoughness: 0.45,
            targetInkRoughness: 0.64,
            roughnessNoiseAmp: 0.022,
            triplanarScaleMeters: 300.0,
            normalIntensity: 0.24
        ),
    ]

    /// Object-space triplanar micro-grain perturbation for bead-blasted anodized aluminum.
    /// Samples the procedural 512x512 seamless normal map in local meters so the flat front face,
    /// rounded side rails, bevels, and back all share distortion-free isotropic bead-blasted grain
    /// (avoiding UV0 stretching on the curved side-rail bevels whose UV0 collapses to the border).
    private static let frostedAluminumSurfaceShader = """
    uniform sampler2D frostedNormalMap;
    uniform float frostedScale;
    uniform float frostedStrength;

    #pragma body
    vec3 objPos = (scn_node.inverseModelViewTransform * vec4(_surface.position, 1.0)).xyz;
    vec3 objN = normalize((scn_node.inverseModelViewTransform * vec4(_surface.normal, 0.0)).xyz);
    vec3 blendW = abs(objN);
    blendW = blendW * blendW * blendW * blendW;
    blendW /= max(blendW.x + blendW.y + blendW.z, 1e-5);

    vec2 nXY = texture2D(frostedNormalMap, objPos.xy * frostedScale).xy * 2.0 - 1.0;
    vec2 nYZ = texture2D(frostedNormalMap, objPos.yz * frostedScale).xy * 2.0 - 1.0;
    vec2 nXZ = texture2D(frostedNormalMap, objPos.xz * frostedScale).xy * 2.0 - 1.0;

    vec3 dN = vec3(nXY.x, nXY.y, 0.0) * blendW.z
            + vec3(0.0, nYZ.x, nYZ.y) * blendW.x
            + vec3(nXZ.x, 0.0, nXZ.y) * blendW.y;
    dN -= objN * dot(dN, objN);

    // Keep laser-etched dark ink markings (low metalness) crisp while bead-blasting bare aluminum.
    float metalMask = smoothstep(0.20, 0.65, _surface.metalness);
    vec3 perturbedObjN = normalize(objN + dN * (frostedStrength * metalMask));
    _surface.normal = normalize((scn_node.modelViewTransform * vec4(perturbedObjN, 0.0)).xyz);

    // Subtle 360-degree satin micro-roughness sparkle coherent with the triplanar bead grain.
    float microRough = (nXY.x * blendW.z + nYZ.x * blendW.x + nXZ.x * blendW.y) * 0.022 * metalMask;
    _surface.roughness = clamp(_surface.roughness + microRough, 0.04, 0.98);
    """

    /// Combined frosted anodized aluminum + icon-preserving highlight shader for silver buttons
    /// (`Btn_Power`, `Btn_Voice`). Preserves dark laser-etched ink crispness when glowing.
    private static let frostedMetalButtonSurfaceShader = """
    uniform sampler2D frostedNormalMap;
    uniform float frostedScale;
    uniform float frostedStrength;
    uniform vec4 btnGlow;

    #pragma body
    vec3 objPos = (scn_node.inverseModelViewTransform * vec4(_surface.position, 1.0)).xyz;
    vec3 objN = normalize((scn_node.inverseModelViewTransform * vec4(_surface.normal, 0.0)).xyz);
    vec3 blendW = abs(objN);
    blendW = blendW * blendW * blendW * blendW;
    blendW /= max(blendW.x + blendW.y + blendW.z, 1e-5);

    vec2 nXY = texture2D(frostedNormalMap, objPos.xy * frostedScale).xy * 2.0 - 1.0;
    vec2 nYZ = texture2D(frostedNormalMap, objPos.yz * frostedScale).xy * 2.0 - 1.0;
    vec2 nXZ = texture2D(frostedNormalMap, objPos.xz * frostedScale).xy * 2.0 - 1.0;

    vec3 dN = vec3(nXY.x, nXY.y, 0.0) * blendW.z
            + vec3(0.0, nYZ.x, nYZ.y) * blendW.x
            + vec3(nXZ.x, 0.0, nXZ.y) * blendW.y;
    dN -= objN * dot(dN, objN);

    // Keep laser-etched dark ink markings (low metalness) crisp while bead-blasting bare aluminum.
    float metalMask = smoothstep(0.20, 0.65, _surface.metalness);
    vec3 perturbedObjN = normalize(objN + dN * (frostedStrength * metalMask));
    _surface.normal = normalize((scn_node.modelViewTransform * vec4(perturbedObjN, 0.0)).xyz);

    // Subtle 360-degree satin micro-roughness sparkle coherent with the triplanar bead grain.
    float microRough = (nXY.x * blendW.z + nYZ.x * blendW.x + nXZ.x * blendW.y) * 0.022 * metalMask;
    _surface.roughness = clamp(_surface.roughness + microRough, 0.04, 0.98);

    if (btnGlow.a > 0.0001) {
        float w = clamp(btnGlow.a, 0.0, 1.0) * metalMask;
        float frontMask = smoothstep(-0.05, 0.65, objN.z);
        float keyShade = 0.78 + 0.22 * clamp(dot(objN, normalize(vec3(-0.42, 0.36, 0.84))), 0.0, 1.0);
        float bevelShade = mix(0.35, 1.0, frontMask) * keyShade;
        // Tame bright silver IBL reflection slightly under glow so accent hue stays vivid,
        // while keeping dark laser-etched icons (metalMask == 0) razor-sharp and legible.
        _surface.diffuse.rgb = mix(_surface.diffuse.rgb, _surface.diffuse.rgb * 0.32, w);
        _surface.metalness = mix(_surface.metalness, _surface.metalness * 0.35, w);
        _surface.emission.rgb += btnGlow.rgb * (w * bevelShade * 1.15);
    }
    """

    /// Sculpted 3D highlight shader for single matte-black buttons (`Btn_OK`, `Btn_Back`,
    /// `Btn_Home`, `Btn_Menu`, `Btn_TV`). Preserves 3D bevel contours and keeps printed white
    /// icons crisp and legible.
    private static let matteButtonSurfaceShader = """
    uniform vec4 btnGlow;

    #pragma body
    if (btnGlow.a > 0.0001) {
        vec3 objN = normalize((scn_node.inverseModelViewTransform * vec4(_surface.normal, 0.0)).xyz);
        float frontMask = smoothstep(-0.05, 0.65, objN.z);
        float keyShade = 0.76 + 0.24 * clamp(dot(objN, normalize(vec3(-0.42, 0.36, 0.84))), 0.0, 1.0);
        float bevelShade = mix(0.30, 1.0, frontMask) * keyShade;

        float diffLuma = dot(_surface.diffuse.rgb, vec3(0.299, 0.587, 0.114));
        float iconMask = smoothstep(0.08, 0.36, diffLuma);
        float level = clamp(btnGlow.a, 0.0, 1.0);

        vec3 bodyEmit = btnGlow.rgb * (level * bevelShade * 1.42);
        vec3 iconEmit = vec3(1.18) * level;
        _surface.emission.rgb += mix(bodyEmit, iconEmit, iconMask * 0.88);
    }
    """

    /// Two-zone vertical highlight shader for `Btn_Volume_Rocker`.
    /// Lights ONLY the upper `+` half for `vol_up` and ONLY the lower `-` half for `vol_down`,
    /// with a smooth feathered transition centered at the exact rocker midpoint (y = 0.010483 m)
    /// and seamless summation if both zones are active simultaneously.
    private static let volumeRockerSurfaceShader = """
    uniform vec4 volUpGlow;
    uniform vec4 volDownGlow;

    #pragma body
    if (volUpGlow.a > 0.0001 || volDownGlow.a > 0.0001) {
        vec3 objPos = (scn_node.inverseModelViewTransform * vec4(_surface.position, 1.0)).xyz;
        vec3 objN = normalize((scn_node.inverseModelViewTransform * vec4(_surface.normal, 0.0)).xyz);

        // Local vertical coordinate normalized to [-1, +1] across the rocker height (half-height 13.143 mm).
        float ny = (objPos.y - 0.010483) / 0.013143;
        float maskUp = smoothstep(-0.20, 0.20, ny);
        float maskDown = smoothstep(-0.20, 0.20, -ny);

        float wUp = clamp(volUpGlow.a, 0.0, 1.0) * maskUp;
        float wDown = clamp(volDownGlow.a, 0.0, 1.0) * maskDown;
        float rawSum = wUp + wDown;

        if (rawSum > 0.0001) {
            float shaped = pow(clamp(rawSum, 0.0, 1.0), 1.5);
            vec3 glowRGB = (volUpGlow.rgb * wUp + volDownGlow.rgb * wDown) * (shaped / rawSum);
            float frontMask = smoothstep(-0.05, 0.65, objN.z);
            float keyShade = 0.76 + 0.24 * clamp(dot(objN, normalize(vec3(-0.42, 0.36, 0.84))), 0.0, 1.0);
            float bevelShade = mix(0.30, 1.0, frontMask) * keyShade;

            float diffLuma = dot(_surface.diffuse.rgb, vec3(0.299, 0.587, 0.114));
            float iconMask = smoothstep(0.08, 0.36, diffLuma);

            vec3 bodyEmit = glowRGB * (bevelShade * 1.42);
            vec3 iconEmit = vec3(1.18) * shaped;
            _surface.emission.rgb += mix(bodyEmit, iconEmit, iconMask * 0.88);
        }
    }
    """

    /// Four-sector directional highlight shader for `Btn_DPad_Ring`.
    /// Lights ONLY the pressed 90-degree directional quadrant (`up` / `down` / `left` / `right`)
    /// around center (0.0, 0.041014) using branch-cut-free unit dot products with smooth angular
    /// feathering across the ±45° diagonals.
    private static let dpadRingSurfaceShader = """
    uniform vec4 dpadUpGlow;
    uniform vec4 dpadDownGlow;
    uniform vec4 dpadLeftGlow;
    uniform vec4 dpadRightGlow;

    #pragma body
    if (dpadUpGlow.a > 0.0001 || dpadDownGlow.a > 0.0001 || dpadLeftGlow.a > 0.0001 || dpadRightGlow.a > 0.0001) {
        vec3 objPos = (scn_node.inverseModelViewTransform * vec4(_surface.position, 1.0)).xyz;
        vec3 objN = normalize((scn_node.inverseModelViewTransform * vec4(_surface.normal, 0.0)).xyz);

        vec2 d = objPos.xy - vec2(0.0, 0.041014);
        vec2 dir = d / max(length(d), 1e-6);

        // Smooth 90-degree cardinal lobes centered on the ±45° quadrant boundaries
        // (cos(32°) ≈ 0.848, cos(45°) ≈ 0.707, cos(57°) ≈ 0.545).
        float mUp = smoothstep(0.54, 0.85, dir.y);
        float mDown = smoothstep(0.54, 0.85, -dir.y);
        float mLeft = smoothstep(0.54, 0.85, -dir.x);
        float mRight = smoothstep(0.54, 0.85, dir.x);

        float wUp = clamp(dpadUpGlow.a, 0.0, 1.0) * mUp;
        float wDown = clamp(dpadDownGlow.a, 0.0, 1.0) * mDown;
        float wLeft = clamp(dpadLeftGlow.a, 0.0, 1.0) * mLeft;
        float wRight = clamp(dpadRightGlow.a, 0.0, 1.0) * mRight;
        float rawSum = wUp + wDown + wLeft + wRight;

        if (rawSum > 0.0001) {
            float shaped = pow(clamp(rawSum, 0.0, 1.0), 1.5);
            vec3 glowRGB = (dpadUpGlow.rgb * wUp
                          + dpadDownGlow.rgb * wDown
                          + dpadLeftGlow.rgb * wLeft
                          + dpadRightGlow.rgb * wRight) * (shaped / rawSum);

            float frontMask = smoothstep(-0.05, 0.65, objN.z);
            float keyShade = 0.76 + 0.24 * clamp(dot(objN, normalize(vec3(-0.42, 0.36, 0.84))), 0.0, 1.0);
            float bevelShade = mix(0.30, 1.0, frontMask) * keyShade;
            _surface.emission.rgb += glowRGB * (bevelShade * 1.42);
        }
    }
    """

    /// Applies tactile bead-blasted frosted anodized aluminum finishing strictly to the silver
    /// metallic materials (body shell + power/voice buttons), leaving matte-black buttons,
    /// socket wells, dark endcaps, and laser-etched NFC/xiaomi/Power/Mic ink crisp and intact.
    private func applyFrostedAluminumFinish() {
        let grainSize = 512
        let (normalMap, grainField) = Self.makeBeadBlastedNormalMap(size: grainSize)

        let normalSamplerProp: SCNMaterialProperty? = normalMap.map { img in
            let prop = SCNMaterialProperty(contents: img)
            prop.wrapS = .repeat
            prop.wrapT = .repeat
            prop.mipFilter = .linear
            prop.minificationFilter = .linear
            prop.magnificationFilter = .linear
            prop.maxAnisotropy = 8
            return prop
        }

        for spec in Self.frostedMetalSpecs {
            guard let rootNode = pivotNode.childNode(withName: spec.nodeName, recursively: true) else {
                continue
            }
            rootNode.enumerateHierarchy { sub, _ in
                guard let materials = sub.geometry?.materials else { return }
                for mat in materials {
                    if let matName = mat.name, !matName.isEmpty, matName != spec.materialName {
                        continue
                    }

                    if let normalSamplerProp {
                        mat.setValue(normalSamplerProp, forKey: "frostedNormalMap")
                        mat.setValue(NSNumber(value: spec.triplanarScaleMeters), forKey: "frostedScale")
                        mat.setValue(NSNumber(value: spec.normalIntensity), forKey: "frostedStrength")
                        if Self.frostedMetalButtonNodes.contains(spec.nodeName) {
                            mat.setValue(Self.zeroGlowVectorValue, forKey: "btnGlow")
                            mat.emission.contents = NSColor.black
                            mat.emission.intensity = 1.0
                            mat.shaderModifiers = [.surface: Self.frostedMetalButtonSurfaceShader]
                        } else {
                            mat.shaderModifiers = [.surface: Self.frostedAluminumSurfaceShader]
                        }
                    }

                    if let remappedRoughness = Self.makeFrostedRoughnessMap(
                        from: mat.roughness.contents,
                        spec: spec,
                        grainField: grainField,
                        grainSize: grainSize
                    ) {
                        mat.roughness.contents = remappedRoughness
                        mat.roughness.wrapS = .clamp
                        mat.roughness.wrapT = .clamp
                        mat.roughness.mipFilter = .linear
                        mat.roughness.minificationFilter = .linear
                        mat.roughness.magnificationFilter = .linear
                        mat.roughness.maxAnisotropy = 8
                    }
                }
            }
        }
    }

    private func cacheInteractiveNodes() {
        var names = Array(Self.standardButtonNodes.values)
        names.append("Btn_DPad_Ring")
        names.append("Btn_Volume_Rocker")
        names.append("Bottom_LED")

        for name in names {
            guard let node = pivotNode.childNode(withName: name, recursively: true) else {
                continue
            }
            cachedNodes[name] = node
            baseTransforms[name] = node.simdTransform

            var materials: [SCNMaterial] = []
            node.enumerateHierarchy { sub, _ in
                if let mats = sub.geometry?.materials, !mats.isEmpty {
                    materials.append(contentsOf: mats)
                }
            }
            cachedMaterials[name] = materials
        }
    }

    private static let zeroGlowVectorValue = NSValue(scnVector4: SCNVector4(0, 0, 0, 0))

    private func installButtonHighlightShaders() {
        for nodeName in Self.matteStandardButtonNodes {
            guard let materials = cachedMaterials[nodeName] else { continue }
            for mat in materials {
                mat.emission.contents = NSColor.black
                mat.emission.intensity = 1.0
                mat.setValue(Self.zeroGlowVectorValue, forKey: "btnGlow")
                mat.shaderModifiers = [.surface: Self.matteButtonSurfaceShader]
            }
        }

        if let materials = cachedMaterials["Btn_Volume_Rocker"] {
            for mat in materials {
                mat.emission.contents = NSColor.black
                mat.emission.intensity = 1.0
                mat.setValue(Self.zeroGlowVectorValue, forKey: "volUpGlow")
                mat.setValue(Self.zeroGlowVectorValue, forKey: "volDownGlow")
                mat.shaderModifiers = [.surface: Self.volumeRockerSurfaceShader]
            }
        }

        if let materials = cachedMaterials["Btn_DPad_Ring"] {
            for mat in materials {
                mat.emission.contents = NSColor.black
                mat.emission.intensity = 1.0
                mat.setValue(Self.zeroGlowVectorValue, forKey: "dpadUpGlow")
                mat.setValue(Self.zeroGlowVectorValue, forKey: "dpadDownGlow")
                mat.setValue(Self.zeroGlowVectorValue, forKey: "dpadLeftGlow")
                mat.setValue(Self.zeroGlowVectorValue, forKey: "dpadRightGlow")
                mat.shaderModifiers = [.surface: Self.dpadRingSurfaceShader]
            }
        }
    }

    private func applySceneStateLocked(cameraState: CameraState, buttons: [ButtonVisual]) {
        let yaw = cameraState.yawRad.isFinite ? cameraState.yawRad : 0.0
        let pitch = cameraState.pitchRad.isFinite ? cameraState.pitchRad : 0.0
        let roll = cameraState.rollRad.isFinite ? cameraState.rollRad : 0.0
        let rawZoom = (cameraState.zoom.isFinite && cameraState.zoom > 0.0) ? cameraState.zoom : 1.0
        let zoom = min(max(rawZoom, 0.5), 2.5)

        SCNTransaction.begin()
        SCNTransaction.animationDuration = 0

        pivotNode.eulerAngles = SCNVector3(CGFloat(pitch), CGFloat(yaw), CGFloat(roll))
        cameraNode.position = SCNVector3(0, 0, CGFloat(0.33 / zoom))
        cameraNode.look(at: SCNVector3Zero)
        camera.exposureOffset = cameraState.darkMode ? -0.14 : -0.24

        // Reset all interactive buttons and LED to resting state first.
        for (name, node) in cachedNodes {
            if let base = baseTransforms[name] {
                node.simdTransform = base
            }
            guard let materials = cachedMaterials[name] else { continue }
            if name == "Bottom_LED" {
                for mat in materials {
                    mat.emission.contents = NSColor.black
                    mat.emission.intensity = 0.0
                }
            } else if name == "Btn_Volume_Rocker" {
                for mat in materials {
                    mat.setValue(Self.zeroGlowVectorValue, forKey: "volUpGlow")
                    mat.setValue(Self.zeroGlowVectorValue, forKey: "volDownGlow")
                }
            } else if name == "Btn_DPad_Ring" {
                for mat in materials {
                    mat.setValue(Self.zeroGlowVectorValue, forKey: "dpadUpGlow")
                    mat.setValue(Self.zeroGlowVectorValue, forKey: "dpadDownGlow")
                    mat.setValue(Self.zeroGlowVectorValue, forKey: "dpadLeftGlow")
                    mat.setValue(Self.zeroGlowVectorValue, forKey: "dpadRightGlow")
                }
            } else {
                for mat in materials {
                    mat.setValue(Self.zeroGlowVectorValue, forKey: "btnGlow")
                }
            }
        }

        // Accumulate multi-zone controls (D-Pad ring and Volume rocker) independently per zone.
        var dpadUp: Float = 0
        var dpadDown: Float = 0
        var dpadLeft: Float = 0
        var dpadRight: Float = 0
        var dpadUpGlow: Double = 0
        var dpadUpRGB: UInt32 = 0
        var dpadDownGlow: Double = 0
        var dpadDownRGB: UInt32 = 0
        var dpadLeftGlow: Double = 0
        var dpadLeftRGB: UInt32 = 0
        var dpadRightGlow: Double = 0
        var dpadRightRGB: UInt32 = 0

        var volUp: Float = 0
        var volDown: Float = 0
        var volUpGlow: Double = 0
        var volUpRGB: UInt32 = 0
        var volDownGlow: Double = 0
        var volDownRGB: UInt32 = 0

        for btn in buttons {
            let pressed = Self.clampUnit(btn.pressed)
            let glow = Self.clampUnit(btn.glow)

            if let nodeName = Self.standardButtonNodes[btn.name] {
                if let node = cachedNodes[nodeName], let base = baseTransforms[nodeName] {
                    let dz = -Float(pressed) * Self.standardPressDepthMeters
                    if dz != 0 {
                        node.simdTransform = base * Self.translationMatrix(0, 0, dz)
                    }
                }
                if glow > 0, let materials = cachedMaterials[nodeName] {
                    let glowVal = Self.glowVectorValue(hexRGB: btn.glowHexRGB, glow: glow)
                    for mat in materials {
                        mat.setValue(glowVal, forKey: "btnGlow")
                    }
                }
                continue
            }

            switch btn.name {
            case "up":
                dpadUp = max(dpadUp, Float(pressed))
                if glow > dpadUpGlow { dpadUpGlow = glow; dpadUpRGB = btn.glowHexRGB }
            case "down":
                dpadDown = max(dpadDown, Float(pressed))
                if glow > dpadDownGlow { dpadDownGlow = glow; dpadDownRGB = btn.glowHexRGB }
            case "left":
                dpadLeft = max(dpadLeft, Float(pressed))
                if glow > dpadLeftGlow { dpadLeftGlow = glow; dpadLeftRGB = btn.glowHexRGB }
            case "right":
                dpadRight = max(dpadRight, Float(pressed))
                if glow > dpadRightGlow { dpadRightGlow = glow; dpadRightRGB = btn.glowHexRGB }
            case "vol_up":
                volUp = max(volUp, Float(pressed))
                if glow > volUpGlow { volUpGlow = glow; volUpRGB = btn.glowHexRGB }
            case "vol_down":
                volDown = max(volDown, Float(pressed))
                if glow > volDownGlow { volDownGlow = glow; volDownRGB = btn.glowHexRGB }
            case "led":
                if glow > 0, let materials = cachedMaterials["Bottom_LED"] {
                    let color = Self.colorFromRGB(btn.glowHexRGB)
                    let intensity = CGFloat(glow)
                    for mat in materials {
                        mat.emission.contents = color
                        mat.emission.intensity = intensity
                    }
                }
            default:
                break
            }
        }

        // Apply D-Pad tilt around its local center (0.0, 0.04101, 0.00501).
        let dpadMaxPress = max(max(dpadUp, dpadDown), max(dpadLeft, dpadRight))
        if dpadMaxPress > 0,
           let dpadNode = cachedNodes["Btn_DPad_Ring"],
           let base = baseTransforms["Btn_DPad_Ring"] {
            let rx = (dpadDown - dpadUp) * Self.dpadTiltRadians
            let ry = (dpadRight - dpadLeft) * Self.dpadTiltRadians
            let dz = -dpadMaxPress * Self.rockerPressDepthMeters
            dpadNode.simdTransform = base * Self.pivotTiltTransform(
                center: Self.dpadCenter,
                rx: rx,
                ry: ry,
                dz: dz
            )
        }
        if let materials = cachedMaterials["Btn_DPad_Ring"] {
            if dpadUpGlow > 0 {
                let v = Self.glowVectorValue(hexRGB: dpadUpRGB, glow: dpadUpGlow)
                for mat in materials { mat.setValue(v, forKey: "dpadUpGlow") }
            }
            if dpadDownGlow > 0 {
                let v = Self.glowVectorValue(hexRGB: dpadDownRGB, glow: dpadDownGlow)
                for mat in materials { mat.setValue(v, forKey: "dpadDownGlow") }
            }
            if dpadLeftGlow > 0 {
                let v = Self.glowVectorValue(hexRGB: dpadLeftRGB, glow: dpadLeftGlow)
                for mat in materials { mat.setValue(v, forKey: "dpadLeftGlow") }
            }
            if dpadRightGlow > 0 {
                let v = Self.glowVectorValue(hexRGB: dpadRightRGB, glow: dpadRightGlow)
                for mat in materials { mat.setValue(v, forKey: "dpadRightGlow") }
            }
        }

        // Apply Volume rocker tilt around its local center (0.00786, 0.01048, 0.00503).
        let volMaxPress = max(volUp, volDown)
        if volMaxPress > 0,
           let volNode = cachedNodes["Btn_Volume_Rocker"],
           let base = baseTransforms["Btn_Volume_Rocker"] {
            let rx = (volDown - volUp) * Self.volumeTiltRadians
            let dz = -volMaxPress * Self.rockerPressDepthMeters
            volNode.simdTransform = base * Self.pivotTiltTransform(
                center: Self.volumeCenter,
                rx: rx,
                ry: 0,
                dz: dz
            )
        }
        if let materials = cachedMaterials["Btn_Volume_Rocker"] {
            if volUpGlow > 0 {
                let v = Self.glowVectorValue(hexRGB: volUpRGB, glow: volUpGlow)
                for mat in materials { mat.setValue(v, forKey: "volUpGlow") }
            }
            if volDownGlow > 0 {
                let v = Self.glowVectorValue(hexRGB: volDownRGB, glow: volDownGlow)
                for mat in materials { mat.setValue(v, forKey: "volDownGlow") }
            }
        }

        SCNTransaction.commit()
        SCNTransaction.flush()
    }

    // MARK: - IOSurface Ring & Metal Targets

    private func ensureRenderTargetsLocked(width: Int, height: Int) throws {
        if ringWidth == width,
           ringHeight == height,
           slots.count == Self.ringSize,
           msaaTexture != nil,
           depthTexture != nil {
            return
        }

        let colorDesc = MTLTextureDescriptor.texture2DDescriptor(
            pixelFormat: .bgra8Unorm,
            width: width,
            height: height,
            mipmapped: false
        )
        colorDesc.usage = [.renderTarget, .shaderRead]
        colorDesc.storageMode = .shared

        let surfaceProps: [IOSurfacePropertyKey: Any] = [
            .width: width,
            .height: height,
            .bytesPerElement: 4,
            .pixelFormat: kCVPixelFormatType_32BGRA,
        ]

        var newSlots: [SurfaceSlot] = []
        newSlots.reserveCapacity(Self.ringSize)
        for _ in 0..<Self.ringSize {
            guard let surface = IOSurfaceCreate(surfaceProps as CFDictionary),
                  let texture = device.makeTexture(descriptor: colorDesc, iosurface: surface, plane: 0) else {
                throw Stage3dError.metalUnavailable
            }
            newSlots.append(SurfaceSlot(surface: surface, texture: texture))
        }

        let msaaDesc = MTLTextureDescriptor.texture2DDescriptor(
            pixelFormat: .bgra8Unorm,
            width: width,
            height: height,
            mipmapped: false
        )
        msaaDesc.textureType = .type2DMultisample
        msaaDesc.sampleCount = 4
        msaaDesc.usage = .renderTarget
        msaaDesc.storageMode = tileStorageMode

        let depthDesc = MTLTextureDescriptor.texture2DDescriptor(
            pixelFormat: .depth32Float,
            width: width,
            height: height,
            mipmapped: false
        )
        depthDesc.textureType = .type2DMultisample
        depthDesc.sampleCount = 4
        depthDesc.usage = .renderTarget
        depthDesc.storageMode = tileStorageMode

        guard let newMSAA = device.makeTexture(descriptor: msaaDesc),
              let newDepth = device.makeTexture(descriptor: depthDesc) else {
            throw Stage3dError.metalUnavailable
        }

        slots = newSlots
        nextSlotIndex = 0
        msaaTexture = newMSAA
        depthTexture = newDepth
        ringWidth = width
        ringHeight = height

        stateLock.lock()
        renderGeneration &+= 1
        stateLock.unlock()
    }

    private func acquireSlotLocked() throws -> (SurfaceSlot, UInt64) {
        guard !slots.isEmpty else {
            throw Stage3dError.metalUnavailable
        }
        stateLock.lock()
        defer { stateLock.unlock() }
        let generation = renderGeneration
        for offset in 0..<slots.count {
            let idx = (nextSlotIndex + offset) % slots.count
            let candidate = slots[idx]
            if !candidate.inFlight && !IOSurfaceIsInUse(candidate.surface) {
                candidate.inFlight = true
                nextSlotIndex = (idx + 1) % slots.count
                return (candidate, generation)
            }
        }
        // Fallback to least-recently-used slot if all 5 are temporarily in use.
        let fallbackIdx = nextSlotIndex % slots.count
        let fallback = slots[fallbackIdx]
        fallback.inFlight = true
        nextSlotIndex = (fallbackIdx + 1) % slots.count
        return (fallback, generation)
    }

    private func presentCompletedSlot(
        slot: SurfaceSlot,
        texture: NativeTexture,
        generation: UInt64,
        status: MTLCommandBufferStatus
    ) {
        stateLock.lock()
        slot.inFlight = false
        let shouldPresent = !closed
            && generation == renderGeneration
            && status == .completed
            && attachedTexture === texture
        let surface = slot.surface
        stateLock.unlock()

        if shouldPresent {
            texture.present(surface)
        }
    }

    // MARK: - Helpers

    private static func findKnownAncestor(from node: SCNNode) -> (SCNNode, String)? {
        var current: SCNNode? = node
        while let candidate = current {
            if let name = candidate.name, hitNodeNames.contains(name) {
                return (candidate, name)
            }
            current = candidate.parent
        }
        return nil
    }

    private static func resolveModelURL() -> URL? {
        let bundleName = "Stage3d_Stage3d.bundle"
        let fm = FileManager.default

        func usdzInBundle(at bundleURL: URL) -> URL? {
            if let bundle = Bundle(url: bundleURL),
               let url = bundle.url(forResource: "rc003", withExtension: "usdz") {
                return url
            }
            let direct = bundleURL.appendingPathComponent("rc003.usdz")
            if fm.fileExists(atPath: direct.path) {
                return direct
            }
            let nested = bundleURL
                .appendingPathComponent("Contents")
                .appendingPathComponent("Resources")
                .appendingPathComponent("rc003.usdz")
            if fm.fileExists(atPath: nested.path) {
                return nested
            }
            return nil
        }

        // 1. Safe check for SwiftPM's Bundle.module candidates before touching Bundle.module
        //    (avoids SwiftPM's generated fatalError when running under `go test`).
        var candidateBundleDirs: [URL] = []

        if let envOverride = ProcessInfo.processInfo.environment["PACKAGE_RESOURCE_BUNDLE_PATH"]
            ?? ProcessInfo.processInfo.environment["PACKAGE_RESOURCE_BUNDLE_URL"] {
            candidateBundleDirs.append(URL(fileURLWithPath: envOverride))
        }
        if let mainRes = Bundle.main.resourceURL {
            candidateBundleDirs.append(mainRes)
        }
        if let classRes = Bundle(for: NativeStage3d.self).resourceURL {
            candidateBundleDirs.append(classRes)
        }
        candidateBundleDirs.append(Bundle.main.bundleURL)

        // 2. Locate the loaded libStage3d.dylib directory via dladdr (covers `go test`,
        //    `go run`, `mygo dev`, `mygo native call`, and `.app/Contents/Frameworks`).
        if let dylibDir = currentDylibDirectoryURL() {
            candidateBundleDirs.append(dylibDir.appendingPathComponent("Resources"))
            candidateBundleDirs.append(dylibDir.deletingLastPathComponent().appendingPathComponent("Resources"))
            candidateBundleDirs.append(dylibDir)
        }

        for dir in candidateBundleDirs {
            let bundleURL = dir.appendingPathComponent(bundleName)
            if let found = usdzInBundle(at: bundleURL) {
                return found
            }
            let directFile = dir.appendingPathComponent("rc003.usdz")
            if fm.fileExists(atPath: directFile.path) {
                return directFile
            }
        }

        // 3. Direct Bundle.main / Bundle(for:) fallback.
        if let url = Bundle.main.url(forResource: "rc003", withExtension: "usdz") {
            return url
        }
        if let url = Bundle(for: NativeStage3d.self).url(forResource: "rc003", withExtension: "usdz") {
            return url
        }

        // 4. Only invoke Bundle.module if its bundle actually exists in a standard location.
        let moduleBundleExists = [
            Bundle.main.resourceURL,
            Bundle(for: NativeStage3d.self).resourceURL,
            Bundle.main.bundleURL,
        ].compactMap { $0?.appendingPathComponent(bundleName) }
            .contains { fm.fileExists(atPath: $0.path) }

        if moduleBundleExists {
            return Bundle.module.url(forResource: "rc003", withExtension: "usdz")
        }

        return nil
    }

    private static func currentDylibDirectoryURL() -> URL? {
        var info = Dl_info()
        guard dladdr(#dsohandle, &info) != 0, let fname = info.dli_fname else {
            return nil
        }
        return URL(fileURLWithPath: String(cString: fname)).deletingLastPathComponent()
    }

    private static func addDirectionalLight(
        to root: SCNNode,
        position: SCNVector3,
        intensity: CGFloat,
        color: NSColor
    ) {
        let node = SCNNode()
        let light = SCNLight()
        light.type = .directional
        light.intensity = intensity
        light.color = color
        node.light = light
        node.position = position
        node.look(at: SCNVector3Zero)
        root.addChildNode(node)
    }

    /// Procedural deterministic seamless tileable bead-blasted micro-grain tangent-space normal map.
    /// Returns both the RGBA8 normal map CGImage and the zero-mean [-1, 1] periodic heightfield so
    /// the frosted roughness map can add spatially coherent satin micro-variation cheaply.
    private static func makeBeadBlastedNormalMap(size: Int) -> (CGImage?, [Float]) {
        guard size > 0, (size & (size - 1)) == 0 else { return (nil, []) }
        let mask = size - 1
        let count = size * size

        @inline(__always)
        func latticeHash(_ ix: Int, _ iy: Int, _ seed: UInt32) -> Float {
            var h = UInt32(bitPattern: Int32(ix)) &* 374_761_393
            h &+= UInt32(bitPattern: Int32(iy)) &* 668_265_263
            h ^= seed &* 2_246_822_519
            h = (h ^ (h >> 13)) &* 1_274_126_177
            h ^= (h >> 16)
            return Float(h & 0x00FF_FFFF) / 8_388_607.5 - 1.0 // [-1, +1]
        }

        @inline(__always)
        func smoothPeriodicNoise(u: Float, v: Float, period: Int, seed: UInt32) -> Float {
            let pMask = period - 1
            let x = u * Float(period)
            let y = v * Float(period)
            let x0 = Int(floor(x))
            let y0 = Int(floor(y))
            let fx = x - Float(x0)
            let fy = y - Float(y0)
            // Quintic Hermite fade for smooth isotropic micro-dimple slopes (no grid creases).
            let sx = fx * fx * fx * (fx * (fx * 6.0 - 15.0) + 10.0)
            let sy = fy * fy * fy * (fy * (fy * 6.0 - 15.0) + 10.0)

            let ix0 = x0 & pMask
            let iy0 = y0 & pMask
            let ix1 = (x0 + 1) & pMask
            let iy1 = (y0 + 1) & pMask

            let n00 = latticeHash(ix0, iy0, seed)
            let n10 = latticeHash(ix1, iy0, seed)
            let n01 = latticeHash(ix0, iy1, seed)
            let n11 = latticeHash(ix1, iy1, seed)

            let nx0 = n00 + (n10 - n00) * sx
            let nx1 = n01 + (n11 - n01) * sx
            return nx0 + (nx1 - nx0) * sy
        }

        // 1. Synthesize multi-octave periodic isotropic micro-dimple heightfield on a torus.
        var raw = [Float](repeating: 0, count: count)
        let invSize = 1.0 / Float(size)
        for y in 0..<size {
            let v = Float(y) * invSize
            let row = y * size
            for x in 0..<size {
                let u = Float(x) * invSize
                let o1 = smoothPeriodicNoise(u: u, v: v, period: 64, seed: 0x1A2B_3C4D)
                let o2 = smoothPeriodicNoise(u: u, v: v, period: 128, seed: 0x5E6F_7A8B)
                let o3 = smoothPeriodicNoise(u: u, v: v, period: 256, seed: 0x9C0D_1E2F)
                raw[row + x] = o1 * 0.24 + o2 * 0.50 + o3 * 0.26
            }
        }

        // 2. Single periodic 3x3 binomial smoothing pass removes axis-aligned bias and keeps
        //    mipmaps clean and silky rather than sparkling with high-frequency aliasing.
        var smoothed = [Float](repeating: 0, count: count)
        var maxAbs: Float = 1e-5
        for y in 0..<size {
            let ym = ((y - 1) & mask) * size
            let y0 = y * size
            let yp = ((y + 1) & mask) * size
            for x in 0..<size {
                let xm = (x - 1) & mask
                let xp = (x + 1) & mask
                let sum =
                    raw[ym + xm] + 2.0 * raw[ym + x] + raw[ym + xp]
                    + 2.0 * raw[y0 + xm] + 4.0 * raw[y0 + x] + 2.0 * raw[y0 + xp]
                    + raw[yp + xm] + 2.0 * raw[yp + x] + raw[yp + xp]
                let val = sum * (1.0 / 16.0)
                smoothed[y0 + x] = val
                let a = abs(val)
                if a > maxAbs { maxAbs = a }
            }
        }
        let invMax = 1.0 / maxAbs
        for i in 0..<count {
            smoothed[i] *= invMax
        }

        // 3. Convert periodic central-difference height gradients into tangent-space normals.
        var pixels = [UInt8](repeating: 255, count: count * 4)
        let slopeStrength: Float = 2.40
        for y in 0..<size {
            let ym = ((y - 1) & mask) * size
            let y0 = y * size
            let yp = ((y + 1) & mask) * size
            for x in 0..<size {
                let xm = (x - 1) & mask
                let xp = (x + 1) & mask
                let dx = (smoothed[y0 + xp] - smoothed[y0 + xm]) * 0.5 * slopeStrength
                let dy = (smoothed[yp + x] - smoothed[ym + x]) * 0.5 * slopeStrength
                let n = simd_normalize(simd_float3(-dx, -dy, 1.0))

                let idx = (y0 + x) * 4
                pixels[idx + 0] = UInt8(min(255, max(0, Int((n.x * 0.5 + 0.5) * 255.0 + 0.5))))
                pixels[idx + 1] = UInt8(min(255, max(0, Int((n.y * 0.5 + 0.5) * 255.0 + 0.5))))
                pixels[idx + 2] = UInt8(min(255, max(0, Int((n.z * 0.5 + 0.5) * 255.0 + 0.5))))
                pixels[idx + 3] = 255
            }
        }

        // linearSRGB keeps raw 8-bit tangent-space normal bytes linear when sampled via custom
        // `uniform sampler2D frostedNormalMap` (DeviceRGB gets sRGB-decoded by SceneKit, turning
        // neutral 128/255 into ~0.214 and injecting a large constant normal tilt bias!).
        let cs = CGColorSpace(name: CGColorSpace.linearSRGB) ?? CGColorSpaceCreateDeviceRGB()
        let image = pixels.withUnsafeMutableBytes { rawBuf -> CGImage? in
            guard let baseAddr = rawBuf.baseAddress else { return nil }
            guard let ctx = CGContext(
                data: baseAddr,
                width: size,
                height: size,
                bitsPerComponent: 8,
                bytesPerRow: size * 4,
                space: cs,
                bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue
            ) else {
                return nil
            }
            return ctx.makeImage()
        }
        return (image, smoothed)
    }

    /// Decodes a SceneKit material property's texture contents (including USDZ `?offset=&size=`
    /// sub-range URLs, plain file URLs, NSImage, or CGImage) into a CGImage.
    private static func decodeMaterialImage(from contents: Any?) -> CGImage? {
        guard let contents else { return nil }
        if CFGetTypeID(contents as CFTypeRef) == CGImage.typeID {
            return (contents as! CGImage)
        }
        if let nsImage = contents as? NSImage {
            return nsImage.cgImage(forProposedRect: nil, context: nil, hints: nil)
        }
        if let url = contents as? URL {
            let comps = URLComponents(url: url, resolvingAgainstBaseURL: false)
            let offsetStr = comps?.queryItems?.first(where: { $0.name == "offset" })?.value
            let sizeStr = comps?.queryItems?.first(where: { $0.name == "size" })?.value

            let imageData: Data?
            if let offsetStr, let sizeStr,
               let offset = UInt64(offsetStr), let byteCount = Int(sizeStr), byteCount > 0 {
                let fileURL = URL(fileURLWithPath: url.path)
                if let fh = try? FileHandle(forReadingFrom: fileURL) {
                    defer { try? fh.close() }
                    try? fh.seek(toOffset: offset)
                    imageData = try? fh.read(upToCount: byteCount)
                } else {
                    imageData = nil
                }
            } else {
                imageData = try? Data(contentsOf: url)
            }

            if let data = imageData,
               let source = CGImageSourceCreateWithData(data as CFData, nil) {
                return CGImageSourceCreateImageAtIndex(source, 0, nil)
            }
        }
        return nil
    }

    /// Remaps a baked USDZ roughness map in memory so aluminum base roughness lifts from glossy
    /// (~0.27–0.28) to satin bead-blasted anodized aluminum (~0.45–0.46) with fine micro-roughness
    /// variation, while preserving higher matte roughness (~0.64) on laser-etched dark ink markings.
    private static func makeFrostedRoughnessMap(
        from contents: Any?,
        spec: FrostedMetalSpec,
        grainField: [Float],
        grainSize: Int
    ) -> CGImage? {
        guard let srcImage = decodeMaterialImage(from: contents) else { return nil }
        let width = srcImage.width
        let height = srcImage.height
        guard width > 0, height > 0 else { return nil }

        // DeviceGray keeps raw linear 8-bit roughness bytes bit-exact through CoreGraphics & SceneKit
        // (linearGray triggers a CoreGraphics gamma conversion on untagged PNGs and Metal upload).
        let grayCS = CGColorSpaceCreateDeviceGray()
        var pixels = [UInt8](repeating: 0, count: width * height)

        let drawn = pixels.withUnsafeMutableBytes { rawBuf -> Bool in
            guard let baseAddr = rawBuf.baseAddress,
                  let ctx = CGContext(
                      data: baseAddr,
                      width: width,
                      height: height,
                      bitsPerComponent: 8,
                      bytesPerRow: width,
                      space: grayCS,
                      bitmapInfo: CGImageAlphaInfo.none.rawValue
                  ) else {
                return false
            }
            ctx.interpolationQuality = .none
            ctx.draw(srcImage, in: CGRect(x: 0, y: 0, width: width, height: height))
            return true
        }
        guard drawn else { return nil }

        let srcBase = spec.sourceBaseRoughness
        let invSpan = 1.0 / max(0.01, spec.sourceInkRoughness - srcBase)
        let dstBase = spec.targetBaseRoughness
        let dstInk = spec.targetInkRoughness
        let noiseAmp = spec.roughnessNoiseAmp
        let hasGrain = grainField.count == grainSize * grainSize && grainSize > 0 && (grainSize & (grainSize - 1)) == 0
        let grainMask = grainSize - 1
        let maxY = height - 1
        let maxX = width - 1

        pixels.withUnsafeMutableBufferPointer { dst in
            grainField.withUnsafeBufferPointer { grain in
                for y in 0..<height {
                    let rowOff = y * width
                    let grainRowOff = (y & grainMask) * grainSize
                    let isBorderY = (y == 0 || y == maxY)
                    for x in 0..<width {
                        let idx = rowOff + x
                        let r = Float(dst[idx]) * (1.0 / 255.0)
                        var ink = (r - srcBase) * invSpan
                        if ink < 0.0 { ink = 0.0 }
                        else if ink > 1.0 { ink = 1.0 }

                        let metalWeight = 1.0 - ink
                        var outR = dstBase * metalWeight + dstInk * ink
                        if hasGrain && !isBorderY && x > 0 && x < maxX {
                            outR += grain[grainRowOff + (x & grainMask)] * noiseAmp * metalWeight
                        }
                        if outR < 0.04 { outR = 0.04 }
                        else if outR > 0.98 { outR = 0.98 }
                        dst[idx] = UInt8(outR * 255.0 + 0.5)
                    }
                }
            }
        }

        return pixels.withUnsafeMutableBytes { rawBuf -> CGImage? in
            guard let baseAddr = rawBuf.baseAddress,
                  let ctx = CGContext(
                      data: baseAddr,
                      width: width,
                      height: height,
                      bitsPerComponent: 8,
                      bytesPerRow: width,
                      space: grayCS,
                      bitmapInfo: CGImageAlphaInfo.none.rawValue
                  ) else {
                return nil
            }
            return ctx.makeImage()
        }
    }

    /// Procedural 512x256 360° studio cyclorama light-tent equirectangular IBL for bead-blasted
    /// anodized aluminum. Synthesized directly in world reflection direction `(dx, dy, dz)` using
    /// SceneKit's exact equirectangular convention (`u=0 -> +X`, `u=0.25 -> +Z`, `u=0.5 -> -X`,
    /// `u=0.75 -> -Z`, `v=0 -> +Y`, `v=1 -> -Y`) so both the `+Z` front and `-Z` back hemispheres
    /// share cohesive cool-silver reflections at every 360° orbit angle.
    private static func makeStudioEnvironment(width: Int, height: Int) -> CGImage? {
        guard width > 1, height > 1 else { return nil }
        var pixels = [UInt8](repeating: 0, count: width * height * 4)

        @inline(__always)
        func lobe(_ dir: simd_float3, _ target: simd_float3, power: Float) -> Float {
            let d = max(0.0, simd_dot(dir, target))
            return pow(d, power)
        }

        let dirFrontCenter = simd_normalize(simd_float3(-0.14, 0.14, 0.98))
        let dirFrontUpperLeft = simd_normalize(simd_float3(-0.48, 0.44, 0.76))
        let dirFrontLeftStrip = simd_normalize(simd_float3(-0.76, 0.08, 0.64))
        let dirFrontLowerFill = simd_normalize(simd_float3(0.08, -0.44, 0.89))
        let dirBackCenter = simd_normalize(simd_float3(0.0, 0.12, -0.99))
        let dirBackLeftWrap = simd_normalize(simd_float3(-0.62, 0.08, -0.78))
        let dirBackRightWrap = simd_normalize(simd_float3(0.62, 0.08, -0.78))
        let dirLeftRim = simd_normalize(simd_float3(-0.98, 0.08, 0.16))
        let dirRightRim = simd_normalize(simd_float3(0.98, 0.08, -0.10))
        let dirRightContour = simd_normalize(simd_float3(0.84, 0.0, 0.54))

        for y in 0..<height {
            let v = Float(y) / Float(height - 1) // 0 = +Y zenith, 1 = -Y nadir
            let theta = v * Float.pi
            let dy = cos(theta)
            let sinTheta = sin(theta)

            for x in 0..<width {
                let u = Float(x) / Float(width - 1)
                let phi = u * (2.0 * Float.pi)
                let dx = sinTheta * cos(phi)
                let dz = sinTheta * sin(phi)
                let dir = simd_float3(dx, dy, dz)

                // Cohesive 360° frosted studio light-tent base: neutral-cool silver dome with subtle
                // horizon graduation and balanced lower bounce so tilted front & back faces stay silver.
                let horizon = exp(-pow(dy / 0.24, 2.0))
                let upperCanopy = max(0.0, dy)
                let lowerBounce = max(0.0, -dy)
                let base: Float = 0.64 - 0.075 * horizon + 0.13 * upperCanopy + 0.12 * lowerBounce
                var r = base * 0.996
                var g = base * 0.999
                var b = base * 1.005

                // Front hemisphere (+Z) softboxes: lifts normal-incidence front (yaw=0°) and pure
                // back (yaw=180°) faces to bright, velvety cool-silver satin aluminum (~185-202 sRGB).
                let broadFront = lobe(dir, dirFrontCenter, power: 2.0) * 0.17
                let keyFront = lobe(dir, dirFrontUpperLeft, power: 3.4) * 0.15
                let stripLeft = lobe(dir, dirFrontLeftStrip, power: 4.5) * 0.14
                let fillFrontLow = lobe(dir, dirFrontLowerFill, power: 2.4) * 0.14

                // Controlled -Z back hemisphere wrap: calibrated to match front/rail cool-silver tone
                // across side-3/4 grazing angles (yaw ≈ ±105°..±120°) without charcoal drop-off or glare.
                let wrapBack = lobe(dir, dirBackCenter, power: 2.0) * 0.15
                let wrapBackL = lobe(dir, dirBackLeftWrap, power: 3.0) * 0.13
                let wrapBackR = lobe(dir, dirBackRightWrap, power: 3.0) * 0.13

                // Crisp left/right side rim highlights for sleek curved anodized rails.
                let rimL = lobe(dir, dirLeftRim, power: 6.0) * 0.14
                let rimR = lobe(dir, dirRightRim, power: 6.0) * 0.12

                let add = broadFront + keyFront + stripLeft + fillFrontLow
                    + wrapBack + wrapBackL + wrapBackR
                    + rimL + rimR
                r += add * 0.996
                g += add * 0.999
                b += add * 1.004

                // Subtle front-right metallic contour roll-off (preserves gentle 3D anodized rail
                // shading in hero front view without ever turning the back or sides dark).
                let contour = lobe(dir, dirRightContour, power: 6.0)
                let contourFactor = 1.0 - 0.18 * contour
                r *= contourFactor
                g *= contourFactor
                b *= contourFactor

                let idx = (y * width + x) * 4
                pixels[idx + 0] = UInt8(min(255, max(0, Int(r * 255.0))))
                pixels[idx + 1] = UInt8(min(255, max(0, Int(g * 255.0))))
                pixels[idx + 2] = UInt8(min(255, max(0, Int(b * 255.0))))
                pixels[idx + 3] = 255
            }
        }

        let cs = CGColorSpaceCreateDeviceRGB()
        return pixels.withUnsafeMutableBytes { rawBuf -> CGImage? in
            guard let baseAddr = rawBuf.baseAddress else { return nil }
            guard let ctx = CGContext(
                data: baseAddr,
                width: width,
                height: height,
                bitsPerComponent: 8,
                bytesPerRow: width * 4,
                space: cs,
                bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue
            ) else {
                return nil
            }
            return ctx.makeImage()
        }
    }

    private static func pivotTiltTransform(
        center: simd_float3,
        rx: Float,
        ry: Float,
        dz: Float
    ) -> simd_float4x4 {
        let toOrigin = translationMatrix(-center.x, -center.y, -center.z)
        let rotX = rotationXMatrix(rx)
        let rotY = rotationYMatrix(ry)
        let back = translationMatrix(center.x, center.y, center.z + dz)
        return back * rotY * rotX * toOrigin
    }

    private static func translationMatrix(_ tx: Float, _ ty: Float, _ tz: Float) -> simd_float4x4 {
        simd_float4x4(
            simd_float4(1, 0, 0, 0),
            simd_float4(0, 1, 0, 0),
            simd_float4(0, 0, 1, 0),
            simd_float4(tx, ty, tz, 1)
        )
    }

    private static func rotationXMatrix(_ radians: Float) -> simd_float4x4 {
        let c = cos(radians)
        let s = sin(radians)
        return simd_float4x4(
            simd_float4(1, 0, 0, 0),
            simd_float4(0, c, s, 0),
            simd_float4(0, -s, c, 0),
            simd_float4(0, 0, 0, 1)
        )
    }

    private static func rotationYMatrix(_ radians: Float) -> simd_float4x4 {
        let c = cos(radians)
        let s = sin(radians)
        return simd_float4x4(
            simd_float4(c, 0, -s, 0),
            simd_float4(0, 1, 0, 0),
            simd_float4(s, 0, c, 0),
            simd_float4(0, 0, 0, 1)
        )
    }

    private static func colorFromRGB(_ hexRGB: UInt32) -> NSColor {
        let r = CGFloat((hexRGB >> 16) & 0xFF) / 255.0
        let g = CGFloat((hexRGB >> 8) & 0xFF) / 255.0
        let b = CGFloat(hexRGB & 0xFF) / 255.0
        return NSColor(red: r, green: g, blue: b, alpha: 1.0)
    }

    /// Converts a 24-bit sRGB hex accent + glow intensity into a SceneKit shader uniform `vec4`
    /// calibrated for our HDR filmic camera (`exposureOffset` -0.24..-0.14) so warm accents like
    /// Xiaomi Orange (`0xFF6900`) render vibrantly without collapsing into dark brick-red.
    private static func glowVectorValue(hexRGB: UInt32, glow: Double) -> NSValue {
        let sr = Double((hexRGB >> 16) & 0xFF) / 255.0
        let sg = Double((hexRGB >> 8) & 0xFF) / 255.0
        let sb = Double(hexRGB & 0xFF) / 255.0
        // Mildly softened linearization (gamma 1.60) preserves mid-channel hue fidelity
        // (so Xiaomi Orange 0xFF6900 stays warm vibrant orange rather than brick-red)
        // through SceneKit's HDR filmic tone curve.
        let r = pow(sr, 1.60)
        let g = pow(sg, 1.60)
        let b = pow(sb, 1.60)
        return NSValue(scnVector4: SCNVector4(CGFloat(r), CGFloat(g), CGFloat(b), CGFloat(glow)))
    }

    private static func clampUnit(_ value: Double) -> Double {
        guard value.isFinite else { return 0.0 }
        return min(max(value, 0.0), 1.0)
    }

    private static func clampInt(_ value: Int, min minVal: Int, max maxVal: Int) -> Int {
        Swift.min(Swift.max(value, minVal), maxVal)
    }
}
