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

    private enum Page: String, CaseIterable {
        case home = "运行概览", stats = "调用统计", records = "调用记录"
    }
    @State private var page: Page = .home
    @State private var period = "today"
    @State private var showAllIssues = false

    var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 16) {
                Text("网关概览").font(.system(size: 19, weight: .semibold))
                BGSegmentedControl(options: Page.allCases.map { .init(value: $0, title: $0.rawValue) }, selection: $page)
                Spacer(minLength: 0)
                if let st = state.status {
                    Text("代理地址").font(.system(size: 12)).foregroundStyle(BGTheme.textSecondary)
                    BGCopyButton(text: "http://\(st.config.host):\(st.config.port)", toast: "已复制本机代理地址")
                }
            }.padding(.horizontal, 18).padding(.vertical, 14)
            ScrollView {
                VStack(alignment: .leading, spacing: 12) {
                    if state.isSlowLoading { BGSlowLoadHint() }
                    if !state.globalSearchQuery.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                        globalSearchSection
                    }
                    if page == .home {
                        actionRequiredCard
                        UsageDashboard(span: "today", overview: true)
                    } else {
                        HStack {
                            Text("时间范围").font(.system(size: 12)).foregroundStyle(BGTheme.textSecondary)
                            Spacer()
                            BGSegmentedControl(options: UsageDashboard.periods, selection: $period)
                        }
                        if page == .stats {
                            UsageDashboard(span: period, overview: false)
                        } else {
                            RecentCalls(period: period).id(period)
                        }
                    }
                }.padding(.horizontal, 18).padding(.bottom, 16)
            }.id(page)
        }
        .background(BGTheme.canvas)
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
    private var actionRequiredCard: some View {
        let issues = actionItems
        if !issues.isEmpty {
            BGCard(padding: 10, accentBorder: BGTheme.danger.opacity(0.32)) {
                VStack(alignment: .leading, spacing: 12) {
                    HStack {
                        Label("待处理提醒", systemImage: "exclamationmark.triangle.fill")
                            .font(.system(size: 14, weight: .semibold))
                            .foregroundStyle(BGTheme.danger)
                        Spacer()
                        if issues.count > 1 {
                            Button(showAllIssues ? "收起" : "查看全部（\(issues.count)）") { showAllIssues.toggle() }
                                .buttonStyle(.link)
                        }
                    }
                    VStack(spacing: 8) {
                        ForEach(issues.prefix(showAllIssues ? issues.count : 1)) { item in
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
