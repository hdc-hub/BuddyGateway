import SwiftUI

struct MainWindowView: View {
    @EnvironmentObject var state: AppState
    @FocusState private var searchFocused: Bool

    var body: some View {
        VStack(spacing: 0) {
            topBar
            Rectangle().fill(BGTheme.border).frame(height: 1)

            HStack(spacing: 0) {
                sidebarView
                Rectangle().fill(BGTheme.border).frame(width: 1)
                detailArea
            }
        }
        .background(BGTheme.canvas)
        .onChange(of: state.selectedTab) { _, newTab in
            state.onTabChanged(newTab)
        }
        .background(keyboardShortcuts)
    }

    // MARK: - Top Bar

    private var topBar: some View {
        HStack(spacing: 12) {
            HStack(spacing: 8) {
                Button {
                    withAnimation(.easeOut(duration: 0.18)) {
                        state.toggleSidebar()
                    }
                } label: {
                    Image(systemName: "sidebar.left")
                        .font(.system(size: 13, weight: .medium))
                }
                .buttonStyle(BGButtonStyle(variant: .ghost, size: .sm))
                .help("收起/展开侧边栏 (⌘B)")

                HStack(spacing: 6) {
                    RoundedRectangle(cornerRadius: 6, style: .continuous)
                        .fill(BGTheme.primarySoft)
                        .frame(width: 24, height: 24)
                        .overlay(
                            Image(systemName: "bolt.horizontal.fill")
                                .font(.system(size: 12, weight: .semibold))
                                .foregroundStyle(BGTheme.primary)
                        )
                    Text("BuddyGateway")
                        .font(.system(size: 13, weight: .semibold))
                        .foregroundStyle(BGTheme.textPrimary)
                }

                Menu {
                    ForEach(SidebarItem.allCases) { item in
                        Button {
                            state.selectTab(item)
                        } label: {
                            Label(item.rawValue, systemImage: item.icon)
                        }
                    }
                } label: {
                    HStack(spacing: 4) {
                        Text(state.selectedTab.rawValue)
                            .font(.system(size: 12, weight: .medium))
                        Image(systemName: "chevron.down")
                            .font(.system(size: 9, weight: .semibold))
                    }
                    .foregroundStyle(BGTheme.textSecondary)
                    .padding(.horizontal, 8)
                    .frame(height: 26)
                    .background(BGTheme.surfaceSunken, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
                    .overlay(RoundedRectangle(cornerRadius: 6, style: .continuous).strokeBorder(BGTheme.border, lineWidth: 1))
                }
                .menuStyle(.borderlessButton)
                .fixedSize()
                .help("快速切换页面")
            }

            Spacer(minLength: 8)

            // Global search bar
            HStack(spacing: 6) {
                Image(systemName: "magnifyingglass")
                    .font(.system(size: 12))
                    .foregroundStyle(BGTheme.textTertiary)
                TextField("搜索模型、日志或渠道... (⌘F)", text: $state.globalSearchQuery)
                    .textFieldStyle(.plain)
                    .font(.system(size: 12))
                    .focused($searchFocused)
                if !state.globalSearchQuery.isEmpty {
                    Button {
                        state.globalSearchQuery = ""
                    } label: {
                        Image(systemName: "xmark.circle.fill")
                            .font(.system(size: 12))
                            .foregroundStyle(BGTheme.textTertiary)
                    }
                    .buttonStyle(.plain)
                }
            }
            .padding(.horizontal, 10)
            .frame(maxWidth: 340)
            .frame(height: 28)
            .background(BGTheme.surfaceSunken, in: RoundedRectangle(cornerRadius: 7, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 7, style: .continuous)
                    .strokeBorder(searchFocused ? BGTheme.primary.opacity(0.6) : BGTheme.border, lineWidth: 1)
            )

            Spacer(minLength: 8)

            HStack(spacing: 8) {
                BGRunPill(
                    running: state.status?.running == true,
                    coreConnected: state.coreConnected,
                    action: { Task { await state.toggleProxy() } }
                )

                Button {
                    Task { await state.refreshAll(manual: true) }
                } label: {
                    if state.isRefreshing {
                        ProgressView().controlSize(.small)
                    } else {
                        Image(systemName: "arrow.clockwise")
                            .font(.system(size: 12, weight: .medium))
                    }
                }
                .buttonStyle(BGButtonStyle(variant: .outline, size: .sm))
                .disabled(state.isRefreshing)
                .help("立即刷新全部状态 (⌘R)")

                Menu {
                    ForEach(ThemePreference.allCases) { option in
                        Button {
                            state.setTheme(option)
                        } label: {
                            HStack {
                                Text(option.rawValue)
                                if state.theme == option {
                                    Image(systemName: "checkmark")
                                }
                            }
                        }
                    }
                } label: {
                    Image(systemName: themeIcon)
                        .font(.system(size: 12, weight: .medium))
                        .foregroundStyle(BGTheme.textSecondary)
                        .frame(width: 28, height: 28)
                        .background(BGTheme.surface, in: RoundedRectangle(cornerRadius: 7, style: .continuous))
                        .overlay(RoundedRectangle(cornerRadius: 7, style: .continuous).strokeBorder(BGTheme.border, lineWidth: 1))
                }
                .menuStyle(.borderlessButton)
                .fixedSize()
                .help("切换外观主题")

                Button {
                    state.selectTab(.setup)
                } label: {
                    Image(systemName: "gearshape")
                        .font(.system(size: 12, weight: .medium))
                }
                .buttonStyle(BGButtonStyle(variant: state.selectedTab == .setup ? .primary : .outline, size: .sm))
                .help("客户端接入与网关设置")
            }
        }
        .padding(.horizontal, 14)
        .frame(height: 48)
        .background(BGTheme.surface)
    }

    private var themeIcon: String {
        switch state.theme {
        case .system: return "circle.lefthalf.filled"
        case .light: return "sun.max"
        case .dark: return "moon"
        }
    }

    // MARK: - Collapsible Sidebar

    private var sidebarView: some View {
        let collapsed = state.sidebarCollapsed
        return VStack(alignment: .leading, spacing: 0) {
            ScrollView {
                VStack(alignment: .leading, spacing: 14) {
                    VStack(alignment: .leading, spacing: 4) {
                        sidebarItemButton(
                            .overview,
                            badgeCount: state.attentionCount > 0 ? state.attentionCount : nil,
                            badgeDanger: state.attentionCount > 0,
                            statusDot: nil,
                            accent: BGTheme.primary
                        )
                    }

                    sidebarSection(title: "账号渠道") {
                        sidebarItemButton(
                            .workbuddy,
                            badgeCount: state.status?.workbuddyModels,
                            badgeDanger: false,
                            statusDot: channelDotColor(state.workbuddyAccounts),
                            accent: BGTheme.channelColor("workbuddy")
                        )
                        sidebarItemButton(
                            .codebuddy,
                            badgeCount: state.status?.codebuddyModels,
                            badgeDanger: false,
                            statusDot: channelDotColor(state.codebuddyAccounts),
                            accent: BGTheme.channelColor("codebuddy")
                        )
                        sidebarItemButton(
                            .qwenwork,
                            badgeCount: state.status?.qwenworkModels,
                            badgeDanger: false,
                            statusDot: channelDotColor(state.qwenworkAccounts),
                            accent: BGTheme.channelColor("qwenwork")
                        )
                    }

                    sidebarSection(title: "网关管理") {
                        sidebarItemButton(
                            .routing,
                            badgeCount: state.status?.mergedModels,
                            badgeDanger: false,
                            statusDot: nil,
                            accent: BGTheme.primary
                        )
                        sidebarItemButton(
                            .setup,
                            badgeCount: nil,
                            badgeDanger: false,
                            statusDot: nil,
                            accent: BGTheme.textSecondary
                        )
                        sidebarItemButton(
                            .logs,
                            badgeCount: state.logs.isEmpty ? nil : state.logs.count,
                            badgeDanger: false,
                            statusDot: nil,
                            accent: BGTheme.textSecondary
                        )
                    }
                }
                .padding(.horizontal, collapsed ? 8 : 10)
                .padding(.vertical, 12)
            }

            Rectangle().fill(BGTheme.border).frame(height: 1)

            sidebarFooter
        }
        .frame(width: collapsed ? 60 : 216)
        .background(BGTheme.sidebar)
    }

    @ViewBuilder
    private func sidebarSection<Content: View>(title: String, @ViewBuilder content: () -> Content) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            if !state.sidebarCollapsed {
                Text(title)
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(BGTheme.textTertiary)
                    .padding(.horizontal, 10)
                    .padding(.bottom, 2)
            } else {
                Rectangle()
                    .fill(BGTheme.border)
                    .frame(height: 1)
                    .padding(.horizontal, 8)
                    .padding(.vertical, 2)
            }
            content()
        }
    }

    @ViewBuilder
    private func sidebarItemButton(
        _ item: SidebarItem,
        badgeCount: Int?,
        badgeDanger: Bool,
        statusDot: Color?,
        accent: Color
    ) -> some View {
        let isSelected = state.selectedTab == item
        let collapsed = state.sidebarCollapsed

        Button {
            state.selectTab(item)
        } label: {
            HStack(spacing: 9) {
                Image(systemName: item.icon)
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(isSelected ? accent : BGTheme.textSecondary)
                    .frame(width: 20)

                if !collapsed {
                    Text(item.rawValue)
                        .font(.system(size: 13, weight: isSelected ? .semibold : .medium))
                        .foregroundStyle(isSelected ? BGTheme.textPrimary : BGTheme.textSecondary)
                        .lineLimit(1)

                    Spacer(minLength: 4)

                    if let statusDot {
                        Circle()
                            .fill(statusDot)
                            .frame(width: 6, height: 6)
                    }

                    if let c = badgeCount, c > 0 {
                        Text("\(c)")
                            .font(.system(size: 10, weight: .semibold, design: .monospaced))
                            .padding(.horizontal, 6)
                            .frame(height: 18)
                            .foregroundStyle(badgeDanger ? BGTheme.danger : BGTheme.textSecondary)
                            .background(
                                badgeDanger ? BGTheme.danger.opacity(0.14) : BGTheme.surface,
                                in: Capsule()
                            )
                    }
                }
            }
            .padding(.horizontal, collapsed ? 0 : 10)
            .frame(maxWidth: .infinity, minHeight: 34, alignment: collapsed ? .center : .leading)
            .background(
                RoundedRectangle(cornerRadius: 8, style: .continuous)
                    .fill(isSelected ? BGTheme.surface : Color.clear)
            )
            .overlay(
                RoundedRectangle(cornerRadius: 8, style: .continuous)
                    .strokeBorder(isSelected ? BGTheme.border : Color.clear, lineWidth: 1)
            )
        }
        .buttonStyle(.plain)
        .help(item.rawValue)
    }

    private var sidebarFooter: some View {
        Group {
            if state.sidebarCollapsed {
                HStack {
                    Spacer()
                    Circle()
                        .fill(state.coreConnected && state.status?.running == true ? BGTheme.success : BGTheme.warning)
                        .frame(width: 8, height: 8)
                    Spacer()
                }
                .frame(height: 40)
                .help(state.status.map { "\($0.config.host):\($0.config.port) · \(Int($0.memoryMB.rounded())) MB" } ?? "正在连接内核")
            } else {
                VStack(alignment: .leading, spacing: 3) {
                    if let st = state.status {
                        HStack {
                            Text("\(st.config.host):\(st.config.port)")
                                .font(.system(size: 11, design: .monospaced))
                                .foregroundStyle(BGTheme.textSecondary)
                            Spacer()
                            Text("\(Int(st.memoryMB.rounded())) MB")
                                .font(.system(size: 11, design: .monospaced))
                                .foregroundStyle(BGTheme.textTertiary)
                        }
                        Text("\(st.totalRequests) 请求 · 运行 \(st.formattedUptime)")
                            .font(.system(size: 10))
                            .foregroundStyle(BGTheme.textTertiary)
                    } else {
                        Text("正在连接内核...")
                            .font(.system(size: 11))
                            .foregroundStyle(BGTheme.textTertiary)
                    }
                }
                .padding(.horizontal, 12)
                .padding(.vertical, 10)
            }
        }
    }

    private func channelDotColor(_ accounts: [AccountInfo]) -> Color? {
        let enabled = accounts.filter { $0.enabled }
        if enabled.isEmpty { return nil }
        if enabled.contains(where: { $0.needsRelogin || $0.isExhausted }) {
            return BGTheme.danger
        }
        return BGTheme.success
    }

    // MARK: - Detail Area

    private var detailArea: some View {
        ZStack(alignment: .bottom) {
            Group {
                switch state.selectedTab {
                case .overview:
                    OverviewView()
                case .workbuddy:
                    ChannelView(product: "workbuddy")
                case .codebuddy:
                    ChannelView(product: "codebuddy")
                case .qwenwork:
                    ChannelView(product: "qwenwork")
                case .routing:
                    RoutingView()
                case .setup:
                    SetupView()
                case .logs:
                    LogsView()
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)

            if let msg = state.bannerMessage {
                HStack(spacing: 8) {
                    Image(systemName: state.isBannerError ? "exclamationmark.triangle.fill" : "checkmark.circle.fill")
                        .foregroundStyle(state.isBannerError ? BGTheme.danger : BGTheme.success)
                    Text(msg)
                        .font(.system(size: 12, weight: .medium))
                        .foregroundStyle(BGTheme.textPrimary)
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 9)
                .background(BGTheme.surface, in: Capsule())
                .overlay(Capsule().strokeBorder(BGTheme.borderStrong, lineWidth: 1))
                .shadow(color: Color.black.opacity(0.14), radius: 10, y: 4)
                .padding(.bottom, 16)
                .transition(.move(edge: .bottom).combined(with: .opacity))
            }
        }
        .animation(.easeInOut(duration: 0.2), value: state.bannerMessage)
    }

    // Hidden shortcut buttons for Cmd+F, Cmd+K, Cmd+B, Cmd+R
    private var keyboardShortcuts: some View {
        Group {
            Button("") { searchFocused = true }
                .keyboardShortcut("f", modifiers: .command)
            Button("") { searchFocused = true }
                .keyboardShortcut("k", modifiers: .command)
            Button("") {
                withAnimation(.easeOut(duration: 0.18)) {
                    state.toggleSidebar()
                }
            }
            .keyboardShortcut("b", modifiers: .command)
            Button("") {
                Task { await state.refreshAll(manual: true) }
            }
            .keyboardShortcut("r", modifiers: .command)
        }
        .frame(width: 0, height: 0)
        .opacity(0)
    }
}
