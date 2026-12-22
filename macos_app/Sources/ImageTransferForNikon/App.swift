import SwiftUI

@main
struct ImageTransferForNikonApp: App {
    @NSApplicationDelegateAdaptor(AppDelegate.self) private var delegate
    @ObservedObject private var drive = Drive.shared

    var body: some Scene {
        MenuBarExtra("Image Transfer for Nikon", systemImage: drive.icon) {
            Text(drive.label)
            if let copies = drive.copyStatus { Text(copies.label) }
            Divider()
            switch drive.state {
            case .loggedOut:
                Button("Log In…") { LoginWindow.shared.show() }
            case .disconnected, .failed:
                Button("Connect") { drive.connect(openFinder: true) }
                Button("Log In Again…") { LoginWindow.shared.show() }
            case .connected:
                Button("Open in Finder") { drive.openInFinder() }
                Button("Sync Now") { drive.syncNow() }.disabled(!drive.canSyncNow)
                Button("Disconnect") { Task { await drive.disconnect() } }
            case .connecting, .disconnecting:
                EmptyView()
            }
            Divider()
            if drive.copySettings.enabled || drive.copyStatus != nil { Button("Show Copied Files") { drive.openCopies() } }
            Button("Settings…") { SettingsWindow.shared.show() }.keyboardShortcut(",")
            Button("Quit") { NSApp.terminate(nil) }.keyboardShortcut("q")
        }
    }
}

@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate {
    func applicationDidFinishLaunching(_ notification: Notification) {
        NotificationCenter.default.addObserver(
            forName: NSMenu.didBeginTrackingNotification, object: nil, queue: .main
        ) { _ in
            Task { @MainActor in Drive.shared.countFiles() }
        }
        Task {
            await Drive.shared.cleanUpAfterCrash()
            if Login.exists {
                Drive.shared.connect(openFinder: false)
            } else {
                LoginWindow.shared.show()
            }
        }
    }

    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        Task {
            await Drive.shared.disconnect()
            sender.reply(toApplicationShouldTerminate: true)
        }
        return .terminateLater
    }
}
