import SwiftUI
import AppKit

// MARK: - Client Setup View

struct SetupView: View {
    @EnvironmentObject var state: AppState
    @State private var selectedChannel: String = "workbuddy"
    @State private var snippetByChannel: [String: String] = [:]

    private var cfg: GatewayConfig {
        state.status?.config ?? GatewayConfig(
            host: "127.0.0.1", port: 8787,
            workbuddyApiKey: "", workbuddyAiApiKey: "", qwenworkApiKey: "",
            requireApiKey: true, desensitize: true, routeOverrides: nil
        )
    }

    private var baseURL: String { "http://\(cfg.host):\(cfg.port)" }

    private var channelOptions: [BGSegmentedOption<String>] {
        [
            BGSegmentedOption(value: "workbuddy", title: "WorkBuddy"),
            BGSegmentedOption(value: "codebuddy", title: "WorkBuddy AI"),
            BGSegmentedOption(value: "qwenwork", title: "QwenWork"),
        ]
    }

    private var snippetBinding: Binding<String> {
        Binding(
            get: { snippetByChannel[selectedChannel] ?? "claude" },
            set: { snippetByChannel[selectedChannel] = $0 }
        )
    }

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                VStack(alignment: .leading, spacing: 4) {
                    Text("客户端接入")
                        .font(.system(size: 20, weight: .semibold))
                        .foregroundStyle(BGTheme.textPrimary)
                    Text("跨渠道的全局 /v1 入口已停用，仅保留三个独立渠道入口，各自使用独立 API Key。")
                        .font(.system(size: 12))
                        .foregroundStyle(BGTheme.warning)
                }

                BGCard(padding: 16) {
                    VStack(alignment: .leading, spacing: 14) {
                        HStack(spacing: 10) {
                            Text("选择接入渠道")
                                .font(.system(size: 13, weight: .semibold))
                                .foregroundStyle(BGTheme.textPrimary)
                            Spacer()
                            BGSegmentedControl(options: channelOptions, selection: $selectedChannel)
                        }

                        Divider().overlay(BGTheme.border)

                        ChannelSetupCard(
                            product: selectedChannel,
                            title: channelTitle(selectedChannel),
                            baseURL: baseURL,
                            basePath: channelBasePath(selectedChannel),
                            key: channelKey(selectedChannel),
                            rotateAction: { rotateKey(selectedChannel) },
                            sampleModel: sampleModel(selectedChannel),
                            fastModel: fastModel(selectedChannel),
                            sampleImage: sampleImage(selectedChannel),
                            snippetTab: snippetBinding
                        )
                    }
                }
            }
            .padding(20)
        }
        .background(BGTheme.canvas)
    }

    private func channelTitle(_ product: String) -> String {
        switch product {
        case "workbuddy": return "WorkBuddy 独立 API"
        case "qwenwork": return "QwenWork 独立 API"
        default: return "WorkBuddy AI 独立 API"
        }
    }

    private func channelBasePath(_ product: String) -> String {
        switch product {
        case "workbuddy": return "/workbuddy/v1"
        case "qwenwork": return "/qwenwork/v1"
        default: return "/workbuddy-ai/v1"
        }
    }

    private func channelKey(_ product: String) -> String {
        switch product {
        case "workbuddy": return cfg.workbuddyApiKey
        case "qwenwork": return cfg.qwenworkApiKey
        default: return cfg.workbuddyAiApiKey
        }
    }

    private func rotateKey(_ product: String) {
        switch product {
        case "workbuddy":
            Task { await state.updateConfig(rotateWorkBuddyKey: true) }
        case "qwenwork":
            Task { await state.updateConfig(rotateQwenworkKey: true) }
        default:
            Task { await state.updateConfig(rotateWorkBuddyAIKey: true) }
        }
    }

    private func sampleModel(_ product: String) -> String {
        switch product {
        case "workbuddy": return "glm-5.4"
        case "qwenwork": return "qwen4-max"
        default: return "gpt-5.6-sol"
        }
    }

    private func fastModel(_ product: String) -> String {
        switch product {
        case "workbuddy": return "minimax-m3.1-flash"
        case "qwenwork": return "qwenwork-standard"
        default: return "gpt-5.6-luna"
        }
    }

    private func sampleImage(_ product: String) -> String {
        switch product {
        case "workbuddy": return "hunyuan-image-alpha"
        case "qwenwork": return ""
        default: return "hy-image-3.5"
        }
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
    @Binding var snippetTab: String
    @State private var confirmReset = false
    @State private var reveal = false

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
            var lines = [
                "# 对话 / 生图 / 搜索共用同一个 v1 地址，只需换路径",
                "BUDDY_BASE_URL=\"\(fullURL)\"",
                "BUDDY_API_KEY=\"\(key)\"",
                "",
                "curl -s \"$BUDDY_BASE_URL/chat/completions\" \\",
                "  -H \"Authorization: Bearer $BUDDY_API_KEY\" \\",
                "  -H \"Content-Type: application/json\" \\",
                "  -d '{\"model\":\"\(sampleModel)\",\"messages\":[{\"role\":\"user\",\"content\":\"你好\"}]}'",
            ]
            if product != "qwenwork" {
                lines.append("")
                lines.append("# 生图  $BUDDY_BASE_URL/images/generations  {\"model\":\"\(sampleImage)\",\"prompt\":\"一只橘猫\"}")
                lines.append("# 搜索  $BUDDY_BASE_URL/search              {\"query\":\"Go 1.26 release notes\",\"max_results\":5}")
            } else {
                lines.append("")
                lines.append("# QwenWork 渠道仅支持对话，不支持生图 / 搜索 / 网页抓取")
            }
            return lines.joined(separator: "\n")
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
                Button { reveal.toggle() } label: { Image(systemName: reveal ? "eye.slash" : "eye") }
                    .buttonStyle(.plain).help("显示或隐藏 Key")
                Text(key.isEmpty ? "加载中..." : (reveal ? key : "••••••••" + key.suffix(4)))
                    .font(.system(size: 12, design: .monospaced))
                    .textSelection(.enabled)
                    .padding(.horizontal, 9)
                    .padding(.vertical, 5)
                    .background(BGTheme.surfaceSunken, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
                BGCopyButton(text: key, toast: "已复制 \(title) API Key", label: "复制 Key")
                Button("重置 Key") { confirmReset = true }
                    .disabled(key.isEmpty)
                    .confirmationDialog("重置 \(title) 的 Key？", isPresented: $confirmReset, titleVisibility: .visible) {
                        Button("确认重置", role: .destructive) { rotateAction() }
                        Button("取消", role: .cancel) {}
                    } message: { Text("原 Key 会立即失效，已接入的客户端需要更新配置。") }
                    .buttonStyle(BGButtonStyle(variant: .outline, size: .xs))
                Spacer()
            }

            Divider().overlay(BGTheme.border)

            HStack {
                BGSegmentedControl(options: tabOptions, selection: $snippetTab)
                Spacer()
                BGCopyButton(text: activeCode, toast: "已复制配置片段", label: "复制代码")
            }

            Text(reveal || key.isEmpty ? activeCode : activeCode.replacingOccurrences(of: key, with: "<API_KEY>"))
                .help("复制代码会包含完整 Key")
                .onChange(of: product) { _, _ in reveal = false }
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

// MARK: - Settings View

struct SettingsView: View {
    @EnvironmentObject var state: AppState
    @State private var portText: String = "8787"

    private var cfg: GatewayConfig {
        state.status?.config ?? GatewayConfig(
            host: "127.0.0.1", port: 8787,
            workbuddyApiKey: "", workbuddyAiApiKey: "", qwenworkApiKey: "",
            requireApiKey: true, desensitize: true, routeOverrides: nil
        )
    }

    private var buildDescription: String {
        let info = Bundle.main.infoDictionary ?? [:]
        let version = info["CFBundleShortVersionString"] as? String ?? "开发版"
        let revision = info["SourceRevision"] as? String ?? ""
        let date = info["BuildTime"] as? String ?? ""
        return "v\(version)  ·  \(revision)  ·  \(date)"
    }

    private var themeOptions: [BGSegmentedOption<ThemePreference>] {
        ThemePreference.allCases.map { BGSegmentedOption(value: $0, title: $0.rawValue) }
    }

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                VStack(alignment: .leading, spacing: 4) {
                    Text("设置")
                        .font(.system(size: 20, weight: .semibold))
                        .foregroundStyle(BGTheme.textPrimary)
                    Text("本机网关的端口、外观与请求处理选项，修改后立即生效。")
                        .font(.system(size: 12))
                        .foregroundStyle(BGTheme.textSecondary)
                }

                BGCard(padding: 16) {
                    VStack(alignment: .leading, spacing: 16) {
                        HStack {
                        Text("基础配置")
                        Spacer()
                        Text(buildDescription).font(.caption).foregroundStyle(BGTheme.textSecondary).textSelection(.enabled)
                    }
                            .font(.system(size: 14, weight: .semibold))
                            .foregroundStyle(BGTheme.textPrimary)

                        VStack(alignment: .leading, spacing: 6) {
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
                                    } else { state.flashBanner("请输入 1 到 65535 之间的端口", isError: true) }
                                }
                                .buttonStyle(BGButtonStyle(variant: .outline, size: .sm))
                                Spacer()
                                BGBadge(text: "仅监听 127.0.0.1 本机", tone: .neutral)
                            }
                            Text("新端口可用后再切换，端口冲突时保留原配置。")
                                .font(.system(size: 11))
                                .foregroundStyle(BGTheme.textTertiary)
                                .padding(.leading, 106)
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

                        VStack(alignment: .leading, spacing: 6) {
                            Toggle("鉴权校验（要求请求头携带 Bearer / x-api-key）", isOn: Binding(
                                get: { cfg.requireApiKey },
                                set: { v in Task { await state.updateConfig(requireApiKey: v) } }
                            ))
                            .font(.system(size: 13))
                            Text("开启后三个渠道入口必须携带各自的 API Key，否则返回 401；关闭后本机任意程序都可直接调用网关。")
                                .font(.system(size: 11))
                                .foregroundStyle(BGTheme.textTertiary)
                                .padding(.leading, 20)
                        }

                        VStack(alignment: .leading, spacing: 6) {
                            Toggle("自动脱敏 Claude Code / Harness 系统模板（规避腾讯 11128 拦截）", isOn: Binding(
                                get: { cfg.desensitize },
                                set: { v in Task { await state.updateConfig(desensitize: v) } }
                            ))
                            .font(.system(size: 13))
                            Text("发送给上游前剥离系统模板中的身份语句，并在遇到 11128 时自动重试一次。")
                                .font(.system(size: 11))
                                .foregroundStyle(BGTheme.textTertiary)
                                .padding(.leading, 20)
                        }
                    }
                }
            }
            .padding(20)
        }
        .background(BGTheme.canvas)
        .onAppear { portText = "\(cfg.port)" }
        .onChange(of: cfg.port) { _, nv in portText = "\(nv)" }
    }
}
