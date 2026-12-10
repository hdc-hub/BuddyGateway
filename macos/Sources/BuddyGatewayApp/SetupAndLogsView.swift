import SwiftUI
import AppKit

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

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 18) {
                Text("客户端接入与网关设置")
                    .font(.title2.weight(.semibold))
                Text("跨渠道的全局 /v1 入口已停用，仅保留三个独立渠道入口，各自使用独立 API Key。")
                    .font(.caption)
                    .foregroundStyle(.orange)

                // Core settings
                GroupBox("基础配置") {
                    VStack(alignment: .leading, spacing: 12) {
                        HStack {
                            Text("监听端口").frame(width: 110, alignment: .leading)
                            TextField("8787", text: $portText)
                                .textFieldStyle(.roundedBorder).frame(width: 90)
                            Button("应用端口") {
                                if let p = Int(portText), p > 0, p <= 65535 {
                                    Task { await state.updateConfig(port: p) }
                                }
                            }.buttonStyle(.bordered)
                            Spacer()
                            Text("仅监听 127.0.0.1 本机").font(.caption).foregroundStyle(.secondary)
                        }

                        Toggle("鉴权校验（要求请求头携带 Bearer / x-api-key）", isOn: Binding(
                            get: { cfg.requireApiKey },
                            set: { v in Task { await state.updateConfig(requireApiKey: v) } }
                        ))

                        Toggle("自动脱敏 Claude Code / Harness 系统模板（规避腾讯 11128 拦截）", isOn: Binding(
                            get: { cfg.desensitize },
                            set: { v in Task { await state.updateConfig(desensitize: v) } }
                        ))
                    }
                    .padding(6)
                }

                // Two independent channel API cards
                channelCard(
                    title: "WorkBuddy 独立 API",
                    color: .blue,
                    basePath: "/workbuddy/v1",
                    key: cfg.workbuddyApiKey,
                    rotateAction: { Task { await state.updateConfig(rotateWorkBuddyKey: true) } },
                    sampleModel: "glm-5.4",
                    fastModel: "minimax-m3.1-flash",
                    sampleImage: "hunyuan-image-alpha"
                )

                channelCard(
                    title: "WorkBuddy AI 独立 API",
                    color: .purple,
                    basePath: "/workbuddy-ai/v1",
                    key: cfg.workbuddyAiApiKey,
                    rotateAction: { Task { await state.updateConfig(rotateWorkBuddyAIKey: true) } },
                    sampleModel: "gpt-5.6-sol",
                    fastModel: "gpt-5.6-luna",
                    sampleImage: "hy-image-3.5"
                )

                channelCard(
                    title: "QwenWork 独立 API",
                    color: .mint,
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
        .onAppear { portText = "\(cfg.port)" }
        .onChange(of: cfg.port) { _, nv in portText = "\(nv)" }
    }

    @ViewBuilder
    private func channelCard(
        title: String, color: Color, basePath: String, key: String,
        rotateAction: @escaping () -> Void,
        sampleModel: String, fastModel: String, sampleImage: String
    ) -> some View {
        let full = "\(baseURL)\(basePath)"
        GroupBox {
            VStack(alignment: .leading, spacing: 10) {
                HStack {
                    Circle().fill(color).frame(width: 9, height: 9)
                    Text(title).font(.headline)
                    Spacer()
                    Text("Base URL: \(full)")
                        .font(.system(.caption, design: .monospaced))
                        .textSelection(.enabled)
                        .foregroundStyle(.secondary)
                    Button { copy(full, msg: "已复制 \(title) Base URL") } label: {
                        Image(systemName: "doc.on.doc")
                    }.buttonStyle(.borderless)
                }

                HStack(spacing: 8) {
                    Text("独立 API Key").frame(width: 110, alignment: .leading)
                    Text(key.isEmpty ? "加载中..." : key)
                        .font(.system(.caption, design: .monospaced))
                        .textSelection(.enabled)
                        .padding(.horizontal, 8).padding(.vertical, 4)
                        .background(.quaternary.opacity(0.5), in: RoundedRectangle(cornerRadius: 6))
                    Button("复制") { copy(key, msg: "已复制 \(title) API Key") }
                        .buttonStyle(.bordered)
                    Button("重置") { rotateAction() }
                        .buttonStyle(.bordered)
                    Spacer()
                }

                Divider()

                snippetBlock(title: "Claude Code（Anthropic）", code: """
                ANTHROPIC_BASE_URL=\(full.components(separatedBy: "/v1").first ?? full) \\
                ANTHROPIC_AUTH_TOKEN=\(key) \\
                ANTHROPIC_MODEL=\(sampleModel) \\
                ANTHROPIC_DEFAULT_HAIKU_MODEL=\(fastModel) \\
                ANTHROPIC_DEFAULT_SONNET_MODEL=\(sampleModel) \\
                ANTHROPIC_DEFAULT_OPUS_MODEL=\(sampleModel) \\
                claude

                # 注意：HAIKU 槽位供 auto 模式分类器/标题/压缩等快速调用使用，
                # 必须用低延迟非思考模型；不要填 hy4* 这类 onlyReasoning 模型，否则会超时重试。
                """, msg: "已复制 Claude Code 配置")

                Text("CC Switch 的「请求地址」填 \(full.components(separatedBy: "/v1").first ?? full)：不要带 /v1，也不要带末尾反斜杠或空格；CC Switch 会自动拼 /v1/models 与 /v1/messages。")
                    .font(.caption2)
                    .foregroundStyle(.secondary)
                    .textSelection(.enabled)

                snippetBlock(title: "Codex CLI（Responses）", code: """
                [model_providers.buddy]
                name = "BuddyGateway"
                base_url = "\(full)"
                env_key = "BUDDY_API_KEY"
                wire_api = "responses"
                # export BUDDY_API_KEY="\(key)"
                """, msg: "已复制 Codex 配置")

                snippetBlock(title: "通用接口（统一 v1 地址）", code: """
                # 对话 / 生图 / 搜索共用同一个 v1 地址，只需换路径
                BUDDY_BASE_URL="\(full)"
                BUDDY_API_KEY="\(key)"

                curl -s "$BUDDY_BASE_URL/chat/completions" \\
                  -H "Authorization: Bearer $BUDDY_API_KEY" \\
                  -H "Content-Type: application/json" \\
                  -d '{"model":"\(sampleModel)","messages":[{"role":"user","content":"你好"}]}'

                # 生图  $BUDDY_BASE_URL/images/generations  {"model":"\(sampleImage)","prompt":"一只橘猫"}
                # 搜索  $BUDDY_BASE_URL/search              {"query":"Go 1.26 release notes","max_results":5}
                """, msg: "已复制通用配置")
            }
            .padding(6)
        }
    }

    @ViewBuilder
    private func snippetBlock(title: String, code: String, msg: String) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack {
                Text(title).font(.subheadline.weight(.medium))
                Spacer()
                Button("复制") { copy(code, msg: msg) }
                    .buttonStyle(.borderless).font(.caption)
            }
            Text(code)
                .font(.system(.caption, design: .monospaced))
                .textSelection(.enabled)
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(10)
                .background(Color(nsColor: .textBackgroundColor), in: RoundedRectangle(cornerRadius: 8))
        }
    }

    private func copy(_ s: String, msg: String) {
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(s, forType: .string)
        state.flashBanner(msg, isError: false)
    }
}

struct LogsView: View {
    @EnvironmentObject var state: AppState

    private let dateFormatter: DateFormatter = {
        let df = DateFormatter()
        df.dateFormat = "HH:mm:ss"
        return df
    }()

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            HStack {
                VStack(alignment: .leading, spacing: 3) {
                    Text("最近请求日志")
                        .font(.title2.weight(.semibold))
                    Text("仅内存保留最近 200 条，不写入大体积日志库。")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
                Spacer()
                Button("清空") {
                    Task { await state.clearLogs() }
                }
                .buttonStyle(.bordered)
            }

            if state.logs.isEmpty {
                VStack(spacing: 8) {
                    Spacer()
                    Text("暂无请求记录")
                        .foregroundStyle(.secondary)
                    Spacer()
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .background(.quaternary.opacity(0.25), in: RoundedRectangle(cornerRadius: 10))
            } else {
                List(state.logs) { log in
                    VStack(alignment: .leading, spacing: 4) {
                        HStack(spacing: 8) {
                            Text(dateFormatter.string(from: Date(timeIntervalSince1970: Double(log.timestamp) / 1000.0)))
                                .font(.caption.monospacedDigit())
                                .foregroundStyle(.secondary)
                            Text("\(log.status)")
                                .font(.caption.monospacedDigit().weight(.semibold))
                                .padding(.horizontal, 6)
                                .padding(.vertical, 1)
                                .background((log.status >= 200 && log.status < 300 ? Color.green : Color.red).opacity(0.15), in: Capsule())
                                .foregroundStyle(log.status >= 200 && log.status < 300 ? .green : .red)
                            Text(log.protocolName)
                                .font(.caption2)
                                .padding(.horizontal, 6)
                                .padding(.vertical, 1)
                                .background(.quaternary, in: Capsule())
                            Text(log.model.isEmpty ? log.path : log.model)
                                .font(.system(.caption, design: .monospaced).weight(.medium))
                            if let prod = log.product, !prod.isEmpty {
                                Text(AppState.productLabel(prod))
                                    .font(.caption2)
                                    .foregroundStyle(prod == "workbuddy" ? .blue : (prod == "qwenwork" ? .mint : .purple))
                            }
                            Spacer()
                            if let inTok = log.promptTokens, let outTok = log.outputTokens, inTok + outTok > 0 {
                                Text("\(inTok)→\(outTok) tok")
                                    .font(.caption2.monospacedDigit())
                                    .foregroundStyle(.secondary)
                            }
                            Text("\(log.latencyMs) ms")
                                .font(.caption.monospacedDigit())
                                .foregroundStyle(.secondary)
                        }
                        if let err = log.error, !err.isEmpty {
                            Text(err)
                                .font(.caption2)
                                .foregroundStyle(.red)
                                .textSelection(.enabled)
                        }
                    }
                    .padding(.vertical, 2)
                }
                .listStyle(.inset(alternatesRowBackgrounds: true))
                .clipShape(RoundedRectangle(cornerRadius: 10))
            }
        }
        .padding(20)
    }
}
