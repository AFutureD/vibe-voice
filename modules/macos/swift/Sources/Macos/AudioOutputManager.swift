import AudioToolbox
import AVFoundation
import CoreAudio
import Foundation

final class AudioOutputManager: @unchecked Sendable {
    private static let defaultSampleRate = 16_000
    private static let idleStopGraceSeconds: TimeInterval = 2.5
    private static let aggregatePrefix = "CADefaultDeviceAggregate-"
    private static let virtualMicUIDs: Set<String> = [
        "MiRemoteV2ch_UID",
        "BlackHole2ch_UID",
    ]
    private static let virtualMicNameKeywords: [String] = [
        "miremotev",
        "blackhole",
        "sayall",
    ]

    // Lock ordering rule: always acquire engineLock before stateLock (never reverse).
    // Buffer playback completion callbacks and fast queries only ever acquire stateLock,
    // so player.stop() inside engineLock can never deadlock with callbacks.
    private let engineLock = NSLock()
    private let stateLock = NSLock()
    private let idleStopQueue = DispatchQueue(label: "com.xiaomiremote.macos.audio.idle", qos: .utility)

    // Owned by engineLock:
    private var engine: AVAudioEngine?
    private var player: AVAudioPlayerNode?
    private var pcmFormat: AVAudioFormat?
    private var configuredDeviceID: AudioDeviceID = AudioDeviceID(kAudioObjectUnknown)
    private var configuredIsVirtualMic = false
    private var configuredSampleRate = AudioOutputManager.defaultSampleRate

    // Owned by stateLock:
    private var volumePercent: Int = 100
    private var writtenSamples: Int64 = 0
    private var clippedSamples: Int64 = 0
    private var pendingBuffers: Int = 0
    private var running: Bool = false
    private var activeDeviceUID: String = ""
    private var generation: UInt64 = 0
    private var activitySeq: UInt64 = 0
    private var idleStopWorkItem: DispatchWorkItem?

    deinit {
        stopAudio()
    }

    // MARK: - CoreAudio Device Catalog

    static func listOutputDevices() -> [AudioDevice] {
        let defaultOutputID = defaultOutputDeviceID()
        let deviceIDs = allDeviceIDs()
        var result: [AudioDevice] = []
        result.reserveCapacity(deviceIDs.count)

        for deviceID in deviceIDs {
            let channels = outputChannelCount(for: deviceID)
            guard channels > 0 else { continue }

            guard let uid = stringProperty(deviceID: deviceID, selector: kAudioDevicePropertyDeviceUID),
                  !uid.isEmpty,
                  !uid.hasPrefix(aggregatePrefix) else {
                continue
            }

            let name = stringProperty(deviceID: deviceID, selector: kAudioObjectPropertyName) ?? uid
            let virtualMic = isVirtualMicDevice(uid: uid, name: name)
            let isDefault = (deviceID == defaultOutputID)

            result.append(AudioDevice(
                uid: uid,
                name: name,
                channels: channels,
                isVirtualMic: virtualMic,
                isDefault: isDefault
            ))
        }

        return result
    }

    static func isVirtualMicDevice(uid: String, name: String) -> Bool {
        if virtualMicUIDs.contains(uid) {
            return true
        }
        let lowered = name.lowercased()
        for keyword in virtualMicNameKeywords {
            if lowered.contains(keyword) {
                return true
            }
        }
        return false
    }

    // MARK: - Targeted Output Lifecycle

    func configureAudioOutput(deviceUID: String, sampleRate: Int) throws {
        if sampleRate < 0 {
            throw MacosError.invalidArgument
        }
        let effectiveSampleRate = sampleRate > 0 ? sampleRate : Self.defaultSampleRate

        let target: (id: AudioDeviceID, uid: String, isVirtualMic: Bool)
        if deviceUID.isEmpty {
            let defaultID = Self.defaultOutputDeviceID()
            guard defaultID != AudioDeviceID(kAudioObjectUnknown),
                  Self.outputChannelCount(for: defaultID) > 0,
                  let resolvedUID = Self.stringProperty(deviceID: defaultID, selector: kAudioDevicePropertyDeviceUID) else {
                throw MacosError.deviceNotFound
            }
            let name = Self.stringProperty(deviceID: defaultID, selector: kAudioObjectPropertyName) ?? resolvedUID
            target = (defaultID, resolvedUID, Self.isVirtualMicDevice(uid: resolvedUID, name: name))
        } else {
            guard let found = Self.findOutputDevice(uid: deviceUID) else {
                throw MacosError.deviceNotFound
            }
            target = found
        }

        guard let format = AVAudioFormat(
            commonFormat: .pcmFormatFloat32,
            sampleRate: Double(effectiveSampleRate),
            channels: 1,
            interleaved: false
        ) else {
            throw MacosError.audioEngineFailed
        }

        engineLock.lock()
        defer { engineLock.unlock() }

        // Invalidate previous session before stopping old player/engine so stale callbacks are ignored.
        let oldPlayer = player
        let oldEngine = engine
        stateLock.lock()
        let prevIdleWork = idleStopWorkItem
        idleStopWorkItem = nil
        generation &+= 1
        activitySeq &+= 1
        pendingBuffers = 0
        running = false
        stateLock.unlock()
        prevIdleWork?.cancel()

        oldPlayer?.stop()
        oldEngine?.stop()
        engine = nil
        player = nil
        pcmFormat = nil

        // Build & prepare the engine bound to target.id WITHOUT starting CoreAudio HAL IO yet.
        // The engine starts lazily on the first writePCM16 and auto-stops after idleStopGraceSeconds
        // of silence so idle CPU & HAL wakeups stay at 0%.
        let (newEngine, newPlayer) = try Self.buildPreparedEngine(
            deviceID: target.id,
            isVirtualMic: target.isVirtualMic,
            format: format
        )

        engine = newEngine
        player = newPlayer
        pcmFormat = format
        configuredDeviceID = target.id
        configuredIsVirtualMic = target.isVirtualMic
        configuredSampleRate = effectiveSampleRate

        stateLock.lock()
        writtenSamples = 0
        clippedSamples = 0
        pendingBuffers = 0
        running = false
        activeDeviceUID = target.uid
        stateLock.unlock()
    }

    private static func buildPreparedEngine(
        deviceID: AudioDeviceID,
        isVirtualMic: Bool,
        format: AVAudioFormat
    ) throws -> (AVAudioEngine, AVAudioPlayerNode) {
        if isVirtualMic {
            repairVirtualMicAudibility(deviceID: deviceID)
        }

        let newEngine = AVAudioEngine()
        let newPlayer = AVAudioPlayerNode()

        // Bind the engine's output unit directly to deviceID without changing macOS system defaults.
        guard let outputUnit = newEngine.outputNode.audioUnit else {
            throw MacosError.audioEngineFailed
        }
        var devID = deviceID
        let bindStatus = AudioUnitSetProperty(
            outputUnit,
            kAudioOutputUnitProperty_CurrentDevice,
            kAudioUnitScope_Global,
            0,
            &devID,
            UInt32(MemoryLayout<AudioDeviceID>.size)
        )
        guard bindStatus == noErr else {
            throw MacosError.audioEngineFailed
        }

        newEngine.attach(newPlayer)
        newEngine.connect(newPlayer, to: newEngine.mainMixerNode, format: format)
        newEngine.connect(newEngine.mainMixerNode, to: newEngine.outputNode, format: nil)
        newEngine.mainMixerNode.outputVolume = 1.0
        newEngine.prepare()
        return (newEngine, newPlayer)
    }

    private static func buildAndStartEngine(
        deviceID: AudioDeviceID,
        isVirtualMic: Bool,
        format: AVAudioFormat
    ) throws -> (AVAudioEngine, AVAudioPlayerNode) {
        let (newEngine, newPlayer) = try buildPreparedEngine(
            deviceID: deviceID,
            isVirtualMic: isVirtualMic,
            format: format
        )
        do {
            try newEngine.start()
        } catch {
            newEngine.stop()
            throw MacosError.audioEngineFailed
        }
        newPlayer.play()
        return (newEngine, newPlayer)
    }

    func setOutputVolumePercent(percent: Int) {
        let clamped = max(0, min(1000, percent))
        stateLock.lock()
        volumePercent = clamped
        stateLock.unlock()
    }

    func writePCM16(pcmLE: Data) throws {
        // CRITICAL: Copy Go's lent []byte buffer immediately before any processing.
        let bytes = Data(pcmLE)
        let sampleCount = bytes.count / 2
        guard sampleCount > 0 else { return }

        engineLock.lock()
        defer { engineLock.unlock() }

        guard var activeEngine = engine, var activePlayer = player, let format = pcmFormat else {
            throw MacosError.audioEngineFailed
        }

        // Cancel any pending idle auto-stop before starting/scheduling.
        stateLock.lock()
        let prevIdleWork = idleStopWorkItem
        idleStopWorkItem = nil
        activitySeq &+= 1
        stateLock.unlock()
        prevIdleWork?.cancel()

        // Lazily start engine if configured and stopped (rebuilding if HAL config changed).
        if !activeEngine.isRunning {
            if configuredIsVirtualMic && configuredDeviceID != AudioDeviceID(kAudioObjectUnknown) {
                Self.repairVirtualMicAudibility(deviceID: configuredDeviceID)
            }
            activeEngine.prepare()
            do {
                try activeEngine.start()
            } catch {
                activePlayer.stop()
                activeEngine.stop()
                do {
                    let rebuilt = try Self.buildAndStartEngine(
                        deviceID: configuredDeviceID,
                        isVirtualMic: configuredIsVirtualMic,
                        format: format
                    )
                    engine = rebuilt.0
                    player = rebuilt.1
                    activeEngine = rebuilt.0
                    activePlayer = rebuilt.1
                } catch {
                    stateLock.lock()
                    running = false
                    stateLock.unlock()
                    throw MacosError.audioEngineFailed
                }
            }
        }
        if !activePlayer.isPlaying {
            activePlayer.play()
        }

        guard let buffer = AVAudioPCMBuffer(
            pcmFormat: format,
            frameCapacity: AVAudioFrameCount(sampleCount)
        ), let channelData = buffer.floatChannelData else {
            throw MacosError.audioEngineFailed
        }
        buffer.frameLength = AVAudioFrameCount(sampleCount)

        stateLock.lock()
        let currentVolume = volumePercent
        let currentGeneration = generation
        running = true
        stateLock.unlock()

        let gain = Float(currentVolume) / 100.0
        let invScale: Float = 1.0 / Float(Int16.max)
        let dst = channelData[0]
        var clipped: Int64 = 0

        bytes.withUnsafeBytes { raw in
            for i in 0..<sampleCount {
                let lo = UInt16(raw[i * 2])
                let hi = UInt16(raw[i * 2 + 1])
                let sample = Int16(bitPattern: lo | (hi << 8))
                var scaled = (Float(sample) * invScale) * gain
                if scaled > 1.0 {
                    scaled = 1.0
                    clipped += 1
                } else if scaled < -1.0 {
                    scaled = -1.0
                    clipped += 1
                }
                dst[i] = scaled
            }
        }

        stateLock.lock()
        writtenSamples += Int64(sampleCount)
        clippedSamples += clipped
        pendingBuffers += 1
        stateLock.unlock()

        activePlayer.scheduleBuffer(buffer, completionCallbackType: .dataPlayedBack) { [weak self] _ in
            self?.handleBufferPlayed(expectedGeneration: currentGeneration)
        }
    }

    func drainAudio(maxWaitMs: Int) async throws {
        try Task.checkCancellation()
        if maxWaitMs <= 0 {
            return
        }

        let waitNs = UInt64(maxWaitMs) * 1_000_000
        let startNs = DispatchTime.now().uptimeNanoseconds
        let deadlineNs = startNs &+ waitNs
        let pollIntervalNs: UInt64 = 5_000_000 // 5 ms

        while true {
            try Task.checkCancellation()

            stateLock.lock()
            let pending = pendingBuffers
            let isRunning = running
            stateLock.unlock()

            if pending <= 0 || !isRunning {
                return
            }

            let nowNs = DispatchTime.now().uptimeNanoseconds
            if nowNs >= deadlineNs {
                return
            }

            let remaining = deadlineNs - nowNs
            try await Task.sleep(nanoseconds: min(pollIntervalNs, remaining))
        }
    }

    func stopAudio() {
        engineLock.lock()
        defer { engineLock.unlock() }

        stateLock.lock()
        let prevIdleWork = idleStopWorkItem
        idleStopWorkItem = nil
        generation &+= 1
        activitySeq &+= 1
        pendingBuffers = 0
        running = false
        stateLock.unlock()
        prevIdleWork?.cancel()

        player?.stop()
        engine?.stop()
    }

    func audioStats() -> AudioStats {
        stateLock.lock()
        defer { stateLock.unlock() }
        return AudioStats(
            writtenSamples: writtenSamples,
            clippedSamples: clippedSamples,
            pendingBuffers: pendingBuffers,
            running: running,
            activeDeviceUID: activeDeviceUID
        )
    }

    private func handleBufferPlayed(expectedGeneration: UInt64) {
        var shouldScheduleIdleStop = false
        var expectedActivity: UInt64 = 0

        stateLock.lock()
        if generation == expectedGeneration && pendingBuffers > 0 {
            pendingBuffers -= 1
            if pendingBuffers == 0 && running {
                shouldScheduleIdleStop = true
                expectedActivity = activitySeq
            }
        }
        stateLock.unlock()

        if shouldScheduleIdleStop {
            scheduleIdleStop(expectedGeneration: expectedGeneration, expectedActivity: expectedActivity)
        }
    }

    private func scheduleIdleStop(expectedGeneration: UInt64, expectedActivity: UInt64) {
        let workItem = DispatchWorkItem { [weak self] in
            self?.performIdleStopIfStillIdle(
                expectedGeneration: expectedGeneration,
                expectedActivity: expectedActivity
            )
        }

        stateLock.lock()
        guard generation == expectedGeneration && activitySeq == expectedActivity && pendingBuffers == 0 && running else {
            stateLock.unlock()
            return
        }
        let prevIdleWork = idleStopWorkItem
        idleStopWorkItem = workItem
        stateLock.unlock()

        prevIdleWork?.cancel()
        idleStopQueue.asyncAfter(deadline: .now() + Self.idleStopGraceSeconds, execute: workItem)
    }

    private func performIdleStopIfStillIdle(expectedGeneration: UInt64, expectedActivity: UInt64) {
        // Lock ordering preserved: engineLock BEFORE stateLock.
        engineLock.lock()
        defer { engineLock.unlock() }

        stateLock.lock()
        guard generation == expectedGeneration && activitySeq == expectedActivity && pendingBuffers == 0 && running else {
            stateLock.unlock()
            return
        }
        idleStopWorkItem = nil
        running = false
        stateLock.unlock()

        player?.stop()
        engine?.stop()
    }

    // MARK: - CoreAudio HAL Helpers

    private static func allDeviceIDs() -> [AudioDeviceID] {
        var address = AudioObjectPropertyAddress(
            mSelector: kAudioHardwarePropertyDevices,
            mScope: kAudioObjectPropertyScopeGlobal,
            mElement: kAudioObjectPropertyElementMain
        )
        var dataSize: UInt32 = 0
        let sizeStatus = AudioObjectGetPropertyDataSize(
            AudioObjectID(kAudioObjectSystemObject),
            &address,
            0,
            nil,
            &dataSize
        )
        guard sizeStatus == noErr, dataSize > 0 else { return [] }

        let count = Int(dataSize) / MemoryLayout<AudioDeviceID>.size
        var ids = [AudioDeviceID](repeating: 0, count: count)
        let dataStatus = AudioObjectGetPropertyData(
            AudioObjectID(kAudioObjectSystemObject),
            &address,
            0,
            nil,
            &dataSize,
            &ids
        )
        guard dataStatus == noErr else { return [] }
        return ids
    }

    private static func defaultOutputDeviceID() -> AudioDeviceID {
        var address = AudioObjectPropertyAddress(
            mSelector: kAudioHardwarePropertyDefaultOutputDevice,
            mScope: kAudioObjectPropertyScopeGlobal,
            mElement: kAudioObjectPropertyElementMain
        )
        var deviceID = AudioDeviceID(kAudioObjectUnknown)
        var size = UInt32(MemoryLayout<AudioDeviceID>.size)
        let status = AudioObjectGetPropertyData(
            AudioObjectID(kAudioObjectSystemObject),
            &address,
            0,
            nil,
            &size,
            &deviceID
        )
        guard status == noErr else { return AudioDeviceID(kAudioObjectUnknown) }
        return deviceID
    }

    private static func outputChannelCount(for deviceID: AudioDeviceID) -> Int {
        var address = AudioObjectPropertyAddress(
            mSelector: kAudioDevicePropertyStreamConfiguration,
            mScope: kAudioDevicePropertyScopeOutput,
            mElement: kAudioObjectPropertyElementMain
        )
        var dataSize: UInt32 = 0
        let sizeStatus = AudioObjectGetPropertyDataSize(deviceID, &address, 0, nil, &dataSize)
        guard sizeStatus == noErr, dataSize >= UInt32(MemoryLayout<AudioBufferList>.size) else {
            return 0
        }

        let raw = UnsafeMutableRawPointer.allocate(
            byteCount: Int(dataSize),
            alignment: MemoryLayout<AudioBufferList>.alignment
        )
        defer { raw.deallocate() }

        let status = AudioObjectGetPropertyData(deviceID, &address, 0, nil, &dataSize, raw)
        guard status == noErr else { return 0 }

        let listPtr = raw.bindMemory(to: AudioBufferList.self, capacity: 1)
        let buffers = UnsafeMutableAudioBufferListPointer(listPtr)
        var channels = 0
        for buf in buffers {
            channels += Int(buf.mNumberChannels)
        }
        return channels
    }

    private static func stringProperty(
        deviceID: AudioDeviceID,
        selector: AudioObjectPropertySelector
    ) -> String? {
        var address = AudioObjectPropertyAddress(
            mSelector: selector,
            mScope: kAudioObjectPropertyScopeGlobal,
            mElement: kAudioObjectPropertyElementMain
        )
        guard AudioObjectHasProperty(deviceID, &address) else { return nil }
        var cfValue: Unmanaged<CFString>?
        var size = UInt32(MemoryLayout<Unmanaged<CFString>?>.size)
        let status = AudioObjectGetPropertyData(deviceID, &address, 0, nil, &size, &cfValue)
        guard status == noErr, let unwrapped = cfValue else { return nil }
        return unwrapped.takeRetainedValue() as String
    }

    private static func findOutputDevice(uid targetUID: String) -> (id: AudioDeviceID, uid: String, isVirtualMic: Bool)? {
        for deviceID in allDeviceIDs() {
            guard outputChannelCount(for: deviceID) > 0 else { continue }
            guard let uid = stringProperty(deviceID: deviceID, selector: kAudioDevicePropertyDeviceUID),
                  uid == targetUID else {
                continue
            }
            let name = stringProperty(deviceID: deviceID, selector: kAudioObjectPropertyName) ?? uid
            return (deviceID, uid, isVirtualMicDevice(uid: uid, name: name))
        }
        return nil
    }

    private static func repairVirtualMicAudibility(deviceID: AudioDeviceID) {
        let scopes: [AudioObjectPropertyScope] = [
            kAudioDevicePropertyScopeOutput,
            kAudioDevicePropertyScopeInput,
        ]
        let elements: [AudioObjectPropertyElement] = [
            kAudioObjectPropertyElementMain,
            1,
            2,
        ]

        for scope in scopes {
            for element in elements {
                var muteAddr = AudioObjectPropertyAddress(
                    mSelector: kAudioDevicePropertyMute,
                    mScope: scope,
                    mElement: element
                )
                if AudioObjectHasProperty(deviceID, &muteAddr) {
                    var settable: DarwinBoolean = false
                    if AudioObjectIsPropertySettable(deviceID, &muteAddr, &settable) == noErr, settable.boolValue {
                        var unmuted: UInt32 = 0
                        _ = AudioObjectSetPropertyData(
                            deviceID,
                            &muteAddr,
                            0,
                            nil,
                            UInt32(MemoryLayout<UInt32>.size),
                            &unmuted
                        )
                    }
                }

                var volAddr = AudioObjectPropertyAddress(
                    mSelector: kAudioDevicePropertyVolumeScalar,
                    mScope: scope,
                    mElement: element
                )
                if AudioObjectHasProperty(deviceID, &volAddr) {
                    var settable: DarwinBoolean = false
                    if AudioObjectIsPropertySettable(deviceID, &volAddr, &settable) == noErr, settable.boolValue {
                        var fullVolume: Float32 = 1.0
                        _ = AudioObjectSetPropertyData(
                            deviceID,
                            &volAddr,
                            0,
                            nil,
                            UInt32(MemoryLayout<Float32>.size),
                            &fullVolume
                        )
                    }
                }
            }
        }
    }
}
