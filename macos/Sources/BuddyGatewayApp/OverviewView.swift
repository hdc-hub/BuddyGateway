import SwiftUI

struct OverviewView: View {
    @EnvironmentObject var state: AppState

    private struct ActionItem: Identifiable {
        let id: String
        let title: String
        let subtitle: String
        let tone: BGBadgeTone
        let badge: String
        let buttonTitle: String
        let isDangerButton: Bool
        let action: () -> Void
    }

    private struct SearchMatch: Identifiable {
        let product: String
        let tab: SidebarItem
        let model: ModelView
        var id: String { "\(product):\(model.id)" }
    }

    private var totalChatModels: Int {
        guard let cm = state.channelModels else {
            let st = state.status
            return (st?.workbuddyModels ?? 0) + (st?.codebuddyModels ?? 0) + (st?.qwenworkModels ?? 0)
        }
        return cm.workbuddy.chatTotal + cm.workbuddyAi.chatTotal + cm.qwenwork.chatTotal
    }

    private var totalMediaModels: Int {
        guard let cm = state.channelModels else {
            let st = state.status
            return (st?.workbuddyMedia ?? 0) + (st?.codebuddyMedia ?? 0) + (st?.qwenworkMedia ?? 0)
        }
        return cm.workbuddy.mediaTotal + cm.workbuddyAi.mediaTotal + cm.qwenwork.mediaTotal
    }

    private var successRateText: String {
        guard let st = state.status, st.totalRequests > 0 else { return "暂无调用" }
        let pct = Double(st.successRequests) / Double(st.totalRequests) * 100.0
        let tokens = st.totalPromptTokens + st.totalOutputTokens
        return String(format: "成功率 %.0f%% · %@ tok", pct, formatTokenCount(tokens))
    }

    private var actionItems: [ActionItem] {
        var items: [ActionItem] = []

        if !state.coreConnected {
            items.append(ActionItem(
                id: "core-disconnected",
                title: "本地网关内核连接中断",
                subtitle: "正在等待 buddy-core 监听 admin.sock，可尝试立即刷新状态。",
                tone: .warning,
                badge: "未连接",
                buttonTitle: "重新连接",
                isDangerButton: false,
                action: { Task { await state.refreshAll(manual: true) } }
            ))
        } else if state.status?.running == false {
            items.append(ActionItem(
                id: "proxy-stopped",
                title: "HTTP 代理监听已暂停",
                subtitle: state.status?.lastError ?? "开启后 Claude Code / Codex 等工具即可接入本机端口。",
                tone: .warning,
                badge: "已停止",
                buttonTitle: "启动代理",
                isDangerButton: false,
                action: { Task { await state.toggleProxy() } }
            ))
        }

        for acc in state.accounts where acc.enabled {
            let productLabel = AppState.productLabel(acc.product)
            if acc.needsRelogin {
                items.append(ActionItem(
                    id: "relogin-\(acc.id)",
                    title: "\(productLabel) · \(acc.label)",
                    subtitle: "登录凭据已在上游失效（被吊销或 401），需重新扫码登录恢复。",
                    tone: .danger,
                    badge: "需重新登录",
                    buttonTitle: "去重新登录",
                    isDangerButton: true,
                    action: { state.requestRelogin(product: acc.product, label: acc.label) }
                ))
            } else if acc.isExhausted {
                items.append(ActionItem(
                    id: "exhausted-\(acc.id)",
                    title: "\(productLabel) · \(acc.label)",
                    subtitle: "当前账户积分为 0，请求会失败并触发客户端重试限流。",
                    tone: .danger,
                    badge: "额度耗尽",
                    buttonTitle: "查看渠道",
                    isDangerButton: false,
                    action: { state.selectTab(tabForProduct(acc.product)) }
                ))
            } else if acc.tokenExpiringSoon && !acc.hasRefreshToken {
                items.append(ActionItem(
                    id: "expiring-\(acc.id)",
                    title: "\(productLabel) · \(acc.label)",
                    subtitle: "Token 剩余 \(acc.tokenExpiryText)，且无 Refresh Token，建议提前刷新或重登。",
                    tone: .warning,
                    badge: "即将过期",
                    buttonTitle: "刷新账号",
                    isDangerButton: false,
                    action: { Task { await state.syncAccount(acc.id) } }
                ))
            }
        }
        return items
    }

    private var globalMatches: [SearchMatch] {
        let q = state.globalSearchQuery.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard !q.isEmpty, let cm = state.channelModels else { return [] }
        var out: [SearchMatch] = []
        let pairs: [(String, SidebarItem, ChannelModels)] = [
            ("workbuddy", .workbuddy, cm.workbuddy),
            ("codebuddy", .codebuddy, cm.workbuddyAi),
            ("qwenwork", .qwenwork, cm.qwenwork),
        ]
        for (prod, tab, group) in pairs {
            for m in group.chat + group.media {
                if m.id.lowercased().contains(q) || m.name.lowercased().contains(q) {
                    out.append(SearchMatch(product: prod, tab: tab, model: m))
                    if out.count >= 12 { return out }
                }
            }
        }
        return out
    }

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 18) {
                headerSection

                if state.isSlowLoading {
                    BGSlowLoadHint()
                }

                if !state.globalSearchQuery.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                    globalSearchSection
                }

                statsGrid
                actionRequiredCard
                channelsOverviewSection
            }
            .padding(20)
        }
        .background(BGTheme.canvas)
    }

    private var headerSection: some View {
        HStack(alignment: .center) {
            VStack(alignment: .leading, spacing: 4) {
                Text("网关总览")
                    .font(.system(size: 20, weight: .semibold))
                    .foregroundStyle(BGTheme.textPrimary)
                Text("三渠道账号健康、模型可用性与本机代理运行状态")
                    .font(.system(size: 12))
                    .foregroundStyle(BGTheme.textSecondary)
            }
            Spacer()
            Button {
                Task { await state.refreshAll(manual: true) }
            } label: {
                HStack(spacing: 6) {
                    if state.isRefreshing {
                        ProgressView().controlSize(.small)
                    } else {
                        Image(systemName: "arrow.clockwise")
                    }
                    Text("刷新状态")
                }
            }
            .buttonStyle(BGButtonStyle(variant: .outline, size: .sm))
            .disabled(state.isRefreshing)
        }
    }

    @ViewBuilder
    private var globalSearchSection: some View {
        BGCard(padding: 14, accentBorder: BGTheme.primary.opacity(0.45)) {
            VStack(alignment: .leading, spacing: 10) {
                HStack {
                    Label("全渠道模型搜索「\(state.globalSearchQuery)」", systemImage: "magnifyingglass")
                        .font(.system(size: 13, weight: .semibold))
                    Spacer()
                    BGBadge(text: "\(globalMatches.count) 匹配", tone: .primary)
                }

                if globalMatches.isEmpty {
                    Text("未在已登录渠道找到匹配的模型。")
                        .font(.system(size: 12))
                        .foregroundStyle(BGTheme.textSecondary)
                } else {
                    VStack(spacing: 6) {
                        ForEach(globalMatches) { item in
                            HStack(spacing: 10) {
                                BGBadge(
                                    text: AppState.productLabel(item.product),
                                    tone: .custom(BGTheme.channelColor(item.product))
                                )
                                Text(item.model.id)
                                    .font(.system(size: 12, weight: .medium, design: .monospaced))
                                    .textSelection(.enabled)
                                Spacer()
                                Text(item.model.formattedContext)
                                    .font(.system(size: 11, design: .monospaced))
                                    .foregroundStyle(BGTheme.textTertiary)
                                BGCopyButton(text: item.model.id, toast: "已复制模型 ID: \(item.model.id)")
                                Button("进入渠道") {
                                    state.selectTab(item.tab)
                                }
                                .buttonStyle(BGButtonStyle(variant: .ghost, size: .xs))
                            }
                            .padding(.horizontal, 8)
                            .padding(.vertical, 6)
                            .background(BGTheme.surfaceSunken, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                        }
                    }
                }
            }
        }
    }

    private var statsGrid: some View {
        LazyVGrid(columns: Array(repeating: GridItem(.flexible(), spacing: 12), count: 4), spacing: 12) {
            if state.isInitialLoading && state.status == nil {
                ForEach(0..<4, id: \.self) { _ in
                    BGCard(padding: 14) {
                        VStack(alignment: .leading, spacing: 10) {
                            BGSkeleton(height: 18)
                            BGSkeleton(height: 24)
                            BGSkeleton(height: 12)
                        }
                    }
                }
            } else {
                let enabledCount = state.accounts.filter { $0.enabled }.count
                let issueCount = state.accounts.filter { $0.enabled && ($0.needsRelogin || $0.isExhausted) }.count
                BGStatTile(
                    icon: "person.2.fill",
                    title: "已配置账号",
                    value: "\(state.accounts.count)",
                    hint: issueCount > 0 ? "已启用 \(enabledCount) · \(issueCount) 个需注意" : "已启用 \(enabledCount) · 全部正常",
                    tint: issueCount > 0 ? BGTheme.danger : BGTheme.primary,
                    statusDot: issueCount > 0 ? BGTheme.danger : BGTheme.success
                )

                BGStatTile(
                    icon: "cpu.fill",
                    title: "可用模型",
                    value: "\(totalChatModels + totalMediaModels)",
                    hint: "对话 \(totalChatModels) · 媒体 \(totalMediaModels)",
                    tint: BGTheme.channelColor("workbuddy")
                )

                BGStatTile(
                    icon: "waveform.path.ecg",
                    title: "累计请求",
                    value: "\(state.status?.totalRequests ?? 0)",
                    hint: successRateText,
                    tint: BGTheme.channelColor("codebuddy")
                )

                let running = state.status?.running == true && state.coreConnected
                BGStatTile(
                    icon: "network",
                    title: "本机代理",
                    value: !state.coreConnected ? "连接中" : (running ? "运行中" : "已停止"),
                    hint: state.status.map { "\($0.config.host):\($0.config.port) · \(Int($0.memoryMB.rounded())) MB · \($0.formattedUptime)" } ?? "等待内核启动",
                    tint: running ? BGTheme.success : BGTheme.warning,
                    statusDot: !state.coreConnected ? BGTheme.textTertiary : (running ? BGTheme.success : BGTheme.warning)
                )
            }
        }
    }

    private var actionRequiredCard: some View {
        BGCard(padding: 16, accentBorder: actionItems.isEmpty ? nil : BGTheme.danger.opacity(0.32)) {
            VStack(alignment: .leading, spacing: 12) {
                HStack {
                    Label("待处理提醒", systemImage: actionItems.isEmpty ? "checkmark.shield" : "exclamationmark.triangle.fill")
                        .font(.system(size: 14, weight: .semibold))
                        .foregroundStyle(actionItems.isEmpty ? BGTheme.textPrimary : BGTheme.danger)
                    Spacer()
                    if !actionItems.isEmpty {
                        BGBadge(text: "\(actionItems.count) 项待处理", tone: .danger)
                    } else {
                        BGBadge(text: "健康", tone: .success)
                    }
                }

                if actionItems.isEmpty {
                    BGEmptyState(
                        icon: "checkmark.circle",
                        title: "一切正常",
                        message: "所有已启用渠道与代理服务均处于可用状态，暂无需要处理的问题。",
                        iconTint: BGTheme.success
                    )
                } else {
                    VStack(spacing: 8) {
                        ForEach(actionItems) { item in
                            HStack(spacing: 12) {
                                VStack(alignment: .leading, spacing: 3) {
                                    HStack(spacing: 8) {
                                        Text(item.title)
                                            .font(.system(size: 13, weight: .semibold))
                                            .foregroundStyle(BGTheme.textPrimary)
                                        BGBadge(text: item.badge, tone: item.tone)
                                    }
                                    Text(item.subtitle)
                                        .font(.system(size: 12))
                                        .foregroundStyle(BGTheme.textSecondary)
                                }
                                Spacer()
                                Button(item.buttonTitle, action: item.action)
                                    .buttonStyle(BGButtonStyle(variant: item.isDangerButton ? .primary : .outline, size: .sm))
                            }
                            .padding(12)
                            .background(BGTheme.surfaceSunken, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
                        }
                    }
                }
            }
        }
    }

    private var channelsOverviewSection: some View {
        VStack(alignment: .leading, spacing: 10) {
            Text("三渠道状态")
                .font(.system(size: 14, weight: .semibold))
                .foregroundStyle(BGTheme.textPrimary)

            LazyVGrid(columns: Array(repeating: GridItem(.flexible(), spacing: 12), count: 3), spacing: 12) {
                channelSummaryCard(
                    product: "workbuddy",
                    tab: .workbuddy,
                    accounts: state.workbuddyAccounts,
                    models: state.channelModels?.workbuddy,
                    desc: "腾讯国内站 · 独立 API /workbuddy/v1"
                )
                channelSummaryCard(
                    product: "codebuddy",
                    tab: .codebuddy,
                    accounts: state.codebuddyAccounts,
                    models: state.channelModels?.workbuddyAi,
                    desc: "腾讯国际站 · 独立 API /workbuddy-ai/v1"
                )
                channelSummaryCard(
                    product: "qwenwork",
                    tab: .qwenwork,
                    accounts: state.qwenworkAccounts,
                    models: state.channelModels?.qwenwork,
                    desc: "阿里云千问办公 · 独立 API /qwenwork/v1"
                )
            }
        }
    }

    @ViewBuilder
    private func channelSummaryCard(
        product: String,
        tab: SidebarItem,
        accounts: [AccountInfo],
        models: ChannelModels?,
        desc: String
    ) -> some View {
        let color = BGTheme.channelColor(product)
        let hasIssue = accounts.contains { $0.enabled && ($0.needsRelogin || $0.isExhausted) }
        let enabledCount = accounts.filter { $0.enabled }.count
        let statusTone: BGBadgeTone = accounts.isEmpty ? .neutral : (hasIssue ? .danger : .success)
        let statusText = accounts.isEmpty ? "未登录" : (hasIssue ? "需关注" : "正常")

        Button {
            state.selectTab(tab)
        } label: {
            BGCard(padding: 14, accentBorder: hasIssue ? BGTheme.danger.opacity(0.35) : nil) {
                VStack(alignment: .leading, spacing: 12) {
                    HStack(spacing: 10) {
                        Image(systemName: BGTheme.channelIcon(product))
                            .font(.system(size: 14, weight: .semibold))
                            .foregroundStyle(color)
                            .frame(width: 30, height: 30)
                            .background(color.opacity(0.14), in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                        VStack(alignment: .leading, spacing: 2) {
                            Text(AppState.productLabel(product))
                                .font(.system(size: 14, weight: .semibold))
                                .foregroundStyle(BGTheme.textPrimary)
                            Text(desc)
                                .font(.system(size: 11))
                                .foregroundStyle(BGTheme.textTertiary)
                                .lineLimit(1)
                        }
                        Spacer()
                        BGBadge(text: statusText, tone: statusTone)
                    }

                    Divider().overlay(BGTheme.border)

                    HStack {
                        Label("\(enabledCount)/\(accounts.count) 账号", systemImage: "person.fill")
                        Spacer()
                        Label("\(models?.chatTotal ?? 0) 对话 · \(models?.mediaTotal ?? 0) 媒体", systemImage: "cube")
                    }
                    .font(.system(size: 11, weight: .medium))
                    .foregroundStyle(BGTheme.textSecondary)

                    HStack {
                        Text(creditsSummary(accounts))
                            .font(.system(size: 11))
                            .foregroundStyle(hasIssue ? BGTheme.danger : BGTheme.textTertiary)
                            .lineLimit(1)
                        Spacer()
                        HStack(spacing: 3) {
                            Text("管理")
                            Image(systemName: "chevron.right")
                        }
                        .font(.system(size: 11, weight: .medium))
                        .foregroundStyle(color)
                    }
                }
            }
        }
        .buttonStyle(.plain)
    }

    private func creditsSummary(_ accounts: [AccountInfo]) -> String {
        guard let first = accounts.first(where: { $0.enabled }) ?? accounts.first else {
            return "点击前往扫码登录"
        }
        if first.needsRelogin { return "登录已失效，需重新登录" }
        if first.isExhausted { return "积分已耗尽" }
        return "积分: \(first.credits.displayText)"
    }

    private func tabForProduct(_ product: String) -> SidebarItem {
        switch product {
        case "workbuddy": return .workbuddy
        case "codebuddy": return .codebuddy
        case "qwenwork": return .qwenwork
        default: return .overview
        }
    }

    private func formatTokenCount(_ count: Int64) -> String {
        if count >= 1_000_000 {
            return String(format: "%.1fM", Double(count) / 1_000_000.0)
        }
        if count >= 1_000 {
            return String(format: "%.1fK", Double(count) / 1_000.0)
        }
        return "\(count)"
    }
}
