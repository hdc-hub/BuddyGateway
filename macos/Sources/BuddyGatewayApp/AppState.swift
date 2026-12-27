import Foundation
import AppKit
import BuddyGatewayPaths

enum SidebarItem: String, CaseIterable, Identifiable {
    case overview = "概览"
    case workbuddy = "WorkBuddy"
    case codebuddy = "WorkBuddy AI"
    case qwenwork = "QwenWork"
    case qwenworkIntl = "QwenWork 国际"
    case setup = "客户端接入"
    case settings = "设置"

    var id: String { rawValue }
    var icon: String {
        switch self {
        case .overview: return "square.grid.2x2"
        case .workbuddy: return "briefcase.fill"
        case .codebuddy: return "chevron.left.forwardslash.chevron.right"
        case .qwenwork: return "sparkles"
        case .qwenworkIntl: return "globe"
        case .setup: return "slider.horizontal.3"
        case .settings: return "gearshape"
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
    /// Single source of truth for runtime directory selection. The rules live
    /// in the testable BuddyGatewayPaths library; UI preference storage, core
    /// launch arguments, SQLite and the admin socket all use this value.
    static let resolution: DataDirectoryResolution = DataDirectoryResolver.resolve(
        appBundleURL: Bundle.main.bundleURL,
        environment: ProcessInfo.processInfo.environment,
        fileManager: .default
    )

    static var dataDir: String { resolution.path }
    static var mode: DataDirectoryResolution.Mode { resolution.mode }
    static var dataDirError: String? { resolution.error }
    static var legacyNotice: String? { resolution.legacyNotice }
    static var otherDataNotice: String? { resolution.otherDataNotice }
}

final class CoreProcessManager {
    private var process: Process?
    private let dataDir: String
    private let socketPath: String
    private var shuttingDown = false
    private var failures: [TimeInterval] = []
    private var pending: DispatchWorkItem?
    var diagnostic: ((String?) -> Void)?

    private func failed(_ message: String) {
        guard !shuttingDown else { return }
        let now = ProcessInfo.processInfo.systemUptime
        failures.removeAll { now - $0 > 60 }
        failures.append(now)
        if failures.count >= 5 {
            diagnostic?("\(message)，一分钟内连续失败，已暂停自动重启。点击重新连接重试。")
            return
        }
        let delay = 1 << (failures.count - 1)
        diagnostic?("\(message)，将在 \(delay) 秒后重试。")
        let job = DispatchWorkItem { [weak self] in self?.startIfNeeded() }
        pending = job
        DispatchQueue.main.asyncAfter(deadline: .now() + .seconds(delay), execute: job)
    }

    func reconnect() {
        pending?.cancel()
        failures.removeAll()
        startIfNeeded()
    }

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
        guard !shuttingDown, process?.isRunning != true else { return }
        guard let bin = findCoreBinary() else {
            diagnostic?("未找到可执行内核，请检查应用包。")
            return
        }
        if let err = AppPaths.dataDirError {
            diagnostic?(err)
            return
        }
        do {
            try FileManager.default.createDirectory(atPath: dataDir, withIntermediateDirectories: true)
        } catch {
            diagnostic?("无法创建数据目录（\(error.localizedDescription)：\(dataDir)）。已停止写入，不会改用其他目录。")
            return
        }

        let p = Process()
        p.executableURL = URL(fileURLWithPath: bin)
        p.arguments = ["--data-dir", dataDir, "--socket", socketPath]
        p.standardOutput = FileHandle.nullDevice
        p.standardError = FileHandle.nullDevice
        p.terminationHandler = { [weak self] exited in
            DispatchQueue.main.async {
                guard let self, self.process === exited else { return }
                self.process = nil
                self.failed("内核退出（状态码 \(exited.terminationStatus)）")
            }
        }
        do {
            try p.run()
            self.process = p
        } catch {
            failed("内核启动失败")
        }
    }

    func stop() {
        shuttingDown = true
        pending?.cancel()
        if let p = process, p.isRunning {
            p.terminate()
            let deadline = Date().addingTimeInterval(8.0)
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
        // Never write into an unavailable data directory: show the resolver
        // error in the UI instead of silently creating another directory.
        guard AppPaths.dataDirError == nil else { return }
        let dir = prefURL.deletingLastPathComponent()
        if !FileManager.default.fileExists(atPath: dir.path) {
            try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        }
        guard FileManager.default.fileExists(atPath: dir.path) else { return }
        if let data = try? JSONEncoder().encode(prefs) {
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
    @Published var savingSchedule = false
    @Published var usageRevision = 0

    var usageKey: String {
        "\(usageRevision)-\(status?.totalRequests ?? -1)-\((status?.uptimeSeconds ?? 0) / 60)-\(coreConnected)"
    }

    func saveSchedule(_ product: String, _ policy: ChannelSchedule) async {
        guard !savingSchedule else { return }
        savingSchedule = true
        defer { savingSchedule = false }
        do {
            let body = try JSONEncoder().encode(policy)
            let _: ChannelSchedule = try await ipc.request(method: "PUT", path: "/admin/schedules/\(product)", body: body)
            let key = ResourceKey.status
            resourceSeq[key, default: 0] &+= 1
            inFlightTasks.removeValue(forKey: key)?.cancel()
            await fetchStatus(force: true)
            flashBanner("已保存\(Self.productLabel(product))调度设置", isError: false)
        } catch {
            await refreshAll()
            flashBanner("调度设置保存失败，请检查账号列表后重试", isError: true)
        }
    }
    @Published var channelModels: ChannelModelsResponse?
    @Published var isProbing: Bool = false
    @Published var probeProgress: String = ""
    @Published var coreConnected: Bool = false
    @Published var bannerMessage: String?
    @Published var isBannerError: Bool = false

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
    @Published var addedAccountID: String?
    private var oauthAttempt = UUID()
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
    }

    private func freshInterval(for key: String) -> TimeInterval {
        switch key {
        case ResourceKey.status: return 4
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
        // Only read persisted prefs when the directory is usable.
        let prefs = AppPaths.dataDirError == nil ? UIPrefsManager.load()
            : UIPrefs(theme: .system, sidebarCollapsed: false)
        self.theme = prefs.theme
        self.sidebarCollapsed = prefs.sidebarCollapsed
    }

    @Published var coreDiagnostic: String?
    func boot() {
        coreManager.diagnostic = { [weak self] message in
            self?.coreDiagnostic = message
            self?.coreConnected = false
        }
        applyTheme()
        if let err = AppPaths.dataDirError {
            // Stop before starting the core: never write to an inaccessible
            // directory and never fall back to a new empty location.
            coreDiagnostic = err
            coreConnected = false
            isInitialLoading = false
            flashBanner(err, isError: true)
            return
        }
        coreManager.startIfNeeded()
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
    }

    private var catalogProduct: String {
        switch selectedTab {
        case .workbuddy: return "workbuddy"
        case .codebuddy: return "codebuddy"
        case .qwenwork: return "qwenwork"
        case .qwenworkIntl: return "qwenwork-intl"
        default: return ""
        }
    }

    private func invalidate(_ key: String) {
        resourceSeq[key, default: 0] &+= 1
        inFlightTasks.removeValue(forKey: key)?.cancel()
        lastSuccessAt.removeValue(forKey: key)
    }

    func onTabChanged(_ tab: SidebarItem) {
        if tab != .settings { invalidate(ResourceKey.channelModels) }
        Task {
            await revalidateForCurrentTab(force: false)
        }
    }

    func requestRelogin(product: String, label: String) {
        pendingReloginProduct = product
        pendingReloginLabel = label
        switch product {
        case "workbuddy": selectTab(.workbuddy)
        case "codebuddy": selectTab(.codebuddy)
        case "qwenwork": selectTab(.qwenwork)
        case "qwenwork-intl": selectTab(.qwenworkIntl)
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

    var qwenworkIntlAccounts: [AccountInfo] {
        accounts.filter { $0.product == "qwenwork-intl" }
    }

    var attentionCount: Int {
        var n = 0
        if coreConnected && status?.running == false { n += 1 }
        for acc in accounts where acc.enabled {
            if acc.health == "stale" || acc.health == "cooldown" || acc.needsRelogin || acc.isExhausted || (acc.tokenExpiringSoon && !acc.hasRefreshToken) {
                n += 1
            }
        }
        return n
    }

    static func productLabel(_ product: String) -> String {
        ChannelDefinition.lookup(product)?.title ?? product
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
                if !self.coreConnected { self.coreConnected = true; self.coreDiagnostic = nil }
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
                if !self.coreConnected { self.coreConnected = true; self.coreDiagnostic = nil }
                self.markDataArrived()
            }
        }
    }

    func fetchChannelModels(force: Bool) async {
        await fetchResource(ResourceKey.channelModels, force: force) { seq in
            if let c: ChannelModelsResponse = try? await self.ipc.request(path: "/admin/models/channels?product=\(self.catalogProduct)") {
                guard self.resourceSeq[ResourceKey.channelModels] == seq else { return }
                self.lastSuccessAt[ResourceKey.channelModels] = Date()
                if self.channelModels != c { self.channelModels = c }
                self.markDataArrived()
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
        if selectedTab == .settings {
            await fetchStatus(force: force)
            return
        }
        let needCatalogHeal = accounts.isEmpty || channelModels == nil
        await withTaskGroup(of: Void.self) { group in
            group.addTask { await self.fetchStatus(force: force) }
            group.addTask { await self.fetchAccounts(force: force || needCatalogHeal) }
            group.addTask { await self.fetchChannelModels(force: force || needCatalogHeal) }
        }
    }

    func refreshAll(manual: Bool = false) async {
        if manual && !coreConnected { coreManager.reconnect() }
        for key in [ResourceKey.status, ResourceKey.accounts, ResourceKey.channelModels] { invalidate(key) }
        if manual { isRefreshing = true; usageRevision &+= 1 }
        defer { if manual { isRefreshing = false } }

        await withTaskGroup(of: Void.self) { group in
            group.addTask { await self.fetchStatus(force: true) }
            group.addTask { await self.fetchAccounts(force: true) }
            group.addTask { await self.fetchChannelModels(force: true) }
        }
    }

    // MARK: - Actions

    func toggleProxy() async {
        guard let st = status else { return }
        let path = st.running ? "/admin/proxy/stop" : "/admin/proxy/start"
        await performChange("切换代理", method: "POST", path: path)
    }

    func startOAuth(product: String, site: String, label: String, copyOnly: Bool = false) async {
        guard !oauthInProgress else { return }
        cancelOAuth()
        let attempt = oauthAttempt
        oauthInProgress = true
        oauthProduct = product
        oauthSite = site
        oauthStatusText = "正在请求授权链接…"

        do {
            let body = try JSONEncoder().encode(["product": product, "site": site, "label": label])
            let resp: OAuthStartResponse = try await ipc.request(method: "POST", path: "/admin/oauth/start", body: body)
            guard attempt == oauthAttempt else { return }
            guard resp.ok, let sid = resp.sessionId, let urlStr = resp.authUrl, let url = URL(string: urlStr) else {
                oauthStatusText = "发起登录失败，请重试。"
                oauthInProgress = false
                return
            }
            oauthSessionId = sid
            oauthAuthURL = urlStr
            if copyOnly {
                let pasteboard = NSPasteboard.general
                pasteboard.clearContents()
                oauthStatusText = pasteboard.setString(urlStr, forType: .string)
                    ? "链接已复制。请在浏览器无痕窗口中粘贴，用另一个账号授权。完成前请保留此窗口。"
                    : "复制失败，请点击下方的「复制登录链接」后在无痕窗口中打开。"
            } else {
                oauthStatusText = NSWorkspace.shared.open(url)
                    ? "请在浏览器完成授权。完成前请保留此窗口。"
                    : "未能打开浏览器，请复制链接后手动打开。"
            }
            beginOAuthPolling(sessionId: sid)
        } catch {
            guard attempt == oauthAttempt else { return }
            oauthStatusText = "发起登录失败，请检查网络后重试。"
            oauthInProgress = false
        }
    }

    private func beginOAuthPolling(sessionId: String) {
        oauthPollTask = Task { [weak self] in
            while !Task.isCancelled {
                try? await Task.sleep(nanoseconds: 2_000_000_000)
                guard let self, !Task.isCancelled, self.oauthSessionId == sessionId else { return }
                do {
                    // The core may spend 15s polling and another 20s loading the catalog.
                    let poll: OAuthPollResponse = try await self.ipc.request(
                        path: "/admin/oauth/poll?sessionId=\(sessionId)", timeoutSec: 50)
                    guard !Task.isCancelled, self.oauthSessionId == sessionId else { return }
                    if poll.status == "pending" { continue }
                    self.oauthInProgress = false
                    self.oauthSessionId = nil
                    self.oauthAuthURL = nil
                    guard poll.status == "success", let account = poll.account else {
                        self.oauthStatusText = poll.status == "expired" ? "授权已过期，请重新登录。" : "未能确认登录结果，请重试。"
                        await self.refreshAll()
                        return
                    }

                    // A list request started before login may still be returning.
                    // Invalidate it before publishing the account saved by the core.
                    let key = ResourceKey.accounts
                    self.resourceSeq[key, default: 0] &+= 1
                    self.inFlightTasks.removeValue(forKey: key)?.cancel()
                    let index = self.accounts.firstIndex { $0.id == account.id }
                    let created = poll.created ?? (index == nil)
                    if let index {
                        self.accounts[index] = account
                    } else {
                        self.accounts.append(account)
                    }
                    let name = account.email ?? account.label
                    if created {
                        self.addedAccountID = account.id
                        self.flashBanner("已添加账号「\(name)」", isError: false)
                    } else {
                        self.oauthStatusText = "已更新已有账号「\(name)」的登录状态，未新增账号。请用下方「复制新登录链接」在无痕窗口登录其他账号。"
                    }
                    await self.refreshAll()
                    return
                } catch {
                    guard !Task.isCancelled, self.oauthSessionId == sessionId else { return }
                    let failedResponse: Bool
                    switch error {
                    case is DecodingError, SocketError.httpError: failedResponse = true
                    default: failedResponse = false
                    }
                    if failedResponse {
                        self.cancelOAuth()
                        self.oauthStatusText = "无法确认账号是否已保存，请检查账号列表后重试。"
                        await self.refreshAll()
                        return
                    }
                    self.oauthStatusText = "与本地内核连接中断，正在重试…"
                }
            }
        }
    }

    func cancelOAuth() {
        oauthAttempt = UUID()
        oauthPollTask?.cancel()
        oauthPollTask = nil
        oauthInProgress = false
        oauthSessionId = nil
        oauthAuthURL = nil
        oauthStatusText = ""
        addedAccountID = nil
    }

    func syncAccount(_ id: String) async {
        guard syncingAccountIds.insert(id).inserted else { return }
        defer { syncingAccountIds.remove(id) }
        do {
            let response: SyncResponse = try await ipc.request(method: "POST", path: "/admin/accounts/\(id)/sync", timeoutSec: 55)
            await refreshAll()
            let issues = response.account.refreshWarnings
            if !response.ok { flashBanner("刷新未完成", isError: true) }
            else if issues.isEmpty { flashBanner("积分与模型目录已更新", isError: false) }
            else { flashBanner(issues.joined(separator: "、"), isError: true) }
        } catch {
            flashBanner("刷新失败：\(error.localizedDescription)", isError: true)
        }
    }

    @discardableResult
    private func performChange(_ label: String, method: String, path: String, body: Data? = nil, success: String? = nil) async -> Bool {
        do {
            let result: SimpleOKResponse = try await ipc.request(method: method, path: path, body: body)
            guard result.ok == true else { throw SocketError.httpError(400, result.error ?? "内核未确认操作") }
            await refreshAll()
            if let success { flashBanner(success, isError: false) }
            return true
        } catch {
            await refreshAll()
            flashBanner("\(label)失败，\(error.localizedDescription)", isError: true)
            return false
        }
    }

    func toggleAccount(_ id: String, enabled: Bool) async {
        let body = try? JSONSerialization.data(withJSONObject: ["enabled": enabled])
        await performChange("切换账号状态", method: "POST", path: "/admin/accounts/\(id)/toggle", body: body)
    }

    func deleteAccount(_ id: String) async {
        if await performChange("移除账号", method: "DELETE", path: "/admin/accounts/\(id)", success: "已移除账号") {
            pruneTestResults(accountId: id)
        }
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

    private var probeID = ""
    @Published var progress: ProbeProgress?
    @Published var stopping = false

    func probeChannel(_ product: String, full: Bool, expected: Int) async {
        guard !isProbing, expected > 0 else { return }
        isProbing = true
        probeID = UUID().uuidString
        let id = probeID
        probeProgress = Self.productLabel(product) + (full ? " · 完整探测" : " · 快速探测")
        let poll = Task { [weak self] in
            while !Task.isCancelled {
                try? await Task.sleep(nanoseconds: 500_000_000)
                guard let self, !Task.isCancelled, self.probeID == id else { break }
                if let p: ProbeProgress = try? await self.ipc.request(path: "/admin/models/probe?id=\(id)", timeoutSec: 3),
                   p.Total > 0, self.probeID == id { self.progress = p }
            }
        }
        defer {
            poll.cancel()
            probeID = ""
            progress = nil
            isProbing = false
            stopping = false
            probeProgress = ""
        }
        do {
            let body = try JSONSerialization.data(withJSONObject: ["product": product, "full": full, "id": id, "expected": expected])
            let res: ProbeResponse = try await ipc.request(method: "POST", path: "/admin/models/probe", body: body, timeoutSec: 1810)
            guard res.ok, let p = res.progress else { throw SocketError.invalidHTTPResponse }
            let title = res.stopped == true ? "已停止探测" : "探测完成"
            flashBanner("\(title) · 可用 \(p.Success) / 已完成 \(p.Done) · 发送 \(p.Attempts) 次", isError: false)
        } catch {
            flashBanner("探测失败，\(error.localizedDescription)", isError: true)
        }
        await refreshAll()
    }

    func stopProbe() async {
        guard isProbing, !stopping else { return }
        stopping = true
        do {
            let _: ProbeProgress = try await ipc.request(method: "POST", path: "/admin/models/probe/stop?id=\(probeID)")
        } catch {
            stopping = false
            flashBanner("停止请求失败，请重试", isError: true)
        }
    }

    func clearProbeResults(product: String) async {
        await performChange("清除探测", method: "DELETE", path: "/admin/models/probe?product=\(product)",
                            success: "已清除 \(Self.productLabel(product)) 探测结果")
    }

    func updateConfig(port: Int? = nil, desensitize: Bool? = nil, requireApiKey: Bool? = nil,
                      rotateWorkBuddyKey: Bool = false, rotateWorkBuddyAIKey: Bool = false,
                      rotateQwenworkKey: Bool = false, rotateQwenworkIntlKey: Bool = false) async {
        var dict: [String: Any] = [:]
        if let p = port { dict["port"] = p }
        if let d = desensitize { dict["desensitize"] = d }
        if let r = requireApiKey { dict["requireApiKey"] = r }
        if rotateWorkBuddyKey { dict["rotateWorkBuddyKey"] = true }
        if rotateWorkBuddyAIKey { dict["rotateWorkBuddyAiKey"] = true }
        if rotateQwenworkKey { dict["rotateQwenworkKey"] = true }
        if rotateQwenworkIntlKey { dict["rotateQwenworkIntlKey"] = true }
        guard let body = try? JSONSerialization.data(withJSONObject: dict) else { return }
        await performChange("配置保存", method: "PUT", path: "/admin/config", body: body, success: "配置已保存")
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
