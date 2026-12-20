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
        productAccounts.filter { acc in
            guard let remaining = acc.credits.remaining else { return false }
            return remaining <= 0 && acc.credits.unlimited != true
        }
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

    private var filteredModels: [ModelView] {
        usableModels.filter { m in
            if !searchText.isEmpty {
                let q = searchText.lowercased()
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

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            // Header
            HStack(alignment: .center) {
                VStack(alignment: .leading, spacing: 3) {
                    Text(titleText)
                        .font(.title2.weight(.semibold))
                    Text(subtitleText)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
                Spacer()
                Button {
                    selectedSite = product == "workbuddy" || product == "qwenwork" ? "domestic" : "global"
                    customLabel = ""
                    showAddSheet = true
                } label: {
                    Label("添加账号", systemImage: "plus")
                }
                .buttonStyle(.borderedProminent)
            }

            // Accounts Section
            if productAccounts.isEmpty {
                emptyAccountsCard
            } else {
                if let acc = exhaustedAccounts.first {
                    exhaustedBanner(acc)
                }
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 12) {
                        ForEach(productAccounts) { acc in
                            accountCard(acc)
                        }
                    }
                    .padding(.vertical, 2)
                }
                .frame(maxHeight: 158)
            }

            // Models Section
            VStack(alignment: .leading, spacing: 10) {
                HStack(spacing: 10) {
                    Text("可用模型")
                        .font(.headline)
                    if let acc = activeAccount {
                        Text("\(filteredModels.count) / \(usableModels.count)")
                            .font(.caption.monospacedDigit())
                            .padding(.horizontal, 7)
                            .padding(.vertical, 2)
                            .background(.quaternary, in: Capsule())
                            .foregroundStyle(.secondary)
                        if let src = acc.modelsSource, !src.isEmpty {
                            Text("来源: \(src)")
                                .font(.caption2)
                                .foregroundStyle(.tertiary)
                        }
                    }
                    Spacer()

                    Picker("", selection: $filterTag) {
                        Text("全部").tag("all")
                        Text("免费").tag("free")
                        Text("视觉").tag("vision")
                        Text("思考").tag("reasoning")
                        Text("生图/视频").tag("image")
                    }
                    .pickerStyle(.segmented)
                    .frame(width: 290)

                    TextField("搜索模型 ID / 名称...", text: $searchText)
                        .textFieldStyle(.roundedBorder)
                        .frame(width: 210)
                }

                if activeAccount == nil || usableModels.isEmpty {
                    VStack(spacing: 8) {
                        Spacer()
                        Image(systemName: "square.stack.3d.up.slash")
                            .font(.largeTitle)
                            .foregroundStyle(.tertiary)
                        Text(activeAccount == nil ? "请先点击右上角「添加账号」完成浏览器扫码登录" : "暂无可用模型，请点击账号卡片上的「刷新」或在「模型路由」页执行一键探测")
                            .font(.subheadline)
                            .foregroundStyle(.secondary)
                        Spacer()
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .background(.quaternary.opacity(0.25), in: RoundedRectangle(cornerRadius: 10))
                } else {
                    modelsListView(account: activeAccount!)
                }
            }
            .frame(maxHeight: .infinity)
        }
        .padding(20)
        .sheet(isPresented: $showAddSheet) {
            oauthSheet
        }
    }

    private func isExhausted(_ acc: AccountInfo) -> Bool {
        guard let remaining = acc.credits.remaining else { return false }
        return remaining <= 0 && acc.credits.unlimited != true
    }

    @ViewBuilder
    private func exhaustedBanner(_ acc: AccountInfo) -> some View {
        HStack(spacing: 10) {
            Image(systemName: "exclamationmark.triangle.fill")
                .foregroundStyle(.red)
            VStack(alignment: .leading, spacing: 2) {
                Text(allExhausted ? "该渠道额度已耗尽，所有模型调用都会失败" : "账号「\(acc.label)」额度已耗尽")
                    .font(.subheadline.weight(.semibold))
                    .foregroundStyle(.red)
                Text("剩余 \(acc.credits.displayText)。请充值或切换到另一个渠道；Claude Code 会因 14018 反复重试并触发限流。")
                    .font(.caption)
                    .foregroundStyle(.secondary)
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
            .buttonStyle(.bordered)
            .controlSize(.small)
        }
        .padding(10)
        .background(Color.red.opacity(0.08), in: RoundedRectangle(cornerRadius: 10))
        .overlay(RoundedRectangle(cornerRadius: 10).strokeBorder(Color.red.opacity(0.35), lineWidth: 1))
    }

    private var emptyAccountsCard: some View {        HStack(spacing: 14) {
            Image(systemName: "person.crop.circle.badge.plus")
                .font(.system(size: 30))
                .foregroundStyle(product == "workbuddy" ? .blue : (product == "qwenwork" ? .mint : .purple))
            VStack(alignment: .leading, spacing: 3) {
                Text("尚未登录 \(titleText) 账号")
                    .font(.headline)
                Text("点击右上角「添加账号」，拉起浏览器扫码登录即可。凭据只保存在本机，无需启动官方客户端。")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
            Spacer()
            Button("立即扫码登录") {
                selectedSite = product == "workbuddy" || product == "qwenwork" ? "domestic" : "global"
                customLabel = ""
                showAddSheet = true
            }
            .buttonStyle(.borderedProminent)
        }
        .padding(16)
        .background(.quaternary.opacity(0.35), in: RoundedRectangle(cornerRadius: 12))
    }

    /// A revoked/expired login cannot be fixed by "刷新"; it needs a fresh OAuth.
    private func needsRelogin(_ acc: AccountInfo) -> Bool {
        let combined = ((acc.lastError ?? "") + " " + (acc.credits.lastError ?? "")).lowercased()
        guard !combined.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return false }
        return combined.contains("refresh token") || combined.contains("token refresh failed") ||
            combined.contains("invalid_grant") || combined.contains("invalid_token") ||
            combined.contains("revoked") || combined.contains("session not active") ||
            combined.contains("http 401") || combined.contains("(401)") ||
            combined.contains("authorization required")
    }

    private func accountDotColor(_ acc: AccountInfo) -> Color {
        if !acc.enabled { return .gray }
        if needsRelogin(acc) || isExhausted(acc) { return .red }
        return .green
    }

    /// Site badge tint: QwenWork is its own channel, so it gets its own color
    /// instead of the domestic/international blue/purple pair.
    private func siteBadgeColor(_ acc: AccountInfo) -> Color {
        if acc.product == "qwenwork" { return .mint }
        return acc.site == "domestic" ? .blue : .purple
    }

    @ViewBuilder
    private func accountCard(_ acc: AccountInfo) -> some View {
        let isSelected = activeAccount?.id == acc.id
        let isSyncing = state.syncingAccountIds.contains(acc.id)
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 8) {
                Circle()
                    .fill(accountDotColor(acc))
                    .frame(width: 8, height: 8)
                Text(acc.label)
                    .font(.headline)
                    .lineLimit(1)
                Text(acc.siteLabel)
                    .font(.caption2)
                    .padding(.horizontal, 6)
                    .padding(.vertical, 2)
                    .background(siteBadgeColor(acc).opacity(0.15), in: Capsule())
                    .foregroundStyle(siteBadgeColor(acc))
                Spacer()
                Toggle("", isOn: Binding(
                    get: { acc.enabled },
                    set: { val in Task { await state.toggleAccount(acc.id, enabled: val) } }
                ))
                .toggleStyle(.switch)
                .controlSize(.mini)
                .labelsHidden()
            }

            if let uid = acc.email ?? acc.userId, !uid.isEmpty {
                Text(uid)
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
            }

            HStack(spacing: 14) {
                Label("积分: \(acc.credits.displayText)", systemImage: "sparkles")
                    .font(.caption)
                    .foregroundStyle(isExhausted(acc) ? .red : .secondary)
                if isExhausted(acc) {
                    Text("额度耗尽")
                        .font(.system(size: 10, weight: .semibold))
                        .padding(.horizontal, 6).padding(.vertical, 1)
                        .background(Color.red.opacity(0.15), in: Capsule())
                        .foregroundStyle(.red)
                }
                Label("Token: \(acc.tokenExpiryText)", systemImage: "key")
                    .font(.caption)
                    .foregroundStyle(.secondary)
                Label("\(acc.models.count) 模型", systemImage: "cpu")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }

            if let err = acc.lastError, !err.isEmpty {
                Text(needsRelogin(acc) ? "登录已失效（凭据被上游吊销），请点击「重新登录」。" : err)
                    .font(.caption2)
                    .foregroundStyle(.red)
                    .lineLimit(1)
            }

            HStack(spacing: 8) {
                if needsRelogin(acc) {
                    Button {
                        selectedSite = product == "workbuddy" || product == "qwenwork" ? "domestic" : "global"
                        customLabel = acc.label
                        showAddSheet = true
                    } label: {
                        Label("重新登录", systemImage: "person.badge.key")
                    }
                    .buttonStyle(.borderedProminent)
                    .controlSize(.small)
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
                .buttonStyle(.bordered)
                .controlSize(.small)
                .disabled(isSyncing)

                Button(role: .destructive) {
                    Task { await state.deleteAccount(acc.id) }
                } label: {
                    Label("移除", systemImage: "trash")
                }
                .buttonStyle(.bordered)
                .controlSize(.small)

                Spacer()
                if productAccounts.count > 1 {
                    Text(isSelected ? "当前查看" : "点击查看")
                        .font(.caption2)
                        .foregroundStyle(isSelected ? .blue : .secondary)
                }
            }
        }
        .padding(12)
        .frame(width: 370, alignment: .leading)
        .background(
            RoundedRectangle(cornerRadius: 12)
                .fill(Color(nsColor: .controlBackgroundColor))
                .overlay(
                    RoundedRectangle(cornerRadius: 12)
                        .strokeBorder(isSelected ? Color.accentColor.opacity(0.6) : Color.secondary.opacity(0.2), lineWidth: isSelected ? 1.5 : 1)
                )
        )
        .contentShape(Rectangle())
        .onTapGesture {
            selectedAccountId = acc.id
        }
    }

    @ViewBuilder
    private func modelsListView(account: AccountInfo) -> some View {
        List(filteredModels) { model in
            let testKey = "\(account.id):\(model.id)"
            let isTesting = state.testingKeys.contains(testKey)
            let testRes = state.testResults[testKey]

            HStack(spacing: 12) {
                Circle()
                    .fill(model.status == "ok" ? Color.green : (model.status == "unavailable" ? Color.red : (model.status == "transient" ? Color.orange : Color.secondary)))
                    .frame(width: 8, height: 8)
                    .help(model.statusText)
                VStack(alignment: .leading, spacing: 3) {
                    HStack(spacing: 6) {
                        Text(model.id)
                            .font(.system(.body, design: .monospaced).weight(.medium))
                            .textSelection(.enabled)
                        if model.name != model.id {
                            Text(model.name)
                                .font(.caption)
                                .foregroundStyle(.secondary)
                        }
                        if model.category == "image" {
                            badge("生图", color: .pink)
                        } else if model.category == "video" {
                            badge("视频", color: .orange)
                        }
                        if model.supportsImages && model.category == "chat" {
                            badge("视觉", color: .blue)
                        }
                        if model.supportsReasoning {
                            badge("思考", color: .purple)
                        }
                        if model.supportsTools {
                            badge("工具", color: .teal)
                        }
                    }

                    if let desc = model.description, !desc.isEmpty {
                        Text(desc)
                            .font(.caption2)
                            .foregroundStyle(.secondary)
                            .lineLimit(1)
                    }
                    Text(model.statusText)
                        .font(.caption2)
                        .foregroundStyle(model.status == "ok" ? .green : (model.status == "unavailable" ? .red : .secondary))

                    if let tr = testRes {
                        HStack(spacing: 6) {
                            Image(systemName: tr.ok ? "checkmark.circle.fill" : "xmark.circle.fill")
                                .foregroundStyle(tr.ok ? .green : .red)
                                .font(.caption2)
                            if tr.ok {
                                Text("通过 · \(tr.latencyMs ?? 0)ms · \(tr.reply ?? "OK")")
                                    .font(.caption2)
                                    .foregroundStyle(.green)
                                    .lineLimit(1)
                            } else {
                                Text(tr.error ?? "失败")
                                    .font(.caption2)
                                    .foregroundStyle(.red)
                                    .lineLimit(1)
                            }
                        }
                    }
                }

                Spacer()

                Text(model.formattedCredits)
                    .font(.caption.monospacedDigit())
                    .padding(.horizontal, 7)
                    .padding(.vertical, 2)
                    .background(model.free ? Color.green.opacity(0.15) : Color.secondary.opacity(0.12), in: Capsule())
                    .foregroundStyle(model.free ? .green : .secondary)

                Text(model.formattedContext)
                    .font(.caption.monospacedDigit())
                    .foregroundStyle(.secondary)
                    .frame(width: 46, alignment: .trailing)

                Button {
                    NSPasteboard.general.clearContents()
                    NSPasteboard.general.setString(model.id, forType: .string)
                    state.flashBanner("已复制模型 ID: \(model.id)", isError: false)
                } label: {
                    Image(systemName: "doc.on.doc")
                }
                .buttonStyle(.borderless)
                .help("复制模型 ID")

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
                    .buttonStyle(.bordered)
                    .controlSize(.small)
                    .disabled(isTesting)
                    .frame(width: 56)
                } else {
                    Spacer().frame(width: 56)
                }
            }
            .padding(.vertical, 3)
        }
        .listStyle(.inset(alternatesRowBackgrounds: true))
        .clipShape(RoundedRectangle(cornerRadius: 10))
    }

    @ViewBuilder
    private func badge(_ text: String, color: Color) -> some View {
        Text(text)
            .font(.system(size: 10, weight: .medium))
            .padding(.horizontal, 5)
            .padding(.vertical, 1)
            .background(color.opacity(0.14), in: RoundedRectangle(cornerRadius: 4))
            .foregroundStyle(color)
    }

    private var oauthSheet: some View {
        VStack(alignment: .leading, spacing: 16) {
            HStack {
                Text("添加 \(titleText) 账号")
                    .font(.title3.weight(.semibold))
                Spacer()
                Button("关闭") {
                    state.cancelOAuth()
                    showAddSheet = false
                }
            }

            // Each product is bound to exactly one site: WorkBuddy and QwenWork are
            // domestic, WorkBuddy AI is the international one. No user choice.
            HStack(spacing: 8) {
                Text("站点区域")
                Text(product == "workbuddy" ? "国内站（workbuddy.cn）"
                    : (product == "qwenwork" ? "国内站（qwenwork.cn）" : "国际站（workbuddy.ai）"))
                    .fontWeight(.medium)
                Spacer()
            }
            .font(.callout)
            .foregroundStyle(.secondary)

            TextField("账号备注名称（可选，留空自动读取昵称）", text: $customLabel)
                .textFieldStyle(.roundedBorder)
                .disabled(state.oauthInProgress)

            if !state.oauthStatusText.isEmpty {
                HStack(spacing: 8) {
                    if state.oauthInProgress {
                        ProgressView().controlSize(.small)
                    }
                    Text(state.oauthStatusText)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
            }

            if let authURL = state.oauthAuthURL, let u = URL(string: authURL) {
                HStack(spacing: 10) {
                    Button("重新打开登录页") {
                        NSWorkspace.shared.open(u)
                    }
                    .buttonStyle(.bordered)
                    Button("复制登录链接") {
                        NSPasteboard.general.clearContents()
                        NSPasteboard.general.setString(authURL, forType: .string)
                        state.flashBanner("已复制登录链接", isError: false)
                    }
                    .buttonStyle(.bordered)
                }
            }

            Spacer()

            HStack {
                Spacer()
                if state.oauthInProgress {
                    Button("取消等待") {
                        state.cancelOAuth()
                    }
                    .buttonStyle(.bordered)
                } else {
                    Button("开始浏览器扫码登录") {
                        Task {
                            await state.startOAuth(product: product, site: selectedSite, label: customLabel)
                        }
                    }
                    .buttonStyle(.borderedProminent)
                }
            }
        }
        .padding(22)
        .frame(width: 440, height: 250)
        .onAppear {
            selectedSite = product == "workbuddy" || product == "qwenwork" ? "domestic" : "global"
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
