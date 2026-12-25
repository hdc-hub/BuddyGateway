import SwiftUI

struct MainWindowView: View {
    @EnvironmentObject var state: AppState

    var body: some View {
        NavigationSplitView {
            VStack(spacing: 0) {
                // Service Status Card
                VStack(alignment: .leading, spacing: 6) {
                    HStack(spacing: 6) {
                        Circle()
                            .fill(state.status?.running == true ? Color.green : Color.orange)
                            .frame(width: 8, height: 8)
                        Text(state.status?.running == true ? "服务运行中" : (state.coreConnected ? "服务已停止" : "正在连接内核..."))
                            .font(.subheadline.weight(.semibold))
                        Spacer()
                        Button {
                            Task { await state.toggleProxy() }
                        } label: {
                            Image(systemName: state.status?.running == true ? "stop.circle" : "play.circle")
                                .font(.title3)
                        }
                        .buttonStyle(.plain)
                        .help(state.status?.running == true ? "停止代理服务" : "启动代理服务")
                    }
                    if let cfg = state.status?.config {
                        Text("\(cfg.host):\(cfg.port)")
                            .font(.system(.caption, design: .monospaced))
                            .foregroundStyle(.secondary)
                    }
                    if let st = state.status {
                        HStack(spacing: 10) {
                            Text(String(format: "内核 %.0f MB", st.memoryMB))
                            Text("·")
                            Text("\(st.totalRequests) 次请求")
                        }
                        .font(.caption2)
                        .foregroundStyle(.tertiary)
                        .monospacedDigit()
                    }
                }
                .padding(12)
                .background(.quaternary.opacity(0.4), in: RoundedRectangle(cornerRadius: 10))
                .padding(.horizontal, 10)
                .padding(.top, 10)
                .padding(.bottom, 6)

                List(selection: $state.selectedTab) {
                    Section("账号与模型") {
                        sidebarRow(.overview, count: nil, active: false, accent: .green)
                        sidebarRow(.workbuddy, count: state.status?.workbuddyModels ?? 0, active: (state.status?.workbuddyAccounts ?? 0) > 0, accent: .blue)
                        sidebarRow(.codebuddy, count: state.status?.codebuddyModels ?? 0, active: (state.status?.codebuddyAccounts ?? 0) > 0, accent: .purple)
                        sidebarRow(.qwenwork, count: state.status?.qwenworkModels ?? 0, active: (state.status?.qwenworkAccounts ?? 0) > 0, accent: .mint)
                    }
                    Section("网关管理") {
                        sidebarRow(.routing, count: state.status?.mergedModels ?? 0, active: false, accent: .teal)
                        sidebarRow(.setup, count: nil, active: false, accent: .gray)
                        sidebarRow(.logs, count: state.logs.isEmpty ? nil : state.logs.count, active: false, accent: .gray)
                    }
                }
                .listStyle(.sidebar)

                Divider()

                HStack {
                    Toggle("启动偏好（仅记本地，不写系统目录）", isOn: Binding(
                        get: { state.launchAtLogin },
                        set: { state.setLaunchAtLogin($0) }
                    ))
                    .toggleStyle(.checkbox)
                    .font(.caption)
                    .help("按约束不在 ~/Library/LaunchAgents 写入任何文件；此开关只把偏好保存在工作目录内")
                    Spacer()
                    Button {
                        Task { await state.refreshAll(manual: true) }
                    } label: {
                        Image(systemName: "arrow.clockwise")
                            .font(.caption)
                    }
                    .buttonStyle(.plain)
                    .help("立即刷新全部状态")
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 10)
            }
            .navigationSplitViewColumnWidth(min: 205, ideal: 220, max: 250)
        } detail: {
            ZStack(alignment: .bottom) {
                Group {
                    switch state.selectedTab {
                    case .overview:
                        ChannelView(product: "workbuddy")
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
                            .foregroundStyle(state.isBannerError ? .red : .green)
                        Text(msg)
                            .font(.subheadline)
                    }
                    .padding(.horizontal, 14)
                    .padding(.vertical, 8)
                    .background(.regularMaterial, in: Capsule())
                    .shadow(radius: 6, y: 2)
                    .padding(.bottom, 14)
                    .transition(.move(edge: .bottom).combined(with: .opacity))
                }
            }
            .animation(.easeInOut(duration: 0.2), value: state.bannerMessage)
            .onChange(of: state.selectedTab) { _, newTab in
                state.onTabChanged(newTab)
            }
        }
    }

    @ViewBuilder
    private func sidebarRow(_ item: SidebarItem, count: Int?, active: Bool, accent: Color) -> some View {
        HStack(spacing: 8) {
            Image(systemName: item.icon)
                .foregroundStyle(active ? accent : .secondary)
                .frame(width: 18)
            Text(item.rawValue)
            Spacer()
            if active {
                Circle()
                    .fill(Color.green)
                    .frame(width: 6, height: 6)
            }
            if let c = count, c > 0 {
                Text("\(c)")
                    .font(.caption2.monospacedDigit())
                    .padding(.horizontal, 6)
                    .padding(.vertical, 1)
                    .background(.quaternary, in: Capsule())
                    .foregroundStyle(.secondary)
            }
        }
        .tag(item)
    }
}
