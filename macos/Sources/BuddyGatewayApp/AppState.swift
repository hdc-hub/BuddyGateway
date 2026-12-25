import Foundation
import AppKit

enum SidebarItem: String, CaseIterable, Identifiable {
    case overview = "概览"
    case workbuddy = "WorkBuddy"
    case codebuddy = "WorkBuddy AI"
    case qwenwork = "QwenWork"
    case routing = "模型路由"
    case setup = "客户端接入"
    case logs = "请求日志"

    var id: String { rawValue }
    var icon: String {
        switch self {
        case .overview: return "square.grid.2x2"
        case .workbuddy: return "briefcase.fill"
        case .codebuddy: return "chevron.left.forwardslash.chevron.right"
        case .qwenwork: return "sparkles"
        case .routing: return "arrow.triangle.branch"
        case .setup: return "slider.horizontal.3"
        case .logs: return "list.bullet.rectangle"
        }
    }
}

enum ThemePreference: String, CaseIterable, Identifiable, Codable {
    case system = "跟随系统"
    case light = "浅色"
    case dark = "深色"

    var id: String { rawValue }

    var nsAppearance: NSAppearance? {
        switch self {
        case .system: return nil
        case .light: return NSAppearance(named: .aqua)
        case .dark: return NSAppearance(named: .darkAqua)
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

struct UIPrefs: Codable {
    var theme: ThemePreference
    var sidebarCollapsed: Bool
}

enum UIPrefsManager {
    private static var prefURL: URL {
        URL(fileURLWithPath: AppPaths.dataDir).appendingPathComponent("ui-prefs.json")
    }

    static func load() -> UIPrefs {
        guard let data = try? Data(contentsOf: prefURL),
              let prefs = try? JSONDecoder().decode(UIPrefs.self, from: data) else {
            return UIPrefs(theme: .system, sidebarCollapsed: false)
        }
        return prefs
    }

    static func save(_ prefs: UIPrefs) {
        if let data = try? JSONEncoder().encode(prefs) {
            try? FileManager.default.createDirectory(at: prefURL.deletingLastPathComponent(), withIntermediateDirectories: true)
            try? data.write(to: prefURL, options: .atomic)
        }
    }
}

@MainActor
final class AppState: ObservableObject {
    static let shared = AppState()

    @Published var selectedTab: SidebarItem = .overview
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

    // UI & caching state
    @Published var theme: ThemePreference
    @Published var sidebarCollapsed: Bool
    @Published var globalSearchQuery: String = ""
    @Published var isWindowVisible: Bool = false
    @Published var isRefreshing: Bool = false
    @Published var isInitialLoading: Bool = true
    @Published var isSlowLoading: Bool = false
    @Published var pendingReloginProduct: String?
    @Published var pendingReloginLabel: String?

    // OAuth modal state
    @Published var oauthInProgress: Bool = false
    @Published var oauthSessionId: String?
    @Published var oauthAuthURL: String?
    @Published var oauthStatusText: String = ""
    @Published var oauthProduct: String = "workbuddy"
    @Published var oauthSite: String = "domestic"

    // Per-model test result cache (bounded): "\(accountId):\(modelId)" -> result
    @Published var testResults: [String: AccountTestResponse] = [:]
    @Published var testingKeys: Set<String> = []
    @Published var syncingAccountIds: Set<String> = []

    let dataDir: String
    let socketPath: String
    let ipc: UnixSocketClient
    let coreManager: CoreProcessManager

    private var pollLoopTask: Task<Void, Never>?
    private var slowLoadTask: Task<Void, Never>?
    private var oauthPollTask: Task<Void, Never>?

    // Resource SWR + dedupe + sequence guard state
    private var inFlightTasks: [String: Task<Void, Never>] = [:]
    private var resourceSeq: [String: UInt64] = [:]
    private var lastSuccessAt: [String: Date] = [:]
    private var testResultOrder: [String] = []
    private let maxTestResults = 60

    private enum ResourceKey {
        static let status = "status"
        static let accounts = "accounts"
        static let channelModels = "channelModels"
        static let logs = "logs"
    }

    private func freshInterval(for key: String) -> TimeInterval {
        switch key {
        case ResourceKey.status: return 4
        case ResourceKey.logs: return 3
        case ResourceKey.accounts: return 15
        case ResourceKey.channelModels: return 15
        default: return 10
        }
    }

    private init() {
        let appSupport = AppPaths.dataDir
        self.dataDir = appSupport
        self.socketPath = (appSupport as NSString).appendingPathComponent("admin.sock")
        self.ipc = UnixSocketClient(socketPath: socketPath)
        self.coreManager = CoreProcessManager(dataDir: appSupport, socketPath: socketPath)
        let prefs = UIPrefsManager.load()
        self.theme = prefs.theme
        self.sidebarCollapsed = prefs.sidebarCollapsed
    }

    func boot() {
        coreManager.startIfNeeded()
        applyTheme()
        startSlowLoadTimer()
        Task {
            // Brief retry loop while buddy-core opens the Unix socket.
            for _ in 0..<20 {
                await refreshAll()
                if coreConnected { break }
                try? await Task.sleep(nanoseconds: 250_000_000)
            }
        }
        restartPollLoop()
    }

    func shutdown() {
        pollLoopTask?.cancel()
        slowLoadTask?.cancel()
        oauthPollTask?.cancel()
        for t in inFlightTasks.values { t.cancel() }
        inFlightTasks.removeAll()
        coreManager.stop()
    }

    func applyTheme() {
        NSApp.appearance = theme.nsAppearance
    }

    func setTheme(_ newTheme: ThemePreference) {
        guard theme != newTheme else { return }
        theme = newTheme
        UIPrefsManager.save(UIPrefs(theme: theme, sidebarCollapsed: sidebarCollapsed))
        applyTheme()
    }

    func toggleSidebar() {
        sidebarCollapsed.toggle()
        UIPrefsManager.save(UIPrefs(theme: theme, sidebarCollapsed: sidebarCollapsed))
    }

    func setWindowVisible(_ visible: Bool) {
        guard isWindowVisible != visible else { return }
        isWindowVisible = visible
        restartPollLoop()
        if visible {
            Task { await revalidateForCurrentTab(force: false) }
        }
    }

    func selectTab(_ tab: SidebarItem) {
        if selectedTab != tab {
            selectedTab = tab
        }
        onTabChanged(tab)
    }

    func onTabChanged(_ tab: SidebarItem) {
        Task {
            if tab == .logs {
                await fetchLogs(force: true)
            } else {
                await revalidateForCurrentTab(force: false)
            }
        }
    }

    func requestRelogin(product: String, label: String) {
        pendingReloginProduct = product
        pendingReloginLabel = label
        switch product {
        case "workbuddy": selectTab(.workbuddy)
        case "codebuddy": selectTab(.codebuddy)
        case "qwenwork": selectTab(.qwenwork)
        default: break
        }
    }

    private func startSlowLoadTimer() {
        slowLoadTask?.cancel()
        slowLoadTask = Task { [weak self] in
            try? await Task.sleep(nanoseconds: 8_000_000_000)
            guard let self = self, !Task.isCancelled else { return }
            if self.isInitialLoading {
                self.isSlowLoading = true
            }
        }
    }

    private func restartPollLoop() {
        pollLoopTask?.cancel()
        pollLoopTask = Task { [weak self] in
            while !Task.isCancelled {
                guard let self = self else { return }
                let baseSec: Double = self.isWindowVisible ? 5.0 : 30.0
                let sleepNs = self.jitteredNanoseconds(baseSec)
                try? await Task.sleep(nanoseconds: sleepNs)
                if Task.isCancelled { return }

                if self.isWindowVisible {
                    await self.revalidateForCurrentTab(force: false)
                } else {
                    await self.fetchStatus(force: true)
                    if self.accounts.isEmpty {
                        await self.fetchAccounts(force: false)
                    }
                }
            }
        }
    }

    private func jitteredNanoseconds(_ baseSeconds: Double) -> UInt64 {
        let factor = Double.random(in: 0.8...1.2)
        return UInt64(max(0.5, baseSeconds * factor) * 1_000_000_000)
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

    var attentionCount: Int {
        var n = 0
        if coreConnected && status?.running == false { n += 1 }
        for acc in accounts where acc.enabled {
            if acc.needsRelogin || acc.isExhausted || (acc.tokenExpiringSoon && !acc.hasRefreshToken) {
                n += 1
            }
        }
        return n
    }

    static func productLabel(_ product: String) -> String {
        switch product {
        case "workbuddy": return "WorkBuddy"
        case "codebuddy": return "WorkBuddy AI"
        case "qwenwork": return "QwenWork"
        default: return product
        }
    }

    // MARK: - Resource Coordinator (SWR + Dedupe + Sequence Guard)

    private func fetchResource(_ key: String, force: Bool, work: @escaping (UInt64) async -> Void) async {
        if !force, let ts = lastSuccessAt[key], Date().timeIntervalSince(ts) < freshInterval(for: key) {
            return
        }
        if let existing = inFlightTasks[key] {
            await existing.value
            return
        }
        let nextSeq = (resourceSeq[key] ?? 0) &+ 1
        resourceSeq[key] = nextSeq

        let task = Task { [weak self] in
            guard self != nil else { return }
            await work(nextSeq)
        }
        inFlightTasks[key] = task
        await task.value
        if inFlightTasks[key] == task {
            inFlightTasks.removeValue(forKey: key)
        }
    }

    func fetchStatus(force: Bool) async {
        await fetchResource(ResourceKey.status, force: force) { seq in
            if let s: GatewayStatus = try? await self.ipc.request(path: "/admin/status") {
                guard self.resourceSeq[ResourceKey.status] == seq else { return }
                self.lastSuccessAt[ResourceKey.status] = Date()
                if self.status != s { self.status = s }
                if !self.coreConnected { self.coreConnected = true }
                self.markDataArrived()
            } else {
                guard self.resourceSeq[ResourceKey.status] == seq else { return }
                if self.coreConnected { self.coreConnected = false }
            }
        }
    }

    func fetchAccounts(force: Bool) async {
        await fetchResource(ResourceKey.accounts, force: force) { seq in
            if let a: AccountsResponse = try? await self.ipc.request(path: "/admin/accounts") {
                guard self.resourceSeq[ResourceKey.accounts] == seq else { return }
                self.lastSuccessAt[ResourceKey.accounts] = Date()
                if self.accounts != a.accounts { self.accounts = a.accounts }
                if !self.coreConnected { self.coreConnected = true }
                self.markDataArrived()
            }
        }
    }

    func fetchChannelModels(force: Bool) async {
        await fetchResource(ResourceKey.channelModels, force: force) { seq in
            if let c: ChannelModelsResponse = try? await self.ipc.request(path: "/admin/models/channels") {
                guard self.resourceSeq[ResourceKey.channelModels] == seq else { return }
                self.lastSuccessAt[ResourceKey.channelModels] = Date()
                if self.channelModels != c { self.channelModels = c }
                self.markDataArrived()
            }
        }
    }

    func fetchLogs(force: Bool) async {
        await fetchResource(ResourceKey.logs, force: force) { seq in
            if let l: LogsResponse = try? await self.ipc.request(path: "/admin/logs") {
                guard self.resourceSeq[ResourceKey.logs] == seq else { return }
                self.lastSuccessAt[ResourceKey.logs] = Date()
                if self.logs != l.logs { self.logs = l.logs }
            }
        }
    }

    private func markDataArrived() {
        if isInitialLoading && (status != nil || !accounts.isEmpty) {
            isInitialLoading = false
            isSlowLoading = false
            slowLoadTask?.cancel()
        }
    }

    func revalidateForCurrentTab(force: Bool) async {
        let needLogs = (selectedTab == .logs)
        let needCatalogHeal = accounts.isEmpty || channelModels == nil
        await withTaskGroup(of: Void.self) { group in
            group.addTask { await self.fetchStatus(force: force) }
            group.addTask { await self.fetchAccounts(force: force || needCatalogHeal) }
            group.addTask { await self.fetchChannelModels(force: force || needCatalogHeal) }
            if needLogs {
                group.addTask { await self.fetchLogs(force: force) }
            }
        }
    }

    func refreshAll(manual: Bool = false) async {
        if manual { isRefreshing = true }
        defer { if manual { isRefreshing = false } }

        let includeLogs = manual || (selectedTab == .logs)
        await withTaskGroup(of: Void.self) { group in
            group.addTask { await self.fetchStatus(force: true) }
            group.addTask { await self.fetchAccounts(force: true) }
            group.addTask { await self.fetchChannelModels(force: true) }
            if includeLogs {
                group.addTask { await self.fetchLogs(force: true) }
            }
        }
    }

    // MARK: - Actions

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
        pruneTestResults(accountId: id)
        await refreshAll()
        flashBanner("已移除账号", isError: false)
    }

    private func recordTestResult(_ key: String, _ res: AccountTestResponse) {
        testResults[key] = res
        testResultOrder.removeAll { $0 == key }
        testResultOrder.append(key)
        while testResultOrder.count > maxTestResults {
            let evicted = testResultOrder.removeFirst()
            testResults.removeValue(forKey: evicted)
        }
    }

    private func pruneTestResults(accountId: String) {
        let prefix = "\(accountId):"
        testResultOrder.removeAll { $0.hasPrefix(prefix) }
        for k in testResults.keys where k.hasPrefix(prefix) {
            testResults.removeValue(forKey: k)
        }
    }

    func testModel(accountId: String, modelId: String) async {
        let key = "\(accountId):\(modelId)"
        testingKeys.insert(key)
        defer { testingKeys.remove(key) }
        let body = try? JSONSerialization.data(withJSONObject: ["model": modelId])
        do {
            let res: AccountTestResponse = try await ipc.request(method: "POST", path: "/admin/accounts/\(accountId)/test", body: body, timeoutSec: 50)
            recordTestResult(key, res)
            if !res.ok {
                let errLower = (res.error ?? "").lowercased()
                if errLower.contains("401") || errLower.contains("revoked") || errLower.contains("invalid_token") {
                    await refreshAll()
                }
            }
        } catch {
            recordTestResult(key, AccountTestResponse(ok: false, latencyMs: nil, firstTokenMs: nil, reply: nil, error: error.localizedDescription))
        }
    }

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
        await fetchLogs(force: true)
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
