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

    private var actionItems: [ActionItem] {
        var items: [ActionItem] = []

        if !state.coreConnected {
            items.append(ActionItem(
                id: "core-disconnected",
                title: "本地网关内核连接中断",
                subtitle: state.coreDiagnostic ?? "正在等待 buddy-core 监听 admin.sock，可尝试立即刷新状态。",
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
                    subtitle: "登录已失效或缺少可用凭据，请重新登录。",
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
                    subtitle: "该账号暂无可用积分，调度时会优先选择其他可用账号。",
                    tone: .danger,
                    badge: "额度耗尽",
                    buttonTitle: "查看渠道",
                    isDangerButton: false,
                    action: { state.selectTab(tabForProduct(acc.product)) }
                ))
            } else if acc.health == "stale" || acc.health == "cooldown" {
                let cooling = acc.health == "cooldown"
                items.append(ActionItem(
                    id: "health-\(acc.id)",
                    title: "\(productLabel) · \(acc.label)",
                    subtitle: cooling ? "账号暂时冷却，稍后将自动恢复调度。" : acc.refreshWarnings.joined(separator: "、"),
                    tone: .warning, badge: cooling ? "冷却中" : "待更新",
                    buttonTitle: "查看渠道", isDangerButton: false,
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
        var pairs: [(String, SidebarItem, ChannelModels)] = [
            ("workbuddy", .workbuddy, cm.workbuddy),
            ("codebuddy", .codebuddy, cm.workbuddyAi),
            ("qwenwork", .qwenwork, cm.qwenwork),
        ]
        if let qwi = cm.qwenworkIntl {
            pairs.append(("qwenwork-intl", .qwenworkIntl, qwi))
        }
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

                runtimeStatusCard
                actionRequiredCard
                UsageDashboard()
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
                Text("账号健康与本机代理运行状态")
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

    @ViewBuilder
    private var runtimeStatusCard: some View {
        if state.isInitialLoading && state.status == nil {
            BGCard(padding: 16) {
                HStack(spacing: 18) {
                    VStack(alignment: .leading, spacing: 10) {
                        BGSkeleton(height: 18)
                        BGSkeleton(height: 24)
                        BGSkeleton(height: 12)
                    }
                    Divider().frame(height: 58)
                    VStack(alignment: .leading, spacing: 10) {
                        BGSkeleton(height: 18)
                        BGSkeleton(height: 24)
                        BGSkeleton(height: 12)
                    }
                }
            }
        } else {
            BGCard(padding: 16) {
                ViewThatFits(in: .horizontal) {
                    HStack(alignment: .center, spacing: 18) {
                        accountsSummaryPane
                            .frame(maxWidth: .infinity, alignment: .leading)
                        Divider()
                            .overlay(BGTheme.border)
                            .frame(height: 64)
                        proxySummaryPane
                            .frame(maxWidth: .infinity, alignment: .leading)
                    }

                    VStack(alignment: .leading, spacing: 14) {
                        accountsSummaryPane
                        Divider().overlay(BGTheme.border)
                        proxySummaryPane
                    }
                }
            }
        }
    }

    private var accountsSummaryPane: some View {
        let enabledCount = state.accounts.filter { $0.enabled }.count
        let issueCount = state.accounts.filter { $0.enabled && ($0.needsRelogin || $0.isExhausted) }.count
        let tint = issueCount > 0 ? BGTheme.danger : BGTheme.primary
        let statusTone: BGBadgeTone = state.accounts.isEmpty ? .neutral : (issueCount > 0 ? .danger : .success)
        let statusText = state.accounts.isEmpty ? "未登录" : (issueCount > 0 ? "\(issueCount) 个需注意" : "全部正常")

        return VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 8) {
                Image(systemName: "person.2.fill")
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(tint)
                    .frame(width: 26, height: 26)
                    .background(tint.opacity(0.12), in: RoundedRectangle(cornerRadius: 7, style: .continuous))
                Text("已配置账号")
                    .font(.system(size: 12.5, weight: .semibold))
                    .foregroundStyle(BGTheme.textSecondary)
                BGBadge(text: statusText, tone: statusTone)
                Spacer()
            }

            HStack(alignment: .firstTextBaseline, spacing: 10) {
                Text("\(state.accounts.count)")
                    .font(.system(size: 24, weight: .semibold, design: .rounded))
                    .monospacedDigit()
                    .foregroundStyle(BGTheme.textPrimary)
                Text("已启用 \(enabledCount)")
                    .font(.system(size: 12))
                    .foregroundStyle(BGTheme.textSecondary)
                Spacer(minLength: 6)
                HStack(spacing: 6) {
                    channelAccountChip("workbuddy", label: "WB", tab: .workbuddy, accounts: state.workbuddyAccounts)
                    channelAccountChip("codebuddy", label: "AI", tab: .codebuddy, accounts: state.codebuddyAccounts)
                    channelAccountChip("qwenwork", label: "QW", tab: .qwenwork, accounts: state.qwenworkAccounts)
                    channelAccountChip("qwenwork-intl", label: "QWI", tab: .qwenworkIntl, accounts: state.qwenworkIntlAccounts)
                }
            }
        }
    }

    private func channelAccountChip(_ product: String, label: String, tab: SidebarItem, accounts: [AccountInfo]) -> some View {
        let enabled = accounts.filter { $0.enabled }.count
        let color = BGTheme.channelColor(product)
        return Button {
            state.selectTab(tab)
        } label: {
            HStack(spacing: 4) {
                Circle()
                    .fill(color)
                    .frame(width: 6, height: 6)
                Text("\(label) \(enabled)/\(accounts.count)")
                    .font(.system(size: 11, weight: .medium, design: .monospaced))
                    .foregroundStyle(BGTheme.textSecondary)
            }
            .padding(.horizontal, 7)
            .frame(height: 22)
            .background(BGTheme.surfaceSunken, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
            .overlay(RoundedRectangle(cornerRadius: 6, style: .continuous).strokeBorder(BGTheme.border, lineWidth: 1))
        }
        .buttonStyle(.plain)
        .help("进入 \(AppState.productLabel(product)) 渠道页")
    }

    private var proxySummaryPane: some View {
        let running = state.status?.running == true && state.coreConnected
        let tint = !state.coreConnected ? BGTheme.textTertiary : (running ? BGTheme.success : BGTheme.warning)
        let badgeTone: BGBadgeTone = !state.coreConnected ? .neutral : (running ? .success : .warning)
        let badgeText = !state.coreConnected ? "连接中" : (running ? "运行中" : "已停止")
        let addrText = state.status.map { "\($0.config.host):\($0.config.port)" } ?? "127.0.0.1:8787"

        return VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 8) {
                Image(systemName: "network")
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(tint)
                    .frame(width: 26, height: 26)
                    .background(tint.opacity(0.12), in: RoundedRectangle(cornerRadius: 7, style: .continuous))
                Text("本机代理")
                    .font(.system(size: 12.5, weight: .semibold))
                    .foregroundStyle(BGTheme.textSecondary)
                BGBadge(text: badgeText, tone: badgeTone)
                Spacer()
                Button(running ? "停止" : "启动") {
                    Task { await state.toggleProxy() }
                }
                .buttonStyle(BGButtonStyle(variant: running ? .outline : .primary, size: .xs))
                .disabled(!state.coreConnected)
            }

            HStack(alignment: .firstTextBaseline, spacing: 8) {
                Text(addrText)
                    .font(.system(size: 18, weight: .semibold, design: .monospaced))
                    .foregroundStyle(BGTheme.textPrimary)
                    .textSelection(.enabled)
                    .lineLimit(1)
                    .minimumScaleFactor(0.85)
                BGCopyButton(text: "http://\(addrText)", toast: "已复制本机代理地址")
                Spacer(minLength: 6)
                if let st = state.status {
                    Text("\(Int(st.memoryMB.rounded())) MB · 运行 \(st.formattedUptime)")
                        .font(.system(size: 11.5, design: .monospaced))
                        .foregroundStyle(BGTheme.textTertiary)
                        .lineLimit(1)
                } else {
                    Text("等待内核启动")
                        .font(.system(size: 11.5))
                        .foregroundStyle(BGTheme.textTertiary)
                }
            }
        }
    }

    @ViewBuilder
    private var actionRequiredCard: some View {
        if !actionItems.isEmpty {
            BGCard(padding: 16, accentBorder: BGTheme.danger.opacity(0.32)) {
                VStack(alignment: .leading, spacing: 12) {
                    HStack {
                        Label("待处理提醒", systemImage: "exclamationmark.triangle.fill")
                            .font(.system(size: 14, weight: .semibold))
                            .foregroundStyle(BGTheme.danger)
                        Spacer()
                        BGBadge(text: "\(actionItems.count) 项待处理", tone: .danger)
                    }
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

    private func tabForProduct(_ product: String) -> SidebarItem {
        switch product {
        case "workbuddy": return .workbuddy
        case "codebuddy": return .codebuddy
        case "qwenwork": return .qwenwork
        case "qwenwork-intl": return .qwenworkIntl
        default: return .overview
        }
    }
}
