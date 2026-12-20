import Foundation
import AppKit

enum SidebarItem: String, CaseIterable, Identifiable {
    case workbuddy = "WorkBuddy"
    case codebuddy = "WorkBuddy AI"
    case qwenwork = "QwenWork"
    case routing = "模型路由"
    case setup = "客户端接入"
    case logs = "请求日志"

    var id: String { rawValue }
    var icon: String {
        switch self {
        case .workbuddy: return "briefcase.fill"
        case .codebuddy: return "chevron.left.forwardslash.chevron.right"
        case .qwenwork: return "sparkles"
        case .routing: return "arrow.triangle.branch"
        case .setup: return "slider.horizontal.3"
        case .logs: return "list.bullet.rectangle"
        }
    }
}

enum AppPaths {
    /// Runtime data lives next to the .app bundle, so the app and its data can be
    /// moved together. Nothing here references the source tree.
    /// Override with BUDDY_GATEWAY_DATA_DIR when a fixed location is preferred.
    static let dataDir: String = resolveDataDir()

    private static func resolveDataDir() -> String {
        let env = ProcessInfo.processInfo.environment["BUDDY_GATEWAY_DATA_DIR"]?
            .trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        if !env.isEmpty { return env }

        let bundleParent = Bundle.main.bundleURL.deletingLastPathComponent()
        if FileManager.default.isWritableFile(atPath: bundleParent.path) {
            return bundleParent.appendingPathComponent("BuddyGatewayData").path
        }

        let base = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask).first
            ?? URL(fileURLWithPath: NSHomeDirectory()).appendingPathComponent("Library/Application Support")
        return base.appendingPathComponent("BuddyGateway").path
    }
}

final class CoreProcessManager {
    private var process: Process?
    private let dataDir: String
    private let socketPath: String
    private var shuttingDown = false

    init(dataDir: String, socketPath: String) {
        self.dataDir = dataDir
        self.socketPath = socketPath
    }

    func findCoreBinary() -> String? {
        // The Go core is shipped inside the app bundle. Never fall back to the
        // source tree, so moving or deleting the source cannot affect the app.
        guard let resPath = Bundle.main.resourcePath else { return nil }
        let candidate = (resPath as NSString).appendingPathComponent("buddy-core")
        return FileManager.default.isExecutableFile(atPath: candidate) ? candidate : nil
    }

    func startIfNeeded() {
        if let p = process, p.isRunning { return }
        guard let bin = findCoreBinary() else {
            NSLog("BuddyGateway: buddy-core binary not found")
            return
        }
        try? FileManager.default.createDirectory(atPath: dataDir, withIntermediateDirectories: true)

        let p = Process()
        p.executableURL = URL(fileURLWithPath: bin)
        p.arguments = ["--data-dir", dataDir, "--socket", socketPath]
        p.standardOutput = FileHandle.nullDevice
        p.standardError = FileHandle.nullDevice
        p.terminationHandler = { [weak self] _ in
            guard let self = self, !self.shuttingDown else { return }
            DispatchQueue.main.asyncAfter(deadline: .now() + 1.5) {
                if !self.shuttingDown { self.startIfNeeded() }
            }
        }
        do {
            try p.run()
            self.process = p
        } catch {
            NSLog("BuddyGateway: failed to launch buddy-core: \(error)")
        }
    }

    func stop() {
        shuttingDown = true
        if let p = process, p.isRunning {
            p.terminate()
            let deadline = Date().addingTimeInterval(2.0)
            while p.isRunning && Date() < deadline {
                Thread.sleep(forTimeInterval: 0.05)
            }
            if p.isRunning {
                kill(p.processIdentifier, SIGKILL)
            }
        }
        process = nil
    }
}

enum LaunchAtLoginManager {
    // To honor the constraint "no files outside the working directory", this
    // preference is stored locally inside BuddyGatewayData. It does NOT create
    // a LaunchAgent plist under ~/Library/LaunchAgents.
    private static var prefURL: URL {
        URL(fileURLWithPath: AppPaths.dataDir).appendingPathComponent("launch-at-login.json")
    }

    static var isEnabled: Bool {
        guard let data = try? Data(contentsOf: prefURL),
              let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else {
            return false
        }
        return obj["enabled"] as? Bool ?? false
    }

    static func setEnabled(_ enabled: Bool) {
        let obj: [String: Any] = [
            "enabled": enabled,
            "note": "启动偏好保存在工作目录内；系统级开机自启需用户自行配置，本工具不写 ~/Library/LaunchAgents"
        ]
        if let data = try? JSONSerialization.data(withJSONObject: obj, options: .prettyPrinted) {
            try? FileManager.default.createDirectory(at: prefURL.deletingLastPathComponent(), withIntermediateDirectories: true)
            try? data.write(to: prefURL, options: .atomic)
        }
    }
}

@MainActor
final class AppState: ObservableObject {
    static let shared = AppState()

    @Published var selectedTab: SidebarItem = .workbuddy
    @Published var status: GatewayStatus?
    @Published var accounts: [AccountInfo] = []
    @Published var channelModels: ChannelModelsResponse?
    @Published var logs: [LogEntry] = []
    @Published var isProbing: Bool = false
    @Published var probeProgress: String = ""
    @Published var coreConnected: Bool = false
    @Published var bannerMessage: String?
    @Published var isBannerError: Bool = false
    @Published var launchAtLogin: Bool = LaunchAtLoginManager.isEnabled

    // OAuth modal state
    @Published var oauthInProgress: Bool = false
    @Published var oauthSessionId: String?
    @Published var oauthAuthURL: String?
    @Published var oauthStatusText: String = ""
    @Published var oauthProduct: String = "workbuddy"
    @Published var oauthSite: String = "domestic"

    // Per-model test result cache: "\(accountId):\(modelId)" -> result
    @Published var testResults: [String: AccountTestResponse] = [:]
    @Published var testingKeys: Set<String> = []
    @Published var syncingAccountIds: Set<String> = []

    let dataDir: String
    let socketPath: String
    let ipc: UnixSocketClient
    let coreManager: CoreProcessManager

    private var pollTimer: Timer?
    private var oauthPollTask: Task<Void, Never>?
    private var catalogRefreshAt: Date = .distantPast

    private init() {
        // All runtime files (config, accounts, Unix socket) live beside the app
        // bundle inside BuddyGatewayData; the source tree is never referenced.
        let appSupport = AppPaths.dataDir
        self.dataDir = appSupport
        self.socketPath = (appSupport as NSString).appendingPathComponent("admin.sock")
        self.ipc = UnixSocketClient(socketPath: socketPath)
        self.coreManager = CoreProcessManager(dataDir: appSupport, socketPath: socketPath)
    }

    func boot() {
        coreManager.startIfNeeded()
        Task {
            // Brief retry loop while buddy-core opens the Unix socket.
            for _ in 0..<20 {
                await refreshAll()
                if coreConnected { break }
                try? await Task.sleep(nanoseconds: 250_000_000)
            }
        }
        pollTimer?.invalidate()
        pollTimer = Timer.scheduledTimer(withTimeInterval: 3.0, repeats: true) { [weak self] _ in
            Task { @MainActor in
                await self?.refreshLight()
            }
        }
    }

    func shutdown() {
        pollTimer?.invalidate()
        oauthPollTask?.cancel()
        coreManager.stop()
    }

    var workbuddyAccounts: [AccountInfo] {
        accounts.filter { $0.product == "workbuddy" }
    }

    var codebuddyAccounts: [AccountInfo] {
        accounts.filter { $0.product == "codebuddy" }
    }

    var qwenworkAccounts: [AccountInfo] {
        accounts.filter { $0.product == "qwenwork" }
    }

    static func productLabel(_ product: String) -> String {
        switch product {
        case "workbuddy": return "WorkBuddy"
        case "codebuddy": return "WorkBuddy AI"
        case "qwenwork": return "QwenWork"
        default: return product
        }
    }

    func refreshAll() async {
        // Fetch each endpoint independently so one failure cannot hide logged-in accounts.
        async let st: GatewayStatus? = try? ipc.request(path: "/admin/status")
        async let ac: AccountsResponse? = try? ipc.request(path: "/admin/accounts")
        async let cm: ChannelModelsResponse? = try? ipc.request(path: "/admin/models/channels")
        async let lg: LogsResponse? = try? ipc.request(path: "/admin/logs")
        let (s, a, c, l) = await (st, ac, cm, lg)

        if let s = s { self.status = s }
        if let a = a { self.accounts = a.accounts }
        if let c = c { self.channelModels = c }
        if let l = l { self.logs = l.logs }
        self.coreConnected = (s != nil || a != nil)
    }

    func refreshLight() async {
        do {
            async let st: GatewayStatus = ipc.request(path: "/admin/status")
            async let lg: LogsResponse = ipc.request(path: "/admin/logs")
            let (s, l) = try await (st, lg)
            self.status = s
            self.logs = l.logs
            self.coreConnected = true
        } catch {
            self.coreConnected = false
        }

        // The core re-fetches the catalog/credits in the background (new models
        // can appear at any time), so the UI must not stay pinned to the snapshot
        // taken when the app launched. Refresh the account + model data when it
        // is missing, then at most every 10s to avoid needless re-renders. This
        // also self-heals any endpoint that failed during the startup race.
        let needsHeal = accounts.isEmpty || channelModels == nil
        if needsHeal || Date().timeIntervalSince(catalogRefreshAt) >= 10 {
            catalogRefreshAt = Date()
            if let a: AccountsResponse = try? await ipc.request(path: "/admin/accounts") {
                self.accounts = a.accounts
            }
            if let c: ChannelModelsResponse = try? await ipc.request(path: "/admin/models/channels") {
                self.channelModels = c
            }
        }
    }

    func toggleProxy() async {
        guard let st = status else { return }
        let path = st.running ? "/admin/proxy/stop" : "/admin/proxy/start"
        let _: SimpleOKResponse? = try? await ipc.request(method: "POST", path: path)
        await refreshAll()
    }

    func startOAuth(product: String, site: String, label: String) async {
        oauthPollTask?.cancel()
        oauthInProgress = true
        oauthProduct = product
        oauthSite = site
        oauthStatusText = "正在向官方请求授权链接..."
        oauthAuthURL = nil
        oauthSessionId = nil

        let payload: [String: String] = ["product": product, "site": site, "label": label]
        guard let body = try? JSONSerialization.data(withJSONObject: payload) else { return }

        do {
            let resp: OAuthStartResponse = try await ipc.request(method: "POST", path: "/admin/oauth/start", body: body)
            guard resp.ok, let sid = resp.sessionId, let urlStr = resp.authUrl, let url = URL(string: urlStr) else {
                oauthStatusText = "发起登录失败：\(resp.error ?? "未知错误")"
                oauthInProgress = false
                return
            }
            oauthSessionId = sid
            oauthAuthURL = urlStr
            oauthStatusText = "已打开浏览器，请扫码完成授权..."
            NSWorkspace.shared.open(url)
            beginOAuthPolling(sessionId: sid)
        } catch {
            oauthStatusText = "发起登录失败：\(error.localizedDescription)"
            oauthInProgress = false
        }
    }

    private func beginOAuthPolling(sessionId: String) {
        oauthPollTask = Task { [weak self] in
            while !Task.isCancelled {
                try? await Task.sleep(nanoseconds: 2_000_000_000)
                guard let self = self, !Task.isCancelled else { return }
                do {
                    let poll: OAuthPollResponse = try await self.ipc.request(path: "/admin/oauth/poll?sessionId=\(sessionId)")
                    if poll.status == "success" {
                        self.oauthStatusText = "登录成功！已同步账号与模型目录"
                        self.oauthInProgress = false
                        self.oauthSessionId = nil
                        self.oauthAuthURL = nil
                        await self.refreshAll()
                        self.flashBanner("账号登录成功并已加载模型目录", isError: false)
                        return
                    } else if poll.status == "expired" || poll.status == "error" {
                        self.oauthStatusText = poll.message ?? "授权已过期，请重试"
                        self.oauthInProgress = false
                        return
                    } else {
                        self.oauthStatusText = "等待浏览器完成扫码登录..."
                    }
                } catch {
                    self.oauthStatusText = "轮询中... (\(error.localizedDescription))"
                }
            }
        }
    }

    func cancelOAuth() {
        oauthPollTask?.cancel()
        oauthInProgress = false
        oauthSessionId = nil
        oauthAuthURL = nil
        oauthStatusText = ""
    }

    func syncAccount(_ id: String) async {
        syncingAccountIds.insert(id)
        defer { syncingAccountIds.remove(id) }
        do {
            let _: SimpleOKResponse = try await ipc.request(method: "POST", path: "/admin/accounts/\(id)/sync")
            await refreshAll()
            flashBanner("已刷新 Token、积分与模型目录", isError: false)
        } catch {
            flashBanner("刷新失败：\(error.localizedDescription)", isError: true)
        }
    }

    func toggleAccount(_ id: String, enabled: Bool) async {
        let body = try? JSONSerialization.data(withJSONObject: ["enabled": enabled])
        let _: SimpleOKResponse? = try? await ipc.request(method: "POST", path: "/admin/accounts/\(id)/toggle", body: body)
        await refreshAll()
    }

    func deleteAccount(_ id: String) async {
        let _: SimpleOKResponse? = try? await ipc.request(method: "DELETE", path: "/admin/accounts/\(id)")
        await refreshAll()
        flashBanner("已移除账号", isError: false)
    }

    func testModel(accountId: String, modelId: String) async {
        let key = "\(accountId):\(modelId)"
        testingKeys.insert(key)
        defer { testingKeys.remove(key) }
        let body = try? JSONSerialization.data(withJSONObject: ["model": modelId])
        do {
            let res: AccountTestResponse = try await ipc.request(method: "POST", path: "/admin/accounts/\(accountId)/test", body: body, timeoutSec: 50)
            testResults[key] = res
            if !res.ok {
                let errLower = (res.error ?? "").lowercased()
                if errLower.contains("401") || errLower.contains("revoked") || errLower.contains("invalid_token") {
                    await refreshAll()
                }
            }
        } catch {
            testResults[key] = AccountTestResponse(ok: false, latencyMs: nil, firstTokenMs: nil, reply: nil, error: error.localizedDescription)
        }
    }

    // Manual "probe all usable models" for one channel (static filtering is automatic; this is the active check).
    func probeChannel(_ product: String, onlyModel: String? = nil) async {
        isProbing = true
        probeProgress = onlyModel == nil ? "正在探测 \(Self.productLabel(product)) 全部候选模型..." : "正在探测 \(onlyModel ?? "")..."
        defer {
            isProbing = false
            probeProgress = ""
        }
        var dict: [String: Any] = ["product": product]
        if let m = onlyModel { dict["model"] = m }
        let body = try? JSONSerialization.data(withJSONObject: dict)
        do {
            let res: ProbeResponse = try await ipc.request(method: "POST", path: "/admin/models/probe", body: body, timeoutSec: 600)
            if !res.ok {
                flashBanner(res.error ?? "探测失败", isError: true)
            } else {
                let okN = res.outcomes?.filter { $0.status == "ok" }.count ?? 0
                flashBanner("探测完成：\(okN) 个可用 / 共 \(res.outcomes?.count ?? 0) 个", isError: false)
            }
            await refreshAll()
        } catch {
            flashBanner("探测失败：\(error.localizedDescription)", isError: true)
        }
    }

    func clearProbeResults() async {
        let _: SimpleOKResponse? = try? await ipc.request(method: "DELETE", path: "/admin/models/probe")
        await refreshAll()
        flashBanner("已清除探测结果", isError: false)
    }

    func updateConfig(port: Int? = nil, desensitize: Bool? = nil, requireApiKey: Bool? = nil,
                      rotateWorkBuddyKey: Bool = false, rotateWorkBuddyAIKey: Bool = false,
                      rotateQwenworkKey: Bool = false) async {
        var dict: [String: Any] = [:]
        if let p = port { dict["port"] = p }
        if let d = desensitize { dict["desensitize"] = d }
        if let r = requireApiKey { dict["requireApiKey"] = r }
        if rotateWorkBuddyKey { dict["rotateWorkBuddyKey"] = true }
        if rotateWorkBuddyAIKey { dict["rotateWorkBuddyAiKey"] = true }
        if rotateQwenworkKey { dict["rotateQwenworkKey"] = true }
        guard let body = try? JSONSerialization.data(withJSONObject: dict) else { return }
        do {
            let _: SimpleOKResponse = try await ipc.request(method: "PUT", path: "/admin/config", body: body)
            await refreshAll()
            flashBanner("配置已保存", isError: false)
        } catch {
            flashBanner("保存失败：\(error.localizedDescription)", isError: true)
        }
    }

    func clearLogs() async {
        let _: SimpleOKResponse? = try? await ipc.request(method: "DELETE", path: "/admin/logs")
        await refreshLight()
    }

    func setLaunchAtLogin(_ enabled: Bool) {
        LaunchAtLoginManager.setEnabled(enabled)
        launchAtLogin = LaunchAtLoginManager.isEnabled
    }

    func flashBanner(_ msg: String, isError: Bool) {
        bannerMessage = msg
        isBannerError = isError
        Task {
            try? await Task.sleep(nanoseconds: 3_000_000_000)
            if self.bannerMessage == msg {
                self.bannerMessage = nil
            }
        }
    }
}
