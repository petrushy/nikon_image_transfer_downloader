import AppKit
import Darwin

/// Runs the bundled `nikon-drive` helper, which mounts the cloud over NFS.
@MainActor
final class Drive: ObservableObject {
    static let shared = Drive()

    enum State: Equatable {
        case loggedOut, disconnected, connecting, connected, disconnecting
        case failed(String)

        var label: String {
            switch self {
            case .loggedOut: return "Not logged in"
            case .disconnected: return "Not connected"
            case .connecting: return "Connecting…"
            case .connected: return "Connected"
            case .disconnecting: return "Disconnecting…"
            case .failed(let reason): return reason
            }
        }

        var icon: String {
            switch self {
            case .connected: return "camera.fill"
            case .loggedOut, .failed: return "exclamationmark.triangle"
            default: return "camera"
            }
        }
    }

    @Published private(set) var state: State = Login.exists ? .disconnected : .loggedOut

    /// Files on the drive when last counted. Nil if the drive did not answer.
    @Published private(set) var fileCount: Int?

    @Published var copySettings = CopySettings.load() {
        didSet {
            guard copySettings != oldValue else { return }
            copySettings.save()
            sendCopySettings()
        }
    }
    @Published private(set) var copyStatus: CopyStatus? {
        didSet { keepAwake(copyStatus?.state == "copying") }
    }

    var icon: String { copyStatus?.failed == true ? "exclamationmark.triangle" : state.icon }

    var label: String {
        guard state == .connected, let fileCount else { return state.label }
        return "Connected – \(fileCount) \(fileCount == 1 ? "file" : "files")"
    }

    /// Finder shows the folder's name as the name of the drive.
    let mountPoint = FileManager.default.homeDirectoryForCurrentUser
        .appendingPathComponent("Image Transfer for Nikon")

    private var process: Process?
    private var helperInput: FileHandle?
    private var disconnecting: Task<Void, Never>?
    private var copyingOnce = false
    private var copyActivity: NSObjectProtocol?
    private var lastError = ""
    private var counting = false

    func connect(openFinder: Bool) {
        guard process == nil, disconnecting == nil else { return }
        state = .connecting
        lastError = ""
        fileCount = nil
        do {
            try FileManager.default.createDirectory(at: mountPoint, withIntermediateDirectories: true)
            let process = try launchHelper()
            self.process = process
            Task { await waitForMount(process, openFinder: openFinder) }
        } catch {
            fail("Could not start the drive: \(error.localizedDescription)")
        }
    }

    /// Returns when the old drive is completely gone. Every connection uses the
    /// same folder, so a late unmount would otherwise remove the next one.
    func disconnect() async {
        if let disconnecting { return await disconnecting.value }
        let task = Task {
            await stop()
            disconnecting = nil
        }
        disconnecting = task
        await task.value
    }

    private func stop() async {
        if let process {
            state = .disconnecting
            self.process = nil
            stopCopying()
            // Unmount before stopping the helper: it would use `diskutil`, which
            // can wait a long time for other apps. The helper stops by itself
            // after a normal unmount, but does not notice a forced one.
            await unmount()
            for _ in 0..<10 where process.isRunning { await pause(0.1) }
            if process.isRunning { process.interrupt() }
            for _ in 0..<150 where process.isRunning { await pause(0.1) }
            if process.isRunning { kill(process.processIdentifier, SIGKILL) }
        }
        removeMountPoint()
        state = Login.exists ? .disconnected : .loggedOut
    }

    /// Reads the drive itself, so a count also shows that the drive works.
    func countFiles() {
        guard state == .connected, !counting, let process else { return }
        counting = true
        let folder = mountPoint
        Task {
            let count = await Task.detached { Self.countFiles(in: folder) }.value
            counting = false
            if process === self.process { fileCount = isMounted ? count : nil }
        }
        Task {
            await pause(5)
            if counting, process === self.process { fileCount = nil }
        }
    }

    private nonisolated static func countFiles(in folder: URL) -> Int? {
        var failed = false
        guard let items = FileManager.default.enumerator(
            at: folder, includingPropertiesForKeys: [.isRegularFileKey], options: .skipsHiddenFiles,
            errorHandler: { _, _ in failed = true; return false })
        else { return nil }
        var count = 0
        for case let item as URL in items
        where (try? item.resourceValues(forKeys: [.isRegularFileKey]))?.isRegularFile == true { count += 1 }
        return failed ? nil : count
    }

    func openInFinder() { NSWorkspace.shared.open(mountPoint) }

    func openCopies() { NSWorkspace.shared.open(URL(fileURLWithPath: copySettings.folder)) }

    func fail(_ reason: String) { state = .failed(reason) }

    /// Removes a mount left behind if the app did not quit normally.
    func cleanUpAfterCrash() async {
        await umount(["-f"])
        removeMountPoint()
    }

    // MARK: - Helper process

    private func launchHelper() throws -> Process {
        let process = Process()
        process.executableURL = Bundle.main.url(forAuxiliaryExecutable: "nikon-drive")
        process.arguments = [
            "nfsmount", "nikon:", mountPoint.path, "--config", Login.configFile.path,
            "--read-only", "--vfs-cache-mode", "full", "--dir-cache-time", "1m", "--timeout", "30s", "--copy-control",
        ]
        let input = Pipe(), output = Pipe()
        process.standardInput = input
        process.standardOutput = output
        // Without this, writing to a helper that just stopped would end the app.
        _ = fcntl(input.fileHandleForWriting.fileDescriptor, F_SETNOSIGPIPE, 1)
        Task { await readCopyStatus(output.fileHandleForReading, from: process) }
        let errors = Pipe()
        process.standardError = errors
        errors.fileHandleForReading.readabilityHandler = { handle in
            let data = handle.availableData
            if data.isEmpty { handle.readabilityHandler = nil; return }
            let text = String(decoding: data, as: UTF8.self)
            Task { @MainActor in self.read(text, from: process) }
        }
        process.terminationHandler = { process in
            Task { @MainActor in self.helperStopped(process) }
        }
        try process.run()
        helperInput = input.fileHandleForWriting
        return process
    }

    /// Starts a check right away, also if automatic copying is off.
    func syncNow() {
        guard canSyncNow else { return }
        sendCopySettings(once: true)
    }

    /// Not while busy, as new settings make the helper start over.
    var canSyncNow: Bool { state == .connected && copyStatus?.busy != true }

    private func sendCopySettings(once: Bool = false) {
        copyStatus = nil
        copyingOnce = once && !copySettings.enabled
        guard state == .connected else { return }
        if copySettings.enabled || once { copySettings.createDefaultFolder() }
        try? helperInput?.write(contentsOf: copySettings.message(once: once))
    }

    /// The helper stops copying, and removes unfinished files, when its input ends.
    private func stopCopying() {
        try? helperInput?.close()
        helperInput = nil
        copyStatus = nil
    }

    /// Stops the Mac from going to sleep by itself in the middle of a copy.
    private func keepAwake(_ awake: Bool) {
        if awake, copyActivity == nil {
            copyActivity = ProcessInfo.processInfo.beginActivity(
                options: [.idleSystemSleepDisabled, .suddenTerminationDisabled], reason: "Copying new photos")
        } else if !awake, let activity = copyActivity {
            ProcessInfo.processInfo.endActivity(activity)
            copyActivity = nil
        }
    }

    private func readCopyStatus(_ output: FileHandle, from process: Process) async {
        do {
            for try await line in output.bytes.lines {
                guard process === self.process, copySettings.enabled || copyingOnce,
                      var status = try? JSONDecoder().decode(CopyStatus.self, from: Data(line.utf8))
                else { continue }
                status.willRetry = copySettings.enabled
                copyStatus = status
            }
        } catch {}
    }

    private func read(_ text: String, from process: Process) {
        guard process === self.process else { return }
        if let line = text.split(separator: "\n").last { lastError = String(line.suffix(200)) }
        if text.contains("config reconnect") {
            Task {
                await disconnect()
                Login.delete()
                state = .loggedOut
            }
        }
    }

    private func helperStopped(_ process: Process) {
        guard process === self.process else { return }
        self.process = nil
        stopCopying()
        removeMountPoint()
        // Ejecting the drive in Finder also ends up here.
        if state == .connected { state = .disconnected } else {
            fail("Could not connect. \(lastError)")
        }
    }

    private func waitForMount(_ process: Process, openFinder: Bool) async {
        for _ in 0..<150 {
            guard process === self.process else { return }
            if isMounted {
                state = .connected
                countFiles()
                sendCopySettings()
                if openFinder { openInFinder() }
                await watchMount(process)
                return
            }
            await pause(0.1)
        }
        await disconnect()
        fail("Could not connect. \(lastError)")
    }

    /// The helper keeps running if something else forces the drive to unmount.
    private func watchMount(_ process: Process) async {
        while process === self.process {
            if !isMounted { return await disconnect() }
            await pause(2)
        }
    }

    // MARK: - Mount point

    /// Uses cached information, so it cannot hang on a dead mount.
    private var isMounted: Bool {
        var list: UnsafeMutablePointer<statfs>?
        let count = getmntinfo_r_np(&list, MNT_NOWAIT)
        defer { free(list) }
        guard let list else { return false }
        return (0..<Int(count)).contains { i in
            withUnsafePointer(to: list[i].f_mntonname) {
                $0.withMemoryRebound(to: CChar.self, capacity: Int(MAXPATHLEN)) { String(cString: $0) }
            } == mountPoint.path
        }
    }

    private func unmount() async {
        await umount([])
        await umount(["-f"])  // in case files are open
    }

    private func umount(_ options: [String]) async {
        guard isMounted else { return }
        let umount = Process()
        umount.executableURL = URL(fileURLWithPath: "/sbin/umount")
        umount.arguments = options + [mountPoint.path]
        guard (try? umount.run()) != nil else { return }
        for _ in 0..<50 where umount.isRunning { await pause(0.1) }
        if umount.isRunning { kill(umount.processIdentifier, SIGKILL) }
    }

    /// `rmdir` only removes an empty folder, so it cannot delete files.
    private func removeMountPoint() {
        if !isMounted { rmdir(mountPoint.path) }
    }

    private func pause(_ seconds: Double) async {
        try? await Task.sleep(nanoseconds: UInt64(seconds * 1_000_000_000))
    }
}
