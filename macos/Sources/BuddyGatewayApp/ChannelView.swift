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

    private var productAccounts: [AccountInfo] {
        switch product {
        case "workbuddy": return state.workbuddyAccounts
        case "codebuddy": return state.codebuddyAccounts
        case "qwenwork": return state.qwenworkAccounts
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
        productAccounts.filter { $0.isExhausted }
    }

    private var reloginAccounts: [AccountInfo] {
        productAccounts.filter { $0.enabled && $0.needsRelogin }
    }

    private var allExhausted: Bool {
        !productAccounts.isEmpty && exhaustedAccounts.count == productAccounts.count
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
        default:
            return ""
        }
    }

    private var channelGroup: ChannelModels? {
        guard let cm = state.channelModels else { return nil }
        switch product {
        case "workbuddy": return cm.workbuddy
        case "codebuddy": return cm.workbuddyAi
        case "qwenwork": return cm.qwenwork
        default: return nil
        }
    }

    private var usableModels: [ModelView] {
        guard let g = channelGroup else { return [] }
        return g.chat + g.media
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
        VStack(alignment: .leading, spacing: 14) {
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
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 12) {
                        ForEach(productAccounts) { acc in
                            accountCard(acc)
                        }
                    }
                    .padding(.vertical, 2)
                }
                .frame(maxHeight: 192)
            }

            modelsSection
        }
        .padding(20)
        .background(BGTheme.canvas)
        .sheet(isPresented: $showAddSheet) {
            oauthSheet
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

            VStack(alignment: .leading, spacing: 2) {
                Text(titleText)
                    .font(.system(size: 20, weight: .semibold))
                    .foregroundStyle(BGTheme.textPrimary)
                Text(subtitleText)
                    .font(.system(size: 12))
                    .foregroundStyle(BGTheme.textSecondary)
            }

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
                Text(allExhausted ? "该渠道额度已耗尽，所有模型调用都会失败" : "账号「\(acc.label)」额度已耗尽")
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(BGTheme.danger)
                Text("剩余 \(acc.credits.displayText)。请充值或切换到其他渠道，避免客户端反复重试触发限流。")
                    .font(.system(size: 11))
                    .foregroundStyle(BGTheme.textSecondary)
            }
            Spacer()
            Button("查看用量") {
                let url: String
                if acc.product == "qwenwork" {
                    url = "https://qwenwork.cn"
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
    private func accountCard(_ acc: AccountInfo) -> some View {
        let isSelected = activeAccount?.id == acc.id
        let isSyncing = state.syncingAccountIds.contains(acc.id)
        let hasProblem = acc.enabled && (acc.needsRelogin || acc.isExhausted)

        let border: Color? = hasProblem
            ? BGTheme.danger.opacity(0.55)
            : (isSelected ? BGTheme.primary.opacity(0.65) : nil)

        let statusBadge: (String, BGBadgeTone) = {
            if !acc.enabled { return ("已停用", .neutral) }
            if acc.needsRelogin { return ("需重登", .danger) }
            if acc.isExhausted { return ("已耗尽", .danger) }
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

                // Credits & Progress
                VStack(alignment: .leading, spacing: 4) {
                    HStack {
                        Text("积分: \(acc.credits.displayText)")
                            .font(.system(size: 11, weight: .medium))
                            .foregroundStyle(acc.isExhausted ? BGTheme.danger : BGTheme.textSecondary)
                        Spacer()
                        Text("Token: \(acc.tokenExpiryText) · \(acc.models.count) 模型")
                            .font(.system(size: 11))
                            .foregroundStyle(BGTheme.textTertiary)
                    }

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

                    Button {
                        Task { await state.deleteAccount(acc.id) }
                    } label: {
                        Label("移除", systemImage: "trash")
                    }
                    .buttonStyle(BGButtonStyle(variant: .danger, size: .xs))

                    Spacer()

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

                if let acc = activeAccount {
                    BGBadge(text: "\(filteredModels.count) / \(usableModels.count)", tone: .neutral)
                    if let src = acc.modelsSource, !src.isEmpty {
                        Text("来源: \(src)")
                            .font(.system(size: 11))
                            .foregroundStyle(BGTheme.textTertiary)
                    }
                }

                Spacer()

                BGSegmentedControl(options: filterOptions, selection: $filterTag)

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
                .frame(width: 195, height: 28)
                .background(BGTheme.surface, in: RoundedRectangle(cornerRadius: 7, style: .continuous))
                .overlay(RoundedRectangle(cornerRadius: 7, style: .continuous).strokeBorder(BGTheme.border, lineWidth: 1))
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
                BGCard(padding: 12) {
                    BGEmptyState(
                        icon: "square.stack.3d.up.slash",
                        title: activeAccount == nil ? "暂无已登录账号" : "暂无可用模型",
                        message: activeAccount == nil
                            ? "请先点击右上角「添加账号」完成浏览器扫码登录。"
                            : "请点击账号卡片上的「刷新」，或在「模型路由」页面执行一键探测。"
                    )
                }
                .frame(maxHeight: .infinity)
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
                .frame(maxHeight: .infinity)
            } else {
                modelsTable(account: activeAccount!)
            }
        }
        .frame(maxHeight: .infinity)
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

                ScrollView {
                    LazyVStack(spacing: 0) {
                        ForEach(filteredModels) { model in
                            modelTableRow(account: account, model: model)
                            Rectangle().fill(BGTheme.border).frame(height: 1)
                        }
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
                text: shortStatusText(model),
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
                    .disabled(isTesting)
                    .frame(width: 48)
                } else {
                    Spacer().frame(width: 48)
                }
            }
            .frame(width: 100, alignment: .trailing)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 9)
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
                        : (product == "qwenwork" ? "国内站（qwenwork.cn）" : "国际站（workbuddy.ai）"),
                    tone: .custom(BGTheme.channelColor(product))
                )
                Spacer()
            }
            .font(.system(size: 12))

            TextField("账号备注名称（可选，留空自动读取昵称）", text: $customLabel)
                .textFieldStyle(.roundedBorder)
                .disabled(state.oauthInProgress)

            if !state.oauthStatusText.isEmpty {
                HStack(spacing: 8) {
                    if state.oauthInProgress {
                        ProgressView().controlSize(.small)
                    }
                    Text(state.oauthStatusText)
                        .font(.system(size: 12))
                        .foregroundStyle(BGTheme.textSecondary)
                }
                .padding(10)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(BGTheme.surfaceSunken, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
            }

            if let authURL = state.oauthAuthURL, let u = URL(string: authURL) {
                HStack(spacing: 8) {
                    Button("重新打开登录页") {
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
                    Button("开始浏览器扫码登录") {
                        Task {
                            await state.startOAuth(product: product, site: selectedSite, label: customLabel)
                        }
                    }
                    .buttonStyle(BGButtonStyle(variant: .primary, size: .md))
                }
            }
        }
        .padding(22)
        .frame(width: 450, height: 270)
        .background(BGTheme.surface)
        .onAppear {
            selectedSite = (product == "workbuddy" || product == "qwenwork") ? "domestic" : "global"
        }
        .onChange(of: state.oauthInProgress) { _, inProgress in
            if !inProgress && state.oauthStatusText.contains("登录成功") {
                DispatchQueue.main.asyncAfter(deadline: .now() + 0.6) {
                    showAddSheet = false
                }
            }
        }
    }
}
