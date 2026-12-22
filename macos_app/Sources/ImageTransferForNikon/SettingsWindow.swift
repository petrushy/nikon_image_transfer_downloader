import AppKit
import SwiftUI

@MainActor
final class SettingsWindow {
    static let shared = SettingsWindow()

    private lazy var window: NSWindow = {
        let window = NSWindow(contentViewController: NSHostingController(rootView: SettingsView()))
        window.title = "Settings"
        window.styleMask = [.titled, .closable]
        window.isReleasedWhenClosed = false
        window.center()
        return window
    }()

    func show() {
        NSApp.activate(ignoringOtherApps: true)
        window.makeKeyAndOrderFront(nil)
    }
}

struct SettingsView: View {
    @ObservedObject private var drive = Drive.shared

    var body: some View {
        Form {
            Section {
                Toggle("Copy new photos automatically", isOn: $drive.copySettings.enabled)
            } footer: {
                Text(status).foregroundStyle(.secondary)
            }
            Section {
                LabeledContent("Copy to") {
                    Text((drive.copySettings.folder as NSString).abbreviatingWithTildeInPath)
                        .lineLimit(1).truncationMode(.middle).help(drive.copySettings.folder)
                    Button("Choose…", action: chooseFolder)
                }
                Picker("Files", selection: $drive.copySettings.types) {
                    Text("All").tag("all")
                    Text("RAW only").tag("raw")
                    Text("JPEG only").tag("jpeg")
                }
                Picker("Check every", selection: $drive.copySettings.minutes) {
                    ForEach([1, 5, 15, 30, 60], id: \.self) { Text($0 == 1 ? "minute" : "\($0) minutes").tag($0) }
                }
            } footer: {
                Text("Photos are sorted into folders by date. Files that are already there are never "
                    + "replaced. A photo you delete or move is copied again while it is in the cloud.")
                    .foregroundStyle(.secondary)
            }
        }
        .formStyle(.grouped)
        .frame(width: 460)
        .fixedSize()
    }

    private var status: String {
        if !drive.copySettings.enabled { return drive.copyStatus?.label ?? "Off" }
        if drive.state != .connected { return "Copies only while connected. \(drive.state.label)." }
        return drive.copyStatus?.label ?? "Starting…"
    }

    private func chooseFolder() {
        let panel = NSOpenPanel()
        panel.canChooseFiles = false
        panel.canChooseDirectories = true
        panel.canCreateDirectories = true
        panel.prompt = "Choose"
        panel.directoryURL = URL(fileURLWithPath: drive.copySettings.folder)
        if panel.runModal() == .OK, let url = panel.url { drive.copySettings.folder = url.path }
    }
}
