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
            win.setContentSize(NSSize(width: 1120, height: 740))
            win.minSize = NSSize(width: 940, height: 620)
            win.titlebarAppearsTransparent = false
            win.backgroundColor = NSColor.windowBackgroundColor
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

    private var needsAttentionAccounts: [AccountInfo] {
        state.accounts.filter { $0.enabled && ($0.needsRelogin || $0.isExhausted) }
    }

    /// Version/build summary shown in the menu-bar popover and About context.
    private var aboutLine: String {
        let info = Bundle.main.infoDictionary ?? [:]
        let version = info["CFBundleShortVersionString"] as? String ?? "开发版"
        let build = info["CFBundleVersion"] as? String ?? "-"
        let revision = (info["SourceRevision"] as? String) ?? ""
        let date = info["BuildTime"] as? String ?? ""
        var parts = ["BuddyGateway v\(version) · build \(build)"]
        if !revision.isEmpty { parts.append(revision) }
        if !date.isEmpty { parts.append(date) }
        return parts.joined(separator: "\n")
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack {
                BGRunPill(
                    running: state.status?.running == true,
                    coreConnected: state.coreConnected
                )
                Spacer()
                if let mem = state.status?.memoryMB {
                    Text(String(format: "%.0f MB", mem))
                        .font(.system(size: 11, design: .monospaced))
                        .foregroundStyle(BGTheme.textTertiary)
                }
            }

            if let addr = state.status?.address, !addr.isEmpty {
                HStack {
                    Text("http://\(addr)")
                        .font(.system(size: 11, design: .monospaced))
                        .foregroundStyle(BGTheme.textSecondary)
                    Spacer()
                    BGCopyButton(text: "http://\(addr)")
                }
            }

            if !needsAttentionAccounts.isEmpty {
                HStack(spacing: 8) {
                    Image(systemName: "exclamationmark.triangle.fill")
                        .font(.system(size: 12))
                        .foregroundStyle(BGTheme.danger)
                    Text("\(needsAttentionAccounts.count) 个账号需重登或已耗尽")
                        .font(.system(size: 11, weight: .medium))
                        .foregroundStyle(BGTheme.danger)
                    Spacer()
                    Button("去处理") {
                        state.selectTab(.overview)
                        openMain()
                    }
                    .buttonStyle(BGButtonStyle(variant: .danger, size: .xs))
                }
                .padding(8)
                .background(BGTheme.danger.opacity(0.10), in: RoundedRectangle(cornerRadius: 8, style: .continuous))
            }

            VStack(spacing: 7) {
                channelRow(
                    product: "workbuddy",
                    title: "WorkBuddy",
                    accounts: state.status?.workbuddyAccounts ?? 0,
                    models: state.status?.workbuddyModels ?? 0
                )
                channelRow(
                    product: "codebuddy",
                    title: "WorkBuddy AI",
                    accounts: state.status?.codebuddyAccounts ?? 0,
                    models: state.status?.codebuddyModels ?? 0
                )
                channelRow(
                    product: "qwenwork",
                    title: "QwenWork",
                    accounts: state.status?.qwenworkAccounts ?? 0,
                    models: state.status?.qwenworkModels ?? 0
                )
                channelRow(
                    product: "qwenwork-intl",
                    title: "QwenWork 国际",
                    accounts: state.status?.qwenworkIntlAccounts ?? 0,
                    models: state.status?.qwenworkIntlModels ?? 0
                )
            }
            .padding(10)
            .background(BGTheme.surfaceSunken, in: RoundedRectangle(cornerRadius: 9, style: .continuous))

            HStack(spacing: 8) {
                Button("打开主窗口") {
                    openMain()
                }
                .buttonStyle(BGButtonStyle(variant: .primary, size: .sm))

                Button((state.status?.running == true) ? "停止" : "启动") {
                    Task { await state.toggleProxy() }
                }
                .buttonStyle(BGButtonStyle(variant: .outline, size: .sm))

                Spacer()

                Button("退出") {
                    NSApp.terminate(nil)
                }
                .buttonStyle(BGButtonStyle(variant: .ghost, size: .sm))
            }

            Text(aboutLine)
                .font(.system(size: 10, design: .monospaced))
                .foregroundStyle(BGTheme.textTertiary)
                .lineLimit(2)
                .fixedSize(horizontal: false, vertical: true)
        }
        .padding(14)
        .frame(width: 296)
        .background(BGTheme.surface)
        .onAppear {
            Task {
                await state.fetchStatus(force: false)
                await state.fetchAccounts(force: false)
            }
        }
    }

    @ViewBuilder
    private func channelRow(product: String, title: String, accounts: Int, models: Int) -> some View {
        HStack(spacing: 8) {
            Image(systemName: BGTheme.channelIcon(product))
                .font(.system(size: 11, weight: .semibold))
                .foregroundStyle(BGTheme.channelColor(product))
                .frame(width: 16)
            Text(title)
                .font(.system(size: 12, weight: .medium))
                .foregroundStyle(BGTheme.textPrimary)
            Spacer()
            Text("\(accounts) 账号 · \(models) 模型")
                .font(.system(size: 11, design: .monospaced))
                .foregroundStyle(BGTheme.textSecondary)
        }
    }
}
