import SwiftUI
import AppKit

final class AppDelegate: NSObject, NSApplicationDelegate, NSWindowDelegate {
    static weak var shared: AppDelegate?
    private var mainWindow: NSWindow?

    func applicationDidFinishLaunching(_ notification: Notification) {
        AppDelegate.shared = self
        if let icnsPath = Bundle.main.path(forResource: "AppIcon", ofType: "icns"),
           let appIcon = NSImage(contentsOfFile: icnsPath) {
            NSApp.applicationIconImage = appIcon
        }
        let isBackground = CommandLine.arguments.contains("--background")
        Task { @MainActor in
            AppState.shared.boot()
        }
        if isBackground {
            NSApp.setActivationPolicy(.accessory)
        } else {
            showMainWindow()
        }
    }

    @MainActor
    func showMainWindow() {
        NSApp.setActivationPolicy(.regular)
        if mainWindow == nil {
            let root = MainWindowView().environmentObject(AppState.shared)
            let hosting = NSHostingController(rootView: root)
            let win = NSWindow(contentViewController: hosting)
            win.title = "BuddyGateway"
            win.styleMask = [.titled, .closable, .miniaturizable, .resizable]
            win.setContentSize(NSSize(width: 1060, height: 700))
            win.minSize = NSSize(width: 920, height: 600)
            win.center()
            win.isReleasedWhenClosed = false
            win.delegate = self
            self.mainWindow = win
        }
        mainWindow?.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
        AppState.shared.setWindowVisible(true)
    }

    func windowDidBecomeKey(_ notification: Notification) {
        if (notification.object as? NSWindow) === mainWindow {
            Task { @MainActor in
                AppState.shared.setWindowVisible(true)
            }
        }
    }

    func windowDidDeminiaturize(_ notification: Notification) {
        if (notification.object as? NSWindow) === mainWindow {
            Task { @MainActor in
                AppState.shared.setWindowVisible(true)
            }
        }
    }

    func windowDidMiniaturize(_ notification: Notification) {
        if (notification.object as? NSWindow) === mainWindow {
            Task { @MainActor in
                AppState.shared.setWindowVisible(false)
            }
        }
    }

    func windowWillClose(_ notification: Notification) {
        if (notification.object as? NSWindow) === mainWindow {
            // Keep running quietly in the menu bar.
            NSApp.setActivationPolicy(.accessory)
            Task { @MainActor in
                AppState.shared.setWindowVisible(false)
            }
        }
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool {
        return false
    }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        Task { @MainActor in
            showMainWindow()
        }
        return true
    }

    func applicationWillTerminate(_ notification: Notification) {
        MainActor.assumeIsolated {
            AppState.shared.shutdown()
        }
    }
}

@main
struct BuddyGatewayApp: App {
    @NSApplicationDelegateAdaptor(AppDelegate.self) var appDelegate
    @StateObject private var state = AppState.shared

    private var isGatewayHealthy: Bool {
        guard state.coreConnected, state.status?.running == true,
              (state.status?.lastError ?? "").isEmpty else { return false }
        // A revoked login makes every request fail even though the core itself is
        // running, so surface it in the menu bar instead of showing green.
        return !state.accounts.contains { acc in
            acc.enabled && acc.needsRelogin
        }
    }

    var body: some Scene {
        MenuBarExtra {
            MenuBarContentView(openMain: {
                Task { @MainActor in
                    AppDelegate.shared?.showMainWindow()
                }
            })
            .environmentObject(state)
        } label: {
            Image(nsImage: MenuBarIconProvider.image(healthy: isGatewayHealthy))
                .renderingMode(.original)
        }
        .menuBarExtraStyle(.window)
    }
}

private enum MenuBarIconProvider {
    static let normalImage: NSImage = loadMenuBarIcon(named: "MenuBarNormal", fallbackHealthy: true)
    static let errorImage: NSImage = loadMenuBarIcon(named: "MenuBarError", fallbackHealthy: false)

    static func image(healthy: Bool) -> NSImage {
        healthy ? normalImage : errorImage
    }

    private static func loadMenuBarIcon(named baseName: String, fallbackHealthy: Bool) -> NSImage {
        let image = NSImage(size: NSSize(width: 18, height: 18))
        image.isTemplate = false

        let candidates: [String] = [
            Bundle.main.resourcePath.map { ($0 as NSString).appendingPathComponent("\(baseName)@2x.png") },
            Bundle.main.resourcePath.map { ($0 as NSString).appendingPathComponent("\(baseName).png") },
        ].compactMap { $0 }

        var loaded = false
        for path in candidates {
            if let data = try? Data(contentsOf: URL(fileURLWithPath: path)),
               let rep = NSBitmapImageRep(data: data) {
                rep.size = NSSize(width: 18, height: 18)
                image.addRepresentation(rep)
                loaded = true
            }
        }
        if !loaded {
            image.lockFocus()
            let rect = NSRect(x: 2, y: 2, width: 14, height: 14)
            let path = NSBezierPath(roundedRect: rect, xRadius: 4, yRadius: 4)
            (fallbackHealthy ? NSColor.systemGreen : NSColor.systemRed).setFill()
            path.fill()
            image.unlockFocus()
        }
        return image
    }
}

struct MenuBarContentView: View {
    @EnvironmentObject var state: AppState
    let openMain: () -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack {
                Circle()
                    .fill((state.status?.running == true) ? Color.green : Color.orange)
                    .frame(width: 9, height: 9)
                Text((state.status?.running == true) ? "代理运行中" : "代理已停止")
                    .font(.headline)
                Spacer()
                if let mem = state.status?.memoryMB {
                    Text(String(format: "%.0f MB", mem))
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .monospacedDigit()
                }
            }

            if let addr = state.status?.address, !addr.isEmpty {
                Text("http://\(addr)")
                    .font(.system(.caption, design: .monospaced))
                    .foregroundStyle(.secondary)
            }

            Divider()

            VStack(alignment: .leading, spacing: 6) {
                HStack {
                    Image(systemName: "briefcase.fill")
                        .foregroundStyle(.blue)
                        .frame(width: 16)
                    Text("WorkBuddy")
                    Spacer()
                    Text("\(state.status?.workbuddyAccounts ?? 0) 账号 · \(state.status?.workbuddyModels ?? 0) 模型")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
                HStack {
                    Image(systemName: "chevron.left.forwardslash.chevron.right")
                        .foregroundStyle(.purple)
                        .frame(width: 16)
                    Text("WorkBuddy AI")
                    Spacer()
                    Text("\(state.status?.codebuddyAccounts ?? 0) 账号 · \(state.status?.codebuddyModels ?? 0) 模型")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
                HStack {
                    Image(systemName: "sparkles")
                        .foregroundStyle(.mint)
                        .frame(width: 16)
                    Text("QwenWork")
                    Spacer()
                    Text("\(state.status?.qwenworkAccounts ?? 0) 账号 · \(state.status?.qwenworkModels ?? 0) 模型")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
            }
            .font(.subheadline)

            Divider()

            HStack(spacing: 8) {
                Button("打开主窗口") {
                    openMain()
                }
                .buttonStyle(.borderedProminent)
                .controlSize(.small)

                Button((state.status?.running == true) ? "停止" : "启动") {
                    Task { await state.toggleProxy() }
                }
                .buttonStyle(.bordered)
                .controlSize(.small)

                Spacer()

                Button("退出") {
                    NSApp.terminate(nil)
                }
                .buttonStyle(.plain)
                .foregroundStyle(.secondary)
                .font(.caption)
            }
        }
        .padding(14)
        .frame(width: 280)
    }
}
