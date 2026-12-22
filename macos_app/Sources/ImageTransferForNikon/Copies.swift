import Foundation

/// What to copy automatically, and where to.
struct CopySettings: Equatable {
    var enabled = false
    var folder = CopySettings.defaultFolder
    var types = "all"  // all, raw or jpeg
    var minutes = 5

    static let defaultFolder = FileManager.default.urls(for: .picturesDirectory, in: .userDomainMask)[0]
        .appendingPathComponent("Image Transfer for Nikon").path

    static func load(from store: UserDefaults = .standard) -> CopySettings {
        var s = CopySettings()
        s.enabled = store.bool(forKey: "copyEnabled")
        s.folder = store.string(forKey: "copyFolder") ?? s.folder
        s.types = store.string(forKey: "copyTypes") ?? s.types
        let minutes = store.integer(forKey: "copyMinutes")
        if minutes > 0 { s.minutes = minutes }
        return s
    }

    func save(to store: UserDefaults = .standard) {
        store.set(enabled, forKey: "copyEnabled")
        store.set(folder, forKey: "copyFolder")
        store.set(types, forKey: "copyTypes")
        store.set(minutes, forKey: "copyMinutes")
    }

    /// Only the default folder is created. Another one that is missing may be
    /// on a disk that is not connected.
    func createDefaultFolder() {
        guard folder == Self.defaultFolder else { return }
        try? FileManager.default.createDirectory(atPath: folder, withIntermediateDirectories: true)
    }

    /// One line for the helper. An empty folder stops copying, and interval 0
    /// copies once.
    func message(once: Bool) -> Data {
        struct Message: Encodable { let folder, types: String; let interval: Int }
        let message = Message(folder: enabled || once ? folder : "", types: types,
                              interval: enabled ? minutes * 60 : 0)
        return ((try? JSONEncoder().encode(message)) ?? Data()) + Data("\n".utf8)
    }
}

/// One line from the helper.
struct CopyStatus: Decodable, Equatable {
    let state: String
    let done: Int
    let total: Int
    let message: String?
    var time = Date()
    var willRetry = true

    private enum CodingKeys: String, CodingKey { case state, done, total, message }

    var busy: Bool { state == "checking" || state == "copying" }
    var failed: Bool { state == "error" }

    var label: String {
        let clock = time.formatted(date: .omitted, time: .shortened)
        switch state {
        case "checking": return "Checking for new files…"
        case "copying": return "Copying: \(done) of \(total) files done"
        case "idle" where done > 0: return "\(done) new \(done == 1 ? "file" : "files") copied at \(clock)"
        case "idle": return "No new files to copy at \(clock)"
        default: return "\(message ?? "Could not copy")." + (willRetry ? " Will try again." : "")
        }
    }
}
