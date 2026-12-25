import SwiftUI
import AppKit

// MARK: - Setup View

struct SetupView: View {
    @EnvironmentObject var state: AppState
    @State private var portText: String = "8787"

    private var cfg: GatewayConfig {
        state.status?.config ?? GatewayConfig(
            host: "127.0.0.1", port: 8787,
            workbuddyApiKey: "", workbuddyAiApiKey: "", qwenworkApiKey: "",
            requireApiKey: true, desensitize: true, routeOverrides: nil
        )
    }

    private var baseURL: String { "http://\(cfg.host):\(cfg.port)" }

    private var themeOptions: [BGSegmentedOption<ThemePreference>] {
        ThemePreference.allCases.map { BGSegmentedOption(value: $0, title: $0.rawValue) }
    }

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                VStack(alignment: .leading, spacing: 4) {
                    Text("客户端接入与网关设置")
                        .font(.system(size: 20, weight: .semibold))
                        .foregroundStyle(BGTheme.textPrimary)
                    Text("跨渠道的全局 /v1 入口已停用，仅保留三个独立渠道入口，各自使用独立 API Key。")
                        .font(.system(size: 12))
                        .foregroundStyle(BGTheme.warning)
                }

                // Core settings
                BGCard(padding: 16) {
                    VStack(alignment: .leading, spacing: 14) {
                        Text("基础配置")
                            .font(.system(size: 14, weight: .semibold))
                            .foregroundStyle(BGTheme.textPrimary)

                        HStack(spacing: 10) {
                            Text("监听端口")
                                .font(.system(size: 13))
                                .frame(width: 96, alignment: .leading)
                            TextField("8787", text: $portText)
                                .textFieldStyle(.roundedBorder)
                                .frame(width: 92)
                            Button("应用端口") {
                                if let p = Int(portText), p > 0, p <= 65535 {
                                    Task { await state.updateConfig(port: p) }
                                }
                            }
                            .buttonStyle(BGButtonStyle(variant: .outline, size: .sm))
                            Spacer()
                            BGBadge(text: "仅监听 127.0.0.1 本机", tone: .neutral)
                        }

                        HStack(spacing: 10) {
                            Text("外观主题")
                                .font(.system(size: 13))
                                .frame(width: 96, alignment: .leading)
                            BGSegmentedControl(
                                options: themeOptions,
                                selection: Binding(
                                    get: { state.theme },
                                    set: { state.setTheme($0) }
                                )
                            )
                            Spacer()
                        }

                        Divider().overlay(BGTheme.border)

                        Toggle("鉴权校验（要求请求头携带 Bearer / x-api-key）", isOn: Binding(
                            get: { cfg.requireApiKey },
                            set: { v in Task { await state.updateConfig(requireApiKey: v) } }
                        ))
                        .font(.system(size: 13))

                        Toggle("自动脱敏 Claude Code / Harness 系统模板（规避腾讯 11128 拦截）", isOn: Binding(
                            get: { cfg.desensitize },
                            set: { v in Task { await state.updateConfig(desensitize: v) } }
                        ))
                        .font(.system(size: 13))

                        Toggle("启动偏好（仅记在 BuddyGatewayData，不写入 ~/Library/LaunchAgents）", isOn: Binding(
                            get: { state.launchAtLogin },
                            set: { state.setLaunchAtLogin($0) }
                        ))
                        .font(.system(size: 13))
                    }
                }

                // Independent channel API cards
                ChannelSetupCard(
                    product: "workbuddy",
                    title: "WorkBuddy 独立 API",
                    baseURL: baseURL,
                    basePath: "/workbuddy/v1",
                    key: cfg.workbuddyApiKey,
                    rotateAction: { Task { await state.updateConfig(rotateWorkBuddyKey: true) } },
                    sampleModel: "glm-5.4",
                    fastModel: "minimax-m3.1-flash",
                    sampleImage: "hunyuan-image-alpha"
                )

                ChannelSetupCard(
                    product: "codebuddy",
                    title: "WorkBuddy AI 独立 API",
                    baseURL: baseURL,
                    basePath: "/workbuddy-ai/v1",
                    key: cfg.workbuddyAiApiKey,
                    rotateAction: { Task { await state.updateConfig(rotateWorkBuddyAIKey: true) } },
                    sampleModel: "gpt-5.6-sol",
                    fastModel: "gpt-5.6-luna",
                    sampleImage: "hy-image-3.5"
                )

                ChannelSetupCard(
                    product: "qwenwork",
                    title: "QwenWork 独立 API",
                    baseURL: baseURL,
                    basePath: "/qwenwork/v1",
                    key: cfg.qwenworkApiKey,
                    rotateAction: { Task { await state.updateConfig(rotateQwenworkKey: true) } },
                    sampleModel: "qwen4-max",
                    fastModel: "qwenwork-standard",
                    sampleImage: ""
                )
            }
            .padding(20)
        }
        .background(BGTheme.canvas)
        .onAppear { portText = "\(cfg.port)" }
        .onChange(of: cfg.port) { _, nv in portText = "\(nv)" }
    }
}

private struct ChannelSetupCard: View {
    let product: String
    let title: String
    let baseURL: String
    let basePath: String
    let key: String
    let rotateAction: () -> Void
    let sampleModel: String
    let fastModel: String
    let sampleImage: String

    @State private var snippetTab: String = "claude" // claude | codex | curl

    private var fullURL: String { "\(baseURL)\(basePath)" }
    private var rootURL: String { fullURL.components(separatedBy: "/v1").first ?? fullURL }

    private var tabOptions: [BGSegmentedOption<String>] {
        [
            BGSegmentedOption(value: "claude", title: "Claude Code"),
            BGSegmentedOption(value: "codex", title: "Codex CLI"),
            BGSegmentedOption(value: "curl", title: "通用接口"),
        ]
    }

    private var activeCode: String {
        switch snippetTab {
        case "codex":
            return """
            [model_providers.buddy]
            name = "BuddyGateway"
            base_url = "\(fullURL)"
            env_key = "BUDDY_API_KEY"
            wire_api = "responses"
            # export BUDDY_API_KEY="\(key)"
            """
        case "curl":
            return """
            # 对话 / 生图 / 搜索共用同一个 v1 地址，只需换路径
            BUDDY_BASE_URL="\(fullURL)"
            BUDDY_API_KEY="\(key)"

            curl -s "$BUDDY_BASE_URL/chat/completions" \\
              -H "Authorization: Bearer $BUDDY_API_KEY" \\
              -H "Content-Type: application/json" \\
              -d '{"model":"\(sampleModel)","messages":[{"role":"user","content":"你好"}]}'

            # 生图  $BUDDY_BASE_URL/images/generations  {"model":"\(sampleImage)","prompt":"一只橘猫"}
            # 搜索  $BUDDY_BASE_URL/search              {"query":"Go 1.26 release notes","max_results":5}
            """
        default:
            return """
            ANTHROPIC_BASE_URL=\(rootURL) \\
            ANTHROPIC_AUTH_TOKEN=\(key) \\
            ANTHROPIC_MODEL=\(sampleModel) \\
            ANTHROPIC_DEFAULT_HAIKU_MODEL=\(fastModel) \\
            ANTHROPIC_DEFAULT_SONNET_MODEL=\(sampleModel) \\
            ANTHROPIC_DEFAULT_OPUS_MODEL=\(sampleModel) \\
            claude

            # 注意：HAIKU 槽位供 auto 模式分类器/标题/压缩等快速调用使用，
            # 必须用低延迟非思考模型；不要填 hy4* 这类 onlyReasoning 模型，否则会超时重试。
            """
        }
    }

    var body: some View {
        let color = BGTheme.channelColor(product)
        BGCard(padding: 16) {
            VStack(alignment: .leading, spacing: 12) {
                HStack(spacing: 10) {
                    Image(systemName: BGTheme.channelIcon(product))
                        .font(.system(size: 13, weight: .semibold))
                        .foregroundStyle(color)
                        .frame(width: 28, height: 28)
                        .background(color.opacity(0.14), in: RoundedRectangle(cornerRadius: 7, style: .continuous))
                    Text(title)
                        .font(.system(size: 15, weight: .semibold))
                        .foregroundStyle(BGTheme.textPrimary)
                    Spacer()
                    Text(fullURL)
                        .font(.system(size: 12, design: .monospaced))
                        .foregroundStyle(BGTheme.textSecondary)
                        .textSelection(.enabled)
                    BGCopyButton(text: fullURL, toast: "已复制 \(title) Base URL")
                }

                HStack(spacing: 8) {
                    Text("独立 API Key")
                        .font(.system(size: 12))
                        .foregroundStyle(BGTheme.textSecondary)
                        .frame(width: 90, alignment: .leading)
                    Text(key.isEmpty ? "加载中..." : key)
                        .font(.system(size: 12, design: .monospaced))
                        .textSelection(.enabled)
                        .padding(.horizontal, 9)
                        .padding(.vertical, 5)
                        .background(BGTheme.surfaceSunken, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
                    BGCopyButton(text: key, toast: "已复制 \(title) API Key", label: "复制 Key")
                    Button("重置 Key", action: rotateAction)
                        .buttonStyle(BGButtonStyle(variant: .outline, size: .xs))
                    Spacer()
                }

                Divider().overlay(BGTheme.border)

                HStack {
                    BGSegmentedControl(options: tabOptions, selection: $snippetTab)
                    Spacer()
                    BGCopyButton(text: activeCode, toast: "已复制配置片段", label: "复制代码")
                }

                Text(activeCode)
                    .font(.system(size: 12, design: .monospaced))
                    .foregroundStyle(BGTheme.textPrimary)
                    .textSelection(.enabled)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(12)
                    .background(BGTheme.codeSurface, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                    .overlay(RoundedRectangle(cornerRadius: 8, style: .continuous).strokeBorder(BGTheme.border, lineWidth: 1))

                if snippetTab == "claude" {
                    Text("CC Switch 的「请求地址」填 \(rootURL)：不要带 /v1，也不要带末尾反斜杠或空格；CC Switch 会自动拼 /v1/models 与 /v1/messages。")
                        .font(.system(size: 11))
                        .foregroundStyle(BGTheme.textSecondary)
                        .textSelection(.enabled)
                }
            }
        }
    }
}

// MARK: - Logs View

struct LogsView: View {
    @EnvironmentObject var state: AppState
    @State private var statusFilter: String = "all" // all | non200 | 4xx | 5xx
    @State private var searchText: String = ""
    @State private var expandedLogIds: Set<String> = []

    private let dateFormatter: DateFormatter = {
        let df = DateFormatter()
        df.dateFormat = "HH:mm:ss"
        return df
    }()

    private var filterOptions: [BGSegmentedOption<String>] {
        [
            BGSegmentedOption(value: "all", title: "全部"),
            BGSegmentedOption(value: "non200", title: "非 200"),
            BGSegmentedOption(value: "4xx", title: "4xx"),
            BGSegmentedOption(value: "5xx", title: "5xx"),
        ]
    }

    private var effectiveQuery: String {
        let local = searchText.trimmingCharacters(in: .whitespacesAndNewlines)
        if !local.isEmpty { return local.lowercased() }
        return state.globalSearchQuery.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
    }

    private var filteredLogs: [LogEntry] {
        state.logs.filter { log in
            switch statusFilter {
            case "non200":
                if log.status >= 200 && log.status < 300 { return false }
            case "4xx":
                if log.status < 400 || log.status >= 500 { return false }
            case "5xx":
                if log.status < 500 { return false }
            default:
                break
            }

            let q = effectiveQuery
            if !q.isEmpty {
                let fields = [
                    log.model,
                    log.path,
                    log.protocolName,
                    log.product ?? "",
                    log.accountLabel ?? "",
                    log.error ?? "",
                    "\(log.status)"
                ]
                if !fields.contains(where: { $0.lowercased().contains(q) }) {
                    return false
                }
            }
            return true
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            // Header + toolbar
            HStack(alignment: .center) {
                VStack(alignment: .leading, spacing: 3) {
                    Text("最近请求日志")
                        .font(.system(size: 20, weight: .semibold))
                        .foregroundStyle(BGTheme.textPrimary)
                    Text("仅内存保留最近 200 条；点击任意一行可展开完整路径、耗时与错误细节。")
                        .font(.system(size: 12))
                        .foregroundStyle(BGTheme.textSecondary)
                }
                Spacer()
                BGBadge(text: "\(filteredLogs.count) / \(state.logs.count)", tone: .neutral)
            }

            HStack(spacing: 10) {
                BGSegmentedControl(options: filterOptions, selection: $statusFilter)

                HStack(spacing: 6) {
                    Image(systemName: "magnifyingglass")
                        .font(.system(size: 11))
                        .foregroundStyle(BGTheme.textTertiary)
                    TextField("搜索模型 / 路径 / 错误...", text: $searchText)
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
                .frame(width: 230, height: 28)
                .background(BGTheme.surface, in: RoundedRectangle(cornerRadius: 7, style: .continuous))
                .overlay(RoundedRectangle(cornerRadius: 7, style: .continuous).strokeBorder(BGTheme.border, lineWidth: 1))

                Spacer()

                Button {
                    Task { await state.fetchLogs(force: true) }
                } label: {
                    Label("刷新", systemImage: "arrow.clockwise")
                }
                .buttonStyle(BGButtonStyle(variant: .outline, size: .sm))

                Button {
                    Task { await state.clearLogs() }
                } label: {
                    Label("清空", systemImage: "trash")
                }
                .buttonStyle(BGButtonStyle(variant: .outline, size: .sm))
            }

            if filteredLogs.isEmpty {
                BGCard(padding: 12) {
                    BGEmptyState(
                        icon: "doc.text.magnifyingglass",
                        title: state.logs.isEmpty ? "暂无请求记录" : "没有匹配的日志",
                        message: state.logs.isEmpty
                            ? "当外部客户端发起调用时，请求记录会实时显示在这里。"
                            : "尝试切换上方状态筛选或清空搜索关键词。"
                    )
                }
                .frame(maxHeight: .infinity)
            } else {
                logsTable
            }
        }
        .padding(20)
        .background(BGTheme.canvas)
    }

    private var logsTable: some View {
        BGCard(padding: 0) {
            VStack(spacing: 0) {
                HStack(spacing: 10) {
                    Text("时间")
                        .frame(width: 66, alignment: .leading)
                    Text("状态")
                        .frame(width: 56, alignment: .center)
                    Text("协议")
                        .frame(width: 78, alignment: .center)
                    Text("模型 / 路径")
                        .frame(maxWidth: .infinity, alignment: .leading)
                    Text("渠道")
                        .frame(width: 96, alignment: .leading)
                    Text("Tokens")
                        .frame(width: 92, alignment: .trailing)
                    Text("耗时")
                        .frame(width: 66, alignment: .trailing)
                    Spacer().frame(width: 18)
                }
                .font(.system(size: 11, weight: .semibold))
                .foregroundStyle(BGTheme.textTertiary)
                .padding(.horizontal, 14)
                .padding(.vertical, 9)
                .background(BGTheme.surfaceSunken)

                Rectangle().fill(BGTheme.border).frame(height: 1)

                ScrollView {
                    LazyVStack(spacing: 0) {
                        ForEach(filteredLogs) { log in
                            logRow(log)
                            Rectangle().fill(BGTheme.border).frame(height: 1)
                        }
                    }
                }
            }
        }
        .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
    }

    @ViewBuilder
    private func logRow(_ log: LogEntry) -> some View {
        let isExpanded = expandedLogIds.contains(log.id)
        let isOK = log.status >= 200 && log.status < 300

        VStack(alignment: .leading, spacing: 0) {
            Button {
                withAnimation(.easeOut(duration: 0.14)) {
                    if isExpanded {
                        expandedLogIds.remove(log.id)
                    } else {
                        expandedLogIds.insert(log.id)
                    }
                }
            } label: {
                HStack(spacing: 10) {
                    Text(dateFormatter.string(from: Date(timeIntervalSince1970: Double(log.timestamp) / 1000.0)))
                        .font(.system(size: 11.5, design: .monospaced))
                        .foregroundStyle(BGTheme.textSecondary)
                        .frame(width: 66, alignment: .leading)

                    BGBadge(
                        text: "\(log.status)",
                        tone: isOK ? .success : (log.status >= 500 ? .danger : .warning)
                    )
                    .frame(width: 56, alignment: .center)

                    BGBadge(text: log.protocolName, tone: .neutral)
                        .frame(width: 78, alignment: .center)

                    VStack(alignment: .leading, spacing: 2) {
                        Text(log.model.isEmpty ? log.path : log.model)
                            .font(.system(size: 12, weight: .medium, design: .monospaced))
                            .foregroundStyle(BGTheme.textPrimary)
                            .lineLimit(1)
                        if let err = log.error, !err.isEmpty, !isExpanded {
                            Text(err)
                                .font(.system(size: 11))
                                .foregroundStyle(BGTheme.danger)
                                .lineLimit(1)
                        }
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)

                    Group {
                        if let prod = log.product, !prod.isEmpty {
                            BGBadge(
                                text: AppState.productLabel(prod),
                                tone: .custom(BGTheme.channelColor(prod))
                            )
                        } else {
                            Text("-")
                                .font(.system(size: 11))
                                .foregroundStyle(BGTheme.textTertiary)
                        }
                    }
                    .frame(width: 96, alignment: .leading)

                    Group {
                        if let inTok = log.promptTokens, let outTok = log.outputTokens, inTok + outTok > 0 {
                            Text("\(inTok)→\(outTok)")
                                .foregroundStyle(BGTheme.textSecondary)
                        } else {
                            Text("-")
                                .foregroundStyle(BGTheme.textTertiary)
                        }
                    }
                    .font(.system(size: 11, design: .monospaced))
                    .frame(width: 92, alignment: .trailing)

                    Text("\(log.latencyMs) ms")
                        .font(.system(size: 11.5, design: .monospaced))
                        .foregroundStyle(BGTheme.textSecondary)
                        .frame(width: 66, alignment: .trailing)

                    Image(systemName: isExpanded ? "chevron.down" : "chevron.right")
                        .font(.system(size: 10, weight: .semibold))
                        .foregroundStyle(BGTheme.textTertiary)
                        .frame(width: 18)
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 9)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)

            if isExpanded {
                expandedDetail(log)
            }
        }
    }

    @ViewBuilder
    private func expandedDetail(_ log: LogEntry) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 14) {
                Text("\(log.method) \(log.path)")
                    .font(.system(size: 11.5, design: .monospaced))
                    .foregroundStyle(BGTheme.textPrimary)
                    .textSelection(.enabled)
                if log.stream {
                    BGBadge(text: "流式 SSE", tone: .primary)
                }
                if let ttft = log.firstTokenMs {
                    Text("首字: \(ttft) ms")
                        .font(.system(size: 11, design: .monospaced))
                        .foregroundStyle(BGTheme.textSecondary)
                }
                if let acc = log.accountLabel ?? log.accountId, !acc.isEmpty {
                    Text("账号: \(acc)")
                        .font(.system(size: 11))
                        .foregroundStyle(BGTheme.textSecondary)
                }
                Spacer()
                BGCopyButton(text: formatLogDetail(log), toast: "已复制日志详情", label: "复制详情")
            }

            if let err = log.error, !err.isEmpty {
                Text(err)
                    .font(.system(size: 11.5, design: .monospaced))
                    .foregroundStyle(BGTheme.danger)
                    .textSelection(.enabled)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(10)
                    .background(BGTheme.danger.opacity(0.08), in: RoundedRectangle(cornerRadius: 7, style: .continuous))
            }
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 10)
        .background(BGTheme.surfaceSunken)
    }

    private func formatLogDetail(_ log: LogEntry) -> String {
        var lines: [String] = [
            "ID: \(log.id)",
            "Status: \(log.status)",
            "Method: \(log.method) \(log.path)",
            "Protocol: \(log.protocolName)",
            "Model: \(log.model)",
            "Stream: \(log.stream)",
            "Latency: \(log.latencyMs) ms",
        ]
        if let prod = log.product { lines.append("Product: \(prod)") }
        if let acc = log.accountLabel ?? log.accountId { lines.append("Account: \(acc)") }
        if let ttft = log.firstTokenMs { lines.append("FirstToken: \(ttft) ms") }
        if let i = log.promptTokens, let o = log.outputTokens { lines.append("Tokens: \(i) -> \(o)") }
        if let err = log.error, !err.isEmpty { lines.append("Error: \(err)") }
        return lines.joined(separator: "\n")
    }
}
