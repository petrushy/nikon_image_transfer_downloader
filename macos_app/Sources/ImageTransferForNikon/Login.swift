import Foundation

/// The tokens from a login, stored in the app's own rclone config. The drive
/// process renews them there, so only write while the drive is stopped.
struct Login {
    let accessToken: String
    let refreshToken: String
    let expiry: Int

    static let folder = FileManager.default
        .urls(for: .applicationSupportDirectory, in: .userDomainMask)[0]
        .appendingPathComponent("Image Transfer for Nikon")
    static let configFile = folder.appendingPathComponent("rclone.conf")

    static var exists: Bool { FileManager.default.fileExists(atPath: configFile.path) }

    /// Nil unless both tokens are well formed and the access token is still valid.
    init?(accessToken: String, refreshToken: String) {
        func isToken(_ s: String) -> Bool {
            !s.isEmpty && s.range(of: "[^A-Za-z0-9._~+/=-]", options: .regularExpression) == nil
        }
        guard isToken(accessToken), isToken(refreshToken),
              let expiry = Self.expiry(ofJWT: accessToken),
              expiry > Int(Date().timeIntervalSince1970) + 30
        else { return nil }
        self.accessToken = accessToken
        self.refreshToken = refreshToken
        self.expiry = expiry
    }

    func save() throws {
        let files = FileManager.default
        try files.createDirectory(at: Self.folder, withIntermediateDirectories: true,
                                  attributes: [.posixPermissions: 0o700])
        let text = """
        [nikon]
        type = nikon
        access_token = \(accessToken)
        refresh_token = \(refreshToken)
        token_expiry = \(expiry)

        """
        try? files.removeItem(at: Self.configFile)
        guard files.createFile(atPath: Self.configFile.path, contents: Data(text.utf8),
                               attributes: [.posixPermissions: 0o600])
        else { throw CocoaError(.fileWriteUnknown) }
    }

    static func delete() { try? FileManager.default.removeItem(at: configFile) }

    private static func expiry(ofJWT token: String) -> Int? {
        let parts = token.split(separator: ".")
        guard parts.count == 3 else { return nil }
        var payload = parts[1].replacingOccurrences(of: "-", with: "+")
            .replacingOccurrences(of: "_", with: "/")
        payload += String(repeating: "=", count: (4 - payload.count % 4) % 4)
        guard let data = Data(base64Encoded: payload),
              let claims = try? JSONSerialization.jsonObject(with: data) as? [String: Any]
        else { return nil }
        return claims["exp"] as? Int
    }
}
