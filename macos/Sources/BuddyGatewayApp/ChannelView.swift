import SwiftUI
import AppKit

struct ChannelView: View {
    @EnvironmentObject var state: AppState
    let product: String

    @State private var showAddSheet = false
    @State private var selectedSite: String = "domestic"
    @State private var customLabel: String = ""
    @State private var searchText: String = ""
    @State private var filterTag: String = "all" // all | free | vision | reasoning | image
    @State private var selectedAccountId: String?
    @State private var showProbeConfirm = false
    @State private var accountOnly = false
    @State private var creditAccount: AccountInfo?
    @State private var removing: AccountInfo?
    @State private var showUnavailable = false

    @State private var today: [UsageRow] = []
    @State private var usageFailed = false
    @State private var dropID: String?

    private var schedule: ChannelSchedule {
        (state.status?.config.schedules?[product] ?? ChannelSchedule()).resolved(channelAccounts)
    }

    private var productAccounts: [AccountInfo] {
        let all = channelAccounts
        return schedule.order.compactMap { id in all.first { $0.id == id } }
    }

    private func save(_ p: ChannelSchedule) {
        let channel = product
        Task { await state.saveSchedule(channel, p) }
    }

    private func move(_ id: String, to target: String) -> Bool {
        var next = schedule
        guard !state.savingSchedule, id != target,
              let from = next.order.firstIndex(of: id), let to = next.order.firstIndex(of: target) else { return false }
        next.order.remove(at: from)
        next.order.insert(id, at: to)
        save(next)
        return true
    }

    private var channelAccounts: [AccountInfo] {
        switch product {
        case "workbuddy": return state.workbuddyAccounts
        case "codebuddy": return state.codebuddyAccounts
        case "qwenwork": return state.qwenworkAccounts
        case "qwenwork-intl": return state.qwenworkIntlAccounts
        default: return []
        }
    }

    private var activeAccount: AccountInfo? {
        if let id = selectedAccountId, let match = productAccounts.first(where: { $0.id == id }) {
            return match
        }
        return productAccounts.first(where: { $0.enabled }) ?? productAccounts.first
    }

    private var exhaustedAccounts: [AccountInfo] {
        productAccounts.filter { $0.enabled && $0.isExhausted }
    }

    private var reloginAccounts: [AccountInfo] {
        productAccounts.filter { $0.enabled && $0.needsRelogin }
    }

    private var allExhausted: Bool {
        !exhaustedAccounts.isEmpty && exhaustedAccounts.count == productAccounts.filter { $0.enabled }.count
    }

    private var titleText: String {
        AppState.productLabel(product)
    }

    private var subtitleText: String {
        switch product {
        case "workbuddy":
            return "腾讯 WorkBuddy 通道（默认国内站 · 独立 OAuth 登录，无需运行桌面端）"
        case "codebuddy":
            return "腾讯 WorkBuddy AI 通道（默认国际站 · 独立 OAuth 登录，无需运行 CLI）"
        case "qwenwork":
            return "阿里云 千问办公 通道（默认国内站 · 独立 OAuth 登录，无需运行官方客户端）"
        case "qwenwork-intl":
            return "阿里云 QwenWork 国际版通道（默认国际站 · 独立 OAuth 登录，无需运行官方客户端）"
        default:
            return ""
        }
    }

    private var channelGroup: ChannelModels? {
        guard let cm = state.channelModels else { return nil }
        if accountOnly, let id = activeAccount?.id { return cm.byAccount?[id] }
        switch product {
        case "workbuddy": return cm.workbuddy
        case "codebuddy": return cm.workbuddyAi
        case "qwenwork": return cm.qwenwork
        case "qwenwork-intl": return cm.qwenworkIntl
        default: return nil
        }
    }

    private func statsLast(_ id: String) -> Bool {
        let latest = today.filter { $0.product == product && $0.last > 0 && !$0.account.isEmpty }.max { $0.last < $1.last }
        return latest?.account == id
    }

    private var usableModels: [ModelView] {
        guard let g = channelGroup else { return [] }
        return g.chat + g.media
    }

    private var probeCandidateCount: Int { state.channelModels?.quickCount ?? 0 }
    private var fullCount: Int { state.channelModels?.fullCount ?? 0 }

    private func available(_ model: ModelView, on id: String) -> Bool {
        guard let catalog = state.channelModels?.byAccount?[id] else { return false }
        return catalog.chat.contains { $0.id == model.id } || catalog.media.contains { $0.id == model.id }
    }

    private func coverage(_ model: ModelView) -> String {
        let users = channelAccounts.filter(\.enabled)
        guard !accountOnly, users.count > 1, state.channelModels?.byAccount?.isEmpty == false else { return shortStatusText(model) }
        let count = users.filter { available(model, on: $0.id) }.count
        return "\(count)/\(users.count) " + (count < users.count ? "部分" : shortStatusText(model))
    }

    private var effectiveQuery: String {
        let local = searchText.trimmingCharacters(in: .whitespacesAndNewlines)
        if !local.isEmpty { return local.lowercased() }
        return state.globalSearchQuery.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
    }

    private var filteredModels: [ModelView] {
        usableModels.filter { m in
            let q = effectiveQuery
            if !q.isEmpty {
                let match = m.id.lowercased().contains(q)
                    || m.name.lowercased().contains(q)
                    || (m.description?.lowercased().contains(q) ?? false)
                if !match { return false }
            }
            switch filterTag {
            case "free": return m.free
            case "vision": return m.supportsImages
            case "reasoning": return m.supportsReasoning
            case "image": return m.category == "image" || m.category == "video"
            default: return true
            }
        }
    }

    private var filterOptions: [BGSegmentedOption<String>] {
        [
            BGSegmentedOption(value: "all", title: "全部"),
            BGSegmentedOption(value: "free", title: "免费"),
            BGSegmentedOption(value: "vision", title: "视觉"),
            BGSegmentedOption(value: "reasoning", title: "思考"),
            BGSegmentedOption(value: "image", title: "生图/视频"),
        ]
    }

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 11) {
                headerBar

                if state.isSlowLoading && productAccounts.isEmpty {
                    BGSlowLoadHint()
                }

                if productAccounts.isEmpty {
                    emptyAccountsCard
                } else {
                    if let reloginAcc = reloginAccounts.first {
                        reloginBanner(reloginAcc)
                    }
                    if let exhaustedAcc = exhaustedAccounts.first {
                        exhaustedBanner(exhaustedAcc)
                    }
                    ScheduleBar(accounts: productAccounts, policy: schedule, save: save)
                        .disabled(state.savingSchedule || !state.coreConnected)
                    ScrollViewReader { proxy in
                        ScrollView(.horizontal, showsIndicators: false) {
                            HStack(spacing: 12) {
                                ForEach(productAccounts) { acc in
                                    accountCard(acc)
                                        .overlay(RoundedRectangle(cornerRadius: 12)
                                            .stroke(dropID == acc.id ? BGTheme.primary : .clear, lineWidth: 2))
                                        .draggable(acc.id)
                                        .dropDestination(for: String.self) { ids, _ in
                                            guard let id = ids.first else { return false }
                                            return move(id, to: acc.id)
                                        } isTargeted: { inside in
                                            if inside { dropID = acc.id } else if dropID == acc.id { dropID = nil }
                                        }
                                        .contextMenu { priorityActions(acc) }
                                        .id(acc.id)
                                }
                            }
                            .padding(.vertical, 2)
                        }
                        .onChange(of: selectedAccountId) { _, id in
                            if let id { proxy.scrollTo(id, anchor: .center) }
                        }
                    }
                    .frame(height: productAccounts.contains(where: { !($0.lastError ?? "").isEmpty }) ? 219 : 201)
                }

                modelsSection
            }
            .padding(20)
        }
        .background(BGTheme.canvas)
        .confirmationDialog("探测 \(titleText) 对话模型", isPresented: $showProbeConfirm, titleVisibility: .visible) {
            Button("快速探测 · \(probeCandidateCount) 个模型") {
                let count = probeCandidateCount
                Task { await state.probeChannel(product, full: false, expected: count) }
            }
            Button("完整探测 · \(fullCount) 个账号与模型组合") {
                let count = fullCount
                Task { await state.probeChannel(product, full: true, expected: count) }
            }
            Button("取消", role: .cancel) {}
        } message: {
            Text("探测范围为整个渠道，会消耗积分。快速模式每个模型优先测一个账号，失败时尝试备用账号。完整模式逐个账号测试。重试会增加请求次数，结果保留 24 小时。")
        }
        .alert("移除账号", isPresented: Binding(get: { removing != nil }, set: { if !$0 { removing = nil } }), presenting: removing) { acc in
            Button("移除", role: .destructive) { Task { await state.deleteAccount(acc.id) } }
            Button("取消", role: .cancel) {}
        } message: { acc in
            Text("将移除「\(acc.label)」的本地登录信息。历史调用统计会保留，再次使用需要重新登录。")
        }
        .onChange(of: state.addedAccountID) { _, id in
            guard let id, state.oauthProduct == product, showAddSheet else { return }
            selectedAccountId = id
            showAddSheet = false
        }
        .sheet(item: $creditAccount) { CreditDetails(accountID: $0.id) }
        .sheet(isPresented: $showAddSheet, onDismiss: { state.cancelOAuth() }) {
            oauthSheet
        }
        .task(id: state.usageKey) {
            do {
                let data: [UsageRow] = try await state.ipc.request(path: "/admin/usage?range=today")
                guard !Task.isCancelled else { return }
                today = data
                usageFailed = false
            } catch { if !Task.isCancelled { usageFailed = true } }
        }
        .onAppear { consumePendingRelogin() }
        .onChange(of: state.pendingReloginProduct) { _, _ in
            consumePendingRelogin()
        }
    }

    private func consumePendingRelogin() {
        guard state.pendingReloginProduct == product else { return }
        selectedSite = (product == "workbuddy" || product == "qwenwork") ? "domestic" : "global"
        customLabel = state.pendingReloginLabel ?? ""
        state.pendingReloginProduct = nil
        state.pendingReloginLabel = nil
        showAddSheet = true
    }

    private var headerBar: some View {
        HStack(alignment: .center, spacing: 12) {
            let color = BGTheme.channelColor(product)
            Image(systemName: BGTheme.channelIcon(product))
                .font(.system(size: 16, weight: .semibold))
                .foregroundStyle(color)
                .frame(width: 36, height: 36)
                .background(color.opacity(0.14), in: RoundedRectangle(cornerRadius: 9, style: .continuous))

            Text(titleText)
                .font(.system(size: 20, weight: .semibold))
                .foregroundStyle(BGTheme.textPrimary)
                .help(subtitleText)
            BGBadge(text: "\(productAccounts.count) 个账号", tone: .neutral)

            Spacer()

            Button {
                selectedSite = (product == "workbuddy" || product == "qwenwork") ? "domestic" : "global"
                customLabel = ""
                showAddSheet = true
            } label: {
                Label("添加账号", systemImage: "plus")
            }
            .buttonStyle(BGButtonStyle(variant: .primary, size: .md))
        }
    }

    @ViewBuilder
    private func reloginBanner(_ acc: AccountInfo) -> some View {
        HStack(spacing: 10) {
            Image(systemName: "person.badge.key.fill")
                .foregroundStyle(BGTheme.danger)
            VStack(alignment: .leading, spacing: 2) {
                Text("账号「\(acc.label)」登录已失效（凭据被上游吊销 / 401）")
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(BGTheme.danger)
                Text("刷新按钮无法恢复已吊销的 Refresh Token，请点击右侧按钮重新扫码登录。")
                    .font(.system(size: 11))
                    .foregroundStyle(BGTheme.textSecondary)
            }
            Spacer()
            Button("重新登录") {
                selectedSite = (product == "workbuddy" || product == "qwenwork") ? "domestic" : "global"
                customLabel = acc.label
                showAddSheet = true
            }
            .buttonStyle(BGButtonStyle(variant: .primary, size: .sm))
        }
        .padding(11)
        .background(BGTheme.danger.opacity(0.08), in: RoundedRectangle(cornerRadius: 10, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 10, style: .continuous)
                .strokeBorder(BGTheme.danger.opacity(0.32), lineWidth: 1)
        )
    }

    @ViewBuilder
    private func exhaustedBanner(_ acc: AccountInfo) -> some View {
        HStack(spacing: 10) {
            Image(systemName: "exclamationmark.triangle.fill")
                .foregroundStyle(BGTheme.danger)
            VStack(alignment: .leading, spacing: 2) {
                Text(allExhausted ? "该渠道付费额度已耗尽，免费模型仍可尝试" : "账号「\(acc.label)」额度已耗尽")
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(BGTheme.danger)
                Text("剩余 \(acc.credits.displayText)。付费模型会跳过此账号。")
                    .font(.system(size: 11))
                    .foregroundStyle(BGTheme.textSecondary)
            }
            Spacer()
            Button("查看用量") {
                let url: String
                if acc.product == "qwenwork" {
                    url = "https://qwenwork.cn"
                } else if acc.product == "qwenwork-intl" {
                    url = "https://qwenwork.ai"
                } else if acc.site == "domestic" {
                    url = "https://www.codebuddy.cn/profile/plan"
                } else {
                    url = "https://www.codebuddy.ai/profile/usage"
                }
                if let u = URL(string: url) { NSWorkspace.shared.open(u) }
            }
            .buttonStyle(BGButtonStyle(variant: .outline, size: .sm))
        }
        .padding(11)
        .background(BGTheme.danger.opacity(0.08), in: RoundedRectangle(cornerRadius: 10, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 10, style: .continuous)
                .strokeBorder(BGTheme.danger.opacity(0.32), lineWidth: 1)
        )
    }

    private var emptyAccountsCard: some View {
        BGCard(padding: 6) {
            BGEmptyState(
                icon: "person.crop.circle.badge.plus",
                title: "尚未登录 \(titleText) 账号",
                message: "点击下方按钮拉起浏览器扫码登录。凭据仅保存在本机工作目录内，无需启动官方客户端。",
                iconTint: BGTheme.channelColor(product),
                actionTitle: "立即扫码登录",
                action: {
                    selectedSite = (product == "workbuddy" || product == "qwenwork") ? "domestic" : "global"
                    customLabel = ""
                    showAddSheet = true
                }
            )
        }
    }

    @ViewBuilder
    private func priorityActions(_ acc: AccountInfo) -> some View {
        if let i = schedule.order.firstIndex(of: acc.id) {
            if i > 0 {
                Button("移到首位") { _ = move(acc.id, to: schedule.order[0]) }
                Button("向前移") { _ = move(acc.id, to: schedule.order[i - 1]) }
            }
            if i + 1 < schedule.order.count {
                Button("向后移") { _ = move(acc.id, to: schedule.order[i + 1]) }
            }
            if schedule.mode == .manual && schedule.primary != acc.id {
                Button("设为主账号") {
                    var next = schedule
                    next.primary = acc.id
                    save(next)
                }
            }
        }
    }

    @ViewBuilder
    private func accountCard(_ acc: AccountInfo) -> some View {
        let isSelected = activeAccount?.id == acc.id
        let role = !acc.enabled ? "停用" : schedule.role(for: acc.id)
        let isLatest = statsLast(acc.id)
        let position = (schedule.order.firstIndex(of: acc.id) ?? 0) + 1
        let stats = UsageRow.sum(today.filter { $0.product == product && $0.account == acc.id })
        let total = today.filter { $0.product == product }.reduce(0) { $0 + $1.requests }
        let share = total > 0 ? String(format: "%.0f%%", Double(stats.requests) * 100 / Double(total)) : "—"
        let lastCall = stats.last > 0 ? Date(timeIntervalSince1970: Double(stats.last)/1000).formatted(.dateTime.hour().minute().second()) : "—"
        let isSyncing = state.syncingAccountIds.contains(acc.id)
        let hasProblem = acc.enabled && (acc.needsRelogin || acc.isExhausted)

        let border: Color? = hasProblem
            ? BGTheme.danger.opacity(0.55)
            : (isSelected ? BGTheme.primary.opacity(0.65) : nil)

        let statusBadge: (String, BGBadgeTone) = {
            if !acc.enabled { return ("已停用", .neutral) }
            if acc.needsRelogin { return ("需重登", .danger) }
            if acc.isExhausted { return ("已耗尽", .danger) }
            if acc.health == "cooldown" { return ("冷却中", .warning) }
            if acc.health == "stale" { return ("待更新", .warning) }
            return ("正常", .success)
        }()

        BGCard(padding: 13, accentBorder: border, borderWidth: (hasProblem || isSelected) ? 1.5 : 1) {
            VStack(alignment: .leading, spacing: 9) {
                HStack(spacing: 10) {
                    BGAvatar(initials: acc.avatarInitials, seed: acc.id, size: 34)

                    VStack(alignment: .leading, spacing: 3) {
                        HStack(spacing: 6) {
                            Text(acc.label)
                                .font(.system(size: 14, weight: .semibold))
                                .foregroundStyle(BGTheme.textPrimary)
                                .lineLimit(1)
                            BGBadge(
                                text: acc.siteLabel,
                                tone: .custom(BGTheme.channelColor(acc.product))
                            )
                            BGBadge(text: statusBadge.0, tone: statusBadge.1)
                        }
                        if let uid = acc.email ?? acc.userId, !uid.isEmpty {
                            Text(uid)
                                .font(.system(size: 11))
                                .foregroundStyle(BGTheme.textSecondary)
                                .lineLimit(1)
                        }
                    }

                    Spacer()

                    Toggle("", isOn: Binding(
                        get: { acc.enabled },
                        set: { val in Task { await state.toggleAccount(acc.id, enabled: val) } }
                    ))
                    .toggleStyle(.switch)
                    .controlSize(.mini)
                    .labelsHidden()
                }

                HStack(spacing: 6) {
                    Image(systemName: "line.3.horizontal").foregroundStyle(BGTheme.textTertiary)
                    BGBadge(text: "#\(position) \(role)", tone: role == "主用" ? .primary : .neutral)
                    Spacer()
                    if isLatest && !usageFailed {
                        Text(role == "备用" ? "上次临时接管" : "最近调用")
                            .font(.caption).foregroundStyle(BGTheme.primary)
                    }
                    Text(usageFailed ? "统计暂不可用" : "今日 \(stats.requests) 次  ·  \(usageNumber(stats.tokens)) Token")
                        .font(.system(size: 11)).monospacedDigit().foregroundStyle(BGTheme.textSecondary)
                }

                HStack {
                    Text(usageFailed ? "—" : "请求占比 \(share) · 最近 \(lastCall)")
                    Spacer()
                    Text(acc.catalogWarning != nil ? (acc.models.isEmpty ? "目录不可用" : "备用或缓存目录") : "模型目录")
                    if !(acc.credits.lastError ?? "").isEmpty { Text("积分未更新").foregroundStyle(BGTheme.warning) }
                }.font(.system(size: 11)).foregroundStyle(BGTheme.textSecondary)
                .help("上次目录更新 " + (acc.modelsUpdatedAt.flatMap { $0 > 0 ? Date(timeIntervalSince1970: Double($0)/1000).formatted() : nil } ?? "—"))

                // Credits & Progress
                VStack(alignment: .leading, spacing: 4) {
                    HStack {
                        Button {
                            creditAccount = acc
                        } label: {
                            HStack(spacing: 4) {
                                Text("剩余积分").font(.system(size: 11)).foregroundStyle(BGTheme.textSecondary)
                                Text(acc.credits.balanceText).font(.system(size: 16, weight: .semibold, design: .rounded))
                                    .foregroundStyle(acc.isExhausted ? BGTheme.danger : BGTheme.primary)
                                Image(systemName: "chevron.right").font(.caption2).foregroundStyle(BGTheme.textTertiary)
                            }
                        }.buttonStyle(.plain).help("查看积分明细和历史余额 · " + acc.credits.displayText)
                        Spacer()
                        Text("登录有效期 \(acc.tokenExpiryText) · \(acc.models.count) 模型")
                            .font(.system(size: 11)).foregroundStyle(BGTheme.textSecondary)
                    }.lineLimit(1).minimumScaleFactor(0.85)

                    if let ratio = acc.creditRatio {
                        GeometryReader { geo in
                            ZStack(alignment: .leading) {
                                Capsule().fill(BGTheme.surfaceSunken)
                                Capsule()
                                    .fill(ratio > 0.2 ? BGTheme.primary : (ratio > 0.05 ? BGTheme.warning : BGTheme.danger))
                                    .frame(width: max(3, geo.size.width * ratio))
                            }
                        }
                        .frame(height: 5)
                    }
                }

                if let err = acc.lastError, !err.isEmpty {
                    Text(acc.needsRelogin ? "登录凭据已失效，请点击「重新登录」" : err)
                        .font(.system(size: 11))
                        .foregroundStyle(BGTheme.danger)
                        .lineLimit(1)
                }

                HStack(spacing: 8) {
                    if acc.needsRelogin {
                        Button {
                            selectedSite = (product == "workbuddy" || product == "qwenwork") ? "domestic" : "global"
                            customLabel = acc.label
                            showAddSheet = true
                        } label: {
                            Label("重新登录", systemImage: "person.badge.key")
                        }
                        .buttonStyle(BGButtonStyle(variant: .primary, size: .xs))
                    }

                    Button {
                        Task { await state.syncAccount(acc.id) }
                    } label: {
                        if isSyncing {
                            ProgressView().controlSize(.small)
                        } else {
                            Label("刷新", systemImage: "arrow.clockwise")
                        }
                    }
                    .buttonStyle(BGButtonStyle(variant: .outline, size: .xs))
                    .disabled(isSyncing)

                    if let lot = acc.credits.nextExpiry, (acc.credits.lastError ?? "").isEmpty {
                        ExpiryLabel(lot: lot).font(.system(size: 11)).minimumScaleFactor(0.85)
                    }
                    Spacer(minLength: 2)
                    Menu {
                        Button("积分详情") { creditAccount = acc }
                        Divider()
                        Button("移除账号", role: .destructive) { removing = acc }
                    } label: {
                        Image(systemName: "ellipsis.circle")
                    }.menuStyle(.borderlessButton).menuIndicator(.hidden).fixedSize().help("更多操作")

                    if productAccounts.count > 1 {
                        Text(isSelected ? "当前查看" : "点击查看")
                            .font(.system(size: 11, weight: .medium))
                            .foregroundStyle(isSelected ? BGTheme.primary : BGTheme.textTertiary)
                    }
                }
            }
        }
        .frame(width: 372, alignment: .leading)
        .contentShape(Rectangle())
        .onTapGesture {
            selectedAccountId = acc.id
        }
    }

    private var modelsSection: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 10) {
                Text("可用模型")
                    .font(.system(size: 15, weight: .semibold))
                    .foregroundStyle(BGTheme.textPrimary)

                BGBadge(text: "\(filteredModels.count) / \(usableModels.count)", tone: .neutral)
                BGSegmentedControl(options: [.init(value: false, title: "全部账号"), .init(value: true, title: "当前账号")], selection: $accountOnly)
                Spacer()

                if !productAccounts.isEmpty {
                    Button {
                        showProbeConfirm = true
                    } label: {
                        if state.isProbing {
                            HStack(spacing: 6) {
                                ProgressView().controlSize(.small)
                                Text("探测中...")
                            }
                        } else {
                            Label("一键探测", systemImage: "waveform.path.ecg")
                        }
                    }
                    .buttonStyle(BGButtonStyle(variant: .outline, size: .sm))
                    .disabled(state.isProbing || probeCandidateCount == 0)
                    .help("探测当前渠道全部候选对话模型（会消耗少量积分）")

                    Button {
                        Task { await state.clearProbeResults(product: product) }
                    } label: {
                        Label("清除探测", systemImage: "trash")
                    }
                    .buttonStyle(BGButtonStyle(variant: .outline, size: .sm))
                    .disabled(state.isProbing)
                    .help("清除当前渠道的 24 小时模型探测状态")
                }
            }

            HStack(spacing: 10) {
                BGSegmentedControl(options: filterOptions, selection: $filterTag)

                Spacer()

                HStack(spacing: 6) {
                    Image(systemName: "magnifyingglass")
                        .font(.system(size: 11))
                        .foregroundStyle(BGTheme.textTertiary)
                    TextField("过滤当前渠道模型...", text: $searchText)
                        .textFieldStyle(.plain)
                        .font(.system(size: 12))
                    if !searchText.isEmpty {
                        Button {
                            searchText = ""
                        } label: {
                            Image(systemName: "xmark.circle.fill")
                                .font(.system(size: 11))
                                .foregroundStyle(BGTheme.textTertiary)
                        }
                        .buttonStyle(.plain)
                    }
                }
                .padding(.horizontal, 9)
                .frame(width: 210, height: 28)
                .background(BGTheme.surface, in: RoundedRectangle(cornerRadius: 7, style: .continuous))
                .overlay(RoundedRectangle(cornerRadius: 7, style: .continuous).strokeBorder(BGTheme.border, lineWidth: 1))
            }

            if state.isProbing {
                probeBanner
            }

            if state.isInitialLoading && channelGroup == nil {
                BGCard(padding: 14) {
                    VStack(spacing: 10) {
                        ForEach(0..<6, id: \.self) { _ in
                            BGSkeleton(height: 28)
                        }
                    }
                }
            } else if activeAccount == nil || usableModels.isEmpty {
                let quotaBlocked = activeAccount.map { acc in acc.enabled && acc.isExhausted && (channelGroup?.unavailableCount ?? 0) > 0 } ?? false
                BGCard(padding: 12) {
                    BGEmptyState(
                        icon: quotaBlocked ? "creditcard.trianglebadge.exclamationmark" : "square.stack.3d.up.slash",
                        title: activeAccount == nil ? "暂无已登录账号" : (quotaBlocked ? "当前账号额度不足" : "暂无可用模型"),
                        message: activeAccount == nil
                            ? "请先点击右上角「添加账号」完成浏览器扫码登录。"
                            : (quotaBlocked
                                ? "当前账号剩余积分不足，所有模型已暂时归入下方「不可用模型」。充值/获得积分后点账号卡片「刷新」即可恢复；模型目录已读取成功。"
                                : "请点击账号卡片上的「刷新」，或点击上方「一键探测」检查模型可用性。")
                    )
                }
            } else if filteredModels.isEmpty {
                BGCard(padding: 12) {
                    BGEmptyState(
                        icon: "line.3.horizontal.decrease.circle",
                        title: "没有匹配的模型",
                        message: "尝试清空搜索词或切换上方能力筛选标签。",
                        actionTitle: "重置筛选",
                        action: {
                            searchText = ""
                            filterTag = "all"
                        }
                    )
                }
            } else {
                modelsTable(account: activeAccount!)
            }

            if let ch = channelGroup, ch.unavailableCount > 0 || ch.staticExcludedCount > 0 {
                foldedUnavailableCard(ch)
            }
        }
    }

    private var probeBanner: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack {
                Text(state.probeProgress).fontWeight(.medium)
                if let p = state.progress {
                    Text("\(p.Done)/\(p.Total) · 可用 \(p.Success) · 失败 \(max(0,p.Done - p.Success)) · 已发送 \(p.Attempts) 次")
                    Text(p.Model).foregroundStyle(BGTheme.textSecondary).lineLimit(1)
                }
                Spacer()
                Button(state.stopping ? "停止中…" : "停止") { Task { await state.stopProbe() } }
                    .disabled(state.stopping || state.progress == nil)
            }.font(.system(size: 12))
            if let p = state.progress {
                ProgressView(value: Double(p.Done), total: Double(max(1,p.Total))).tint(BGTheme.primary)
            }
        }
        .padding(10)
        .background(BGTheme.primarySoft, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
    }

    @ViewBuilder
    private func foldedUnavailableCard(_ ch: ChannelModels) -> some View {
        BGCard(padding: 12) {
            DisclosureGroup(isExpanded: $showUnavailable) {
                VStack(alignment: .leading, spacing: 6) {
                    if ch.unavailable.isEmpty {
                        Text("均为网关静态排除的内置/占位模型（共 \(ch.staticExcludedCount) 个），不参与对话路由。")
                            .font(.system(size: 12))
                            .foregroundStyle(BGTheme.textSecondary)
                    } else {
                        ForEach(ch.unavailable) { m in
                            HStack(spacing: 10) {
                                Image(systemName: "xmark.circle")
                                    .foregroundStyle(BGTheme.danger)
                                Text(m.id)
                                    .font(.system(size: 12, design: .monospaced))
                                    .textSelection(.enabled)
                                Text(m.statusText)
                                    .font(.system(size: 11))
                                    .foregroundStyle(BGTheme.danger)
                                    .lineLimit(1)
                                Spacer()
                                BGCopyButton(text: m.id, toast: "已复制模型 ID: \(m.id)")
                            }
                            .padding(.horizontal, 8)
                            .padding(.vertical, 6)
                            .background(BGTheme.surfaceSunken, in: RoundedRectangle(cornerRadius: 7, style: .continuous))
                        }
                        if ch.staticExcludedCount > 0 {
                            Text("另有 \(ch.staticExcludedCount) 个内置/占位模型被静态排除。")
                                .font(.system(size: 11))
                                .foregroundStyle(BGTheme.textTertiary)
                                .padding(.top, 2)
                        }
                    }
                }
                .padding(.top, 8)
            } label: {
                Label("不可用模型 \(ch.unavailableCount) · 静态排除 \(ch.staticExcludedCount)", systemImage: "exclamationmark.triangle")
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(BGTheme.warning)
            }
        }
    }

    @ViewBuilder
    private func modelsTable(account: AccountInfo) -> some View {
        BGCard(padding: 0) {
            VStack(spacing: 0) {
                // Header row
                HStack(spacing: 10) {
                    Text("模型")
                        .frame(maxWidth: .infinity, alignment: .leading)
                    Text("能力")
                        .frame(width: 150, alignment: .leading)
                    Text("积分")
                        .frame(width: 72, alignment: .center)
                    Text("上下文")
                        .frame(width: 60, alignment: .trailing)
                    Text("状态")
                        .frame(width: 76, alignment: .center)
                    Text("操作")
                        .frame(width: 100, alignment: .trailing)
                }
                .font(.system(size: 11, weight: .semibold))
                .foregroundStyle(BGTheme.textTertiary)
                .padding(.horizontal, 14)
                .padding(.vertical, 9)
                .background(BGTheme.surfaceSunken)

                Rectangle().fill(BGTheme.border).frame(height: 1)

                LazyVStack(spacing: 0) {
                    ForEach(filteredModels) { model in
                        modelTableRow(account: account, model: model)
                        Rectangle().fill(BGTheme.border).frame(height: 1)
                    }
                }
            }
        }
        .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
    }

    @ViewBuilder
    private func modelTableRow(account: AccountInfo, model: ModelView) -> some View {
        let testKey = "\(account.id):\(model.id)"
        let isTesting = state.testingKeys.contains(testKey)
        let testRes = state.testResults[testKey]

        HStack(spacing: 10) {
            // Model ID + name + inline test result
            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 7) {
                    Circle()
                        .fill(modelStatusColor(model.status))
                        .frame(width: 7, height: 7)
                    Text(model.id)
                        .font(.system(size: 12.5, weight: .medium, design: .monospaced))
                        .foregroundStyle(BGTheme.textPrimary)
                        .textSelection(.enabled)
                        .lineLimit(1)
                    if model.name != model.id {
                        Text(model.name)
                            .font(.system(size: 11))
                            .foregroundStyle(BGTheme.textTertiary)
                            .lineLimit(1)
                    }
                }

                if let desc = model.description, !desc.isEmpty {
                    Text(desc)
                        .font(.system(size: 11))
                        .foregroundStyle(BGTheme.textSecondary)
                        .lineLimit(1)
                }

                if let tr = testRes {
                    HStack(spacing: 5) {
                        Image(systemName: tr.ok ? "checkmark.circle.fill" : "xmark.circle.fill")
                            .font(.system(size: 10))
                        if tr.ok {
                            Text("测试通过 · \(tr.latencyMs ?? 0)ms · \(tr.reply ?? "OK")")
                                .lineLimit(1)
                        } else {
                            Text(tr.error ?? "测试失败")
                                .lineLimit(1)
                        }
                    }
                    .font(.system(size: 11))
                    .foregroundStyle(tr.ok ? BGTheme.success : BGTheme.danger)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)

            // Capabilities
            HStack(spacing: 4) {
                if model.category == "image" {
                    BGBadge(text: "生图", tone: .custom(.pink))
                } else if model.category == "video" {
                    BGBadge(text: "视频", tone: .warning)
                }
                if model.supportsImages && model.category == "chat" {
                    BGBadge(text: "视觉", tone: .custom(BGTheme.channelColor("workbuddy")))
                }
                if model.supportsReasoning {
                    BGBadge(text: "思考", tone: .custom(BGTheme.channelColor("codebuddy")))
                }
                if model.supportsTools {
                    BGBadge(text: "工具", tone: .custom(BGTheme.channelColor("qwenwork")))
                }
            }
            .frame(width: 150, alignment: .leading)

            // Credits
            BGBadge(
                text: model.formattedCredits,
                tone: model.free ? .success : .neutral
            )
            .frame(width: 72, alignment: .center)

            // Context
            Text(model.formattedContext)
                .font(.system(size: 11.5, design: .monospaced))
                .foregroundStyle(BGTheme.textSecondary)
                .frame(width: 60, alignment: .trailing)

            // Status
            BGBadge(
                text: coverage(model),
                tone: modelStatusTone(model.status)
            )
            .frame(width: 76, alignment: .center)
            .help(model.statusText)

            // Actions
            HStack(spacing: 6) {
                BGCopyButton(text: model.id, toast: "已复制模型 ID: \(model.id)")

                if model.category == "chat" {
                    Button {
                        Task { await state.testModel(accountId: account.id, modelId: model.id) }
                    } label: {
                        if isTesting {
                            ProgressView().controlSize(.small)
                        } else {
                            Text("测试")
                        }
                    }
                    .buttonStyle(BGButtonStyle(variant: .outline, size: .xs))
                    .disabled(isTesting || !account.enabled || !available(model, on: account.id))
                    .help("测试当前查看的账号「\(account.label)」")
                    .frame(width: 48)
                } else {
                    Spacer().frame(width: 48)
                }
            }
            .frame(width: 100, alignment: .trailing)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 7)
    }

    private func shortStatusText(_ model: ModelView) -> String {
        switch model.status {
        case "ok": return "可用"
        case "unavailable": return "不可用"
        case "transient": return "波动"
        default: return "未探测"
        }
    }

    private func modelStatusTone(_ status: String) -> BGBadgeTone {
        switch status {
        case "ok": return .success
        case "unavailable": return .danger
        case "transient": return .warning
        default: return .neutral
        }
    }

    private func modelStatusColor(_ status: String) -> Color {
        switch status {
        case "ok": return BGTheme.success
        case "unavailable": return BGTheme.danger
        case "transient": return BGTheme.warning
        default: return BGTheme.textTertiary
        }
    }

    // MARK: - OAuth Sheet

    private var oauthSheet: some View {
        VStack(alignment: .leading, spacing: 16) {
            HStack {
                Text("添加 \(titleText) 账号")
                    .font(.system(size: 16, weight: .semibold))
                    .foregroundStyle(BGTheme.textPrimary)
                Spacer()
                Button("关闭") {
                    state.cancelOAuth()
                    showAddSheet = false
                }
                .buttonStyle(BGButtonStyle(variant: .ghost, size: .sm))
            }

            HStack(spacing: 8) {
                Text("站点区域")
                    .foregroundStyle(BGTheme.textSecondary)
                BGBadge(
                    text: product == "workbuddy" ? "国内站（workbuddy.cn）"
                        : (product == "qwenwork" ? "国内站（qwenwork.cn）"
                            : (product == "qwenwork-intl" ? "国际站（qwenwork.ai）" : "国际站（workbuddy.ai）")),
                    tone: .custom(BGTheme.channelColor(product))
                )
                Spacer()
            }
            .font(.system(size: 12))

            TextField("账号备注名称（可选，留空自动读取昵称）", text: $customLabel)
                .textFieldStyle(.roundedBorder)
                .disabled(state.oauthInProgress)

            if state.oauthStatusText.isEmpty && !productAccounts.isEmpty {
                Text("浏览器可能沿用已登录的账号。添加其他账号时，请复制新登录链接，在无痕窗口中打开。")
                    .font(.system(size: 12))
                    .foregroundStyle(BGTheme.textSecondary)
                    .fixedSize(horizontal: false, vertical: true)
            }

            if !state.oauthStatusText.isEmpty {
                HStack(spacing: 8) {
                    if state.oauthInProgress {
                        ProgressView().controlSize(.small)
                    }
                    Text(state.oauthStatusText)
                        .fixedSize(horizontal: false, vertical: true)
                        .font(.system(size: 12))
                        .foregroundStyle(BGTheme.textSecondary)
                }
                .padding(10)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(BGTheme.surfaceSunken, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
            }

            if let authURL = state.oauthAuthURL, let u = URL(string: authURL) {
                HStack(spacing: 8) {
                    Button("在默认浏览器打开") {
                        NSWorkspace.shared.open(u)
                    }
                    .buttonStyle(BGButtonStyle(variant: .outline, size: .sm))

                    BGCopyButton(text: authURL, toast: "已复制登录链接", label: "复制登录链接")
                }
            }

            Spacer()

            HStack {
                Spacer()
                if state.oauthInProgress {
                    Button("取消等待") {
                        state.cancelOAuth()
                    }
                    .buttonStyle(BGButtonStyle(variant: .outline, size: .md))
                } else {
                    Button("复制新登录链接") {
                        Task {
                            await state.startOAuth(product: product, site: selectedSite, label: customLabel, copyOnly: true)
                        }
                    }
                    .buttonStyle(BGButtonStyle(variant: .outline, size: .md))
                    Button("浏览器登录") {
                        Task {
                            await state.startOAuth(product: product, site: selectedSite, label: customLabel)
                        }
                    }
                    .buttonStyle(BGButtonStyle(variant: .primary, size: .md))
                }
            }
        }
        .padding(22)
        .frame(width: 480)
        .frame(minHeight: 310)
        .background(BGTheme.surface)
        .onAppear {
            selectedSite = (product == "workbuddy" || product == "qwenwork") ? "domestic" : "global"
        }
    }
}
