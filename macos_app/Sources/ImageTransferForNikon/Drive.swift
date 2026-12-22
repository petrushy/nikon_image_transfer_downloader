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

    /// Finder shows the folder's name as the name of the drive.
    let mountPoint = FileManager.default.homeDirectoryForCurrentUser
        .appendingPathComponent("Image Transfer for Nikon")

    private var process: Process?
    private var lastError = ""

    func connect(openFinder: Bool) {
        guard process == nil else { return }
        state = .connecting
        lastError = ""
        do {
            try FileManager.default.createDirectory(at: mountPoint, withIntermediateDirectories: true)
            let process = try launchHelper()
            self.process = process
            Task { await waitForMount(process, openFinder: openFinder) }
        } catch {
            fail("Could not start the drive: \(error.localizedDescription)")
        }
    }

    func disconnect() async {
        if let process {
            state = .disconnecting
            self.process = nil
            process.interrupt()
            for _ in 0..<50 where process.isRunning { await pause(0.1) }
            await forceUnmount()
            if process.isRunning { process.terminate() }
        }
        removeMountPoint()
        state = Login.exists ? .disconnected : .loggedOut
    }

    func openInFinder() { NSWorkspace.shared.open(mountPoint) }

    func fail(_ reason: String) { state = .failed(reason) }

    /// Removes a mount left behind if the app did not quit normally.
    func cleanUpAfterCrash() async {
        await forceUnmount()
        removeMountPoint()
    }

    // MARK: - Helper process

    private func launchHelper() throws -> Process {
        let process = Process()
        process.executableURL = Bundle.main.url(forAuxiliaryExecutable: "nikon-drive")
        process.arguments = [
            "nfsmount", "nikon:", mountPoint.path, "--config", Login.configFile.path,
            "--read-only", "--vfs-cache-mode", "full", "--dir-cache-time", "1m",
        ]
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
        return process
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
                if openFinder { openInFinder() }
                return
            }
            await pause(0.1)
        }
        await disconnect()
        fail("Could not connect. \(lastError)")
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

    private func forceUnmount() async {
        guard isMounted else { return }
        let umount = Process()
        umount.executableURL = URL(fileURLWithPath: "/sbin/umount")
        umount.arguments = ["-f", mountPoint.path]
        guard (try? umount.run()) != nil else { return }
        for _ in 0..<50 where umount.isRunning { await pause(0.1) }
    }

    /// `rmdir` only removes an empty folder, so it cannot delete files.
    private func removeMountPoint() {
        if !isMounted { rmdir(mountPoint.path) }
    }

    private func pause(_ seconds: Double) async {
        try? await Task.sleep(nanoseconds: UInt64(seconds * 1_000_000_000))
    }
}
