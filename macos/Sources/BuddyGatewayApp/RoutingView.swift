import SwiftUI
import AppKit

struct RoutingView: View {
    @EnvironmentObject var state: AppState
    @State private var selectedChannel: String = "workbuddy" // "workbuddy" | "workbuddy-ai" | "qwenwork"
    @State private var searchText: String = ""
    @State private var showMedia: Bool = false
    @State private var showUnavailable: Bool = false
    @State private var onlyAvailable: Bool = true

    private var channel: ChannelModels? {
        guard let cm = state.channelModels else { return nil }
        switch selectedChannel {
        case "workbuddy": return cm.workbuddy
        case "workbuddy-ai": return cm.workbuddyAi
        case "qwenwork": return cm.qwenwork
        default: return cm.workbuddy
        }
    }

    private var channelTitle: String {
        switch selectedChannel {
        case "workbuddy": return "WorkBuddy"
        case "workbuddy-ai": return "WorkBuddy AI"
        case "qwenwork": return "QwenWork"
        default: return "WorkBuddy"
        }
    }

    private var channelIcon: String {
        switch selectedChannel {
        case "workbuddy": return "briefcase.fill"
        case "workbuddy-ai": return "chevron.left.forwardslash.chevron.right"
        case "qwenwork": return "sparkles"
        default: return "briefcase.fill"
        }
    }

    private var channelColor: Color {
        switch selectedChannel {
        case "workbuddy": return .blue
        case "workbuddy-ai": return .purple
        case "qwenwork": return .mint
        default: return .blue
        }
    }

    private var channelBasePath: String {
        switch selectedChannel {
        case "workbuddy": return "/workbuddy/v1"
        case "workbuddy-ai": return "/workbuddy-ai/v1"
        case "qwenwork": return "/qwenwork/v1"
        default: return "/workbuddy/v1"
        }
    }

    private var filteredChat: [ModelView] {
        guard let ch = channel else { return [] }
        var arr = ch.chat
        if onlyAvailable {
            arr = arr.filter { $0.status != "unavailable" }
        }
        if !searchText.isEmpty {
            let q = searchText.lowercased()
            arr = arr.filter { $0.id.lowercased().contains(q) || $0.name.lowercased().contains(q) }
        }
        return arr
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            // Header + channel switcher
            HStack {
                VStack(alignment: .leading, spacing: 3) {
                    Text("模型路由（按渠道独立）")
                        .font(.title2.weight(.semibold))
                    Text("两个渠道各有独立 API 与独立模型列表；仅展示可用模型，媒体/不可用项单独折叠。")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
                Spacer()
                Picker("", selection: $selectedChannel) {
                    Text("WorkBuddy").tag("workbuddy")
                    Text("WorkBuddy AI").tag("workbuddy-ai")
                    Text("QwenWork").tag("qwenwork")
                }
                .pickerStyle(.segmented)
                .frame(width: 230)
            }

            // Channel API bar
            HStack(spacing: 10) {
                Label(channelTitle, systemImage: channelIcon)
                    .font(.subheadline.weight(.semibold))
                    .foregroundStyle(channelColor)
                Text("http://127.0.0.1:\(state.status?.config.port ?? 8787)\(channelBasePath)")
                    .font(.system(.caption, design: .monospaced))
                    .foregroundStyle(.secondary)
                    .textSelection(.enabled)
                Button {
                    copyToPasteboard("http://127.0.0.1:\(state.status?.config.port ?? 8787)\(channelBasePath)", msg: "已复制独立 API 地址")
                } label: {
                    Image(systemName: "doc.on.doc")
                }
                .buttonStyle(.borderless)
                Spacer()
                Text("可用对话 \(channel?.chatTotal ?? 0) · 媒体 \(channel?.mediaTotal ?? 0) · 不可用 \(channel?.unavailableCount ?? 0)")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 7)
            .background(.quaternary.opacity(0.35), in: RoundedRectangle(cornerRadius: 8))

            // Toolbar
            HStack(spacing: 10) {
                Toggle("仅显示可用", isOn: $onlyAvailable)
                    .toggleStyle(.checkbox)
                TextField("搜索模型 ID / 名称...", text: $searchText)
                    .textFieldStyle(.roundedBorder)
                    .frame(width: 230)
                Spacer()
                Button {
                    Task { await state.probeChannel(selectedChannel) }
                } label: {
                    if state.isProbing {
                        ProgressView().controlSize(.small)
                        Text("探测中...")
                    } else {
                        Label("一键探测全部", systemImage: "waveform.path.ecg")
                    }
                }
                .buttonStyle(.borderedProminent)
                .controlSize(.small)
                .disabled(state.isProbing)

                Button {
                    Task { await state.clearProbeResults() }
                } label: {
                    Label("清除探测", systemImage: "trash")
                }
                .buttonStyle(.bordered)
                .controlSize(.small)
                .disabled(state.isProbing)
            }

            if state.isProbing {
                HStack(spacing: 8) {
                    ProgressView().controlSize(.small)
                    Text(state.probeProgress)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
            }

            // Chat model list (per channel)
            GroupBox {
                VStack(alignment: .leading, spacing: 0) {
                    Text("可用对话模型（\(filteredChat.count)）")
                        .font(.headline)
                        .padding(.bottom, 6)
                    if filteredChat.isEmpty {
                        VStack(spacing: 6) {
                            Spacer()
                            Text(state.channelModels == nil ? "请先登录账号并刷新模型目录" : "无匹配模型")
                                .foregroundStyle(.secondary)
                            Spacer()
                        }
                        .frame(maxWidth: .infinity, minHeight: 120)
                    } else {
                        List(filteredChat) { m in
                            modelRow(m)
                        }
                        .listStyle(.inset(alternatesRowBackgrounds: true))
                        .frame(minHeight: 160)
                    }
                }
                .padding(8)
            }

            // Folded media group
            if let ch = channel, ch.mediaTotal > 0 {
                DisclosureGroup(isExpanded: $showMedia) {
                    ForEach(ch.media) { m in
                        mediaRow(m)
                    }
                    .padding(.leading, 8)
                } label: {
                    Label("媒体模型（生图 / 视频，\(ch.mediaTotal)）", systemImage: "photo.stack")
                        .font(.subheadline.weight(.medium))
                }
            }

            // Folded unavailable group
            if let ch = channel, ch.unavailableCount > 0 {
                DisclosureGroup(isExpanded: $showUnavailable) {
                    ForEach(ch.unavailable) { m in
                        unavailableRow(m)
                    }
                    .padding(.leading, 8)
                } label: {
                    Label("不可用模型（\(ch.unavailableCount)，探测失败/静态排除 \(ch.staticExcludedCount)）", systemImage: "exclamationmark.triangle")
                        .font(.subheadline.weight(.medium))
                        .foregroundStyle(.orange)
                }
            }

            Spacer(minLength: 0)
        }
        .padding(20)
    }

    @ViewBuilder
    private func modelRow(_ m: ModelView) -> some View {
        HStack(spacing: 10) {
            statusDot(m)
            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 6) {
                    Text(m.id)
                        .font(.system(.body, design: .monospaced).weight(.medium))
                        .textSelection(.enabled)
                    if m.name != m.id {
                        Text(m.name).font(.caption).foregroundStyle(.secondary)
                    }
                    if m.alsoOnOther {
                        Text("另一端也有")
                            .font(.system(size: 10))
                            .padding(.horizontal, 5).padding(.vertical, 1)
                            .background(Color.blue.opacity(0.12), in: Capsule())
                            .foregroundStyle(.blue)
                    }
                }
                HStack(spacing: 8) {
                    if m.supportsReasoning { tag("思考", .purple) }
                    if m.supportsTools { tag("工具", .teal) }
                    if m.supportsImages { tag("视觉", .blue) }
                    Text(m.statusText).font(.caption2).foregroundStyle(statusColor(m))
                }
            }
            Spacer()
            Text(m.formattedCredits)
                .font(.caption.monospacedDigit())
                .padding(.horizontal, 7).padding(.vertical, 2)
                .background(m.free ? Color.green.opacity(0.15) : Color.secondary.opacity(0.12), in: Capsule())
                .foregroundStyle(m.free ? .green : .secondary)
            Text(m.formattedContext)
                .font(.caption.monospacedDigit()).foregroundStyle(.secondary)
                .frame(width: 46, alignment: .trailing)
            Button { copyToPasteboard(m.id, msg: "已复制模型 ID: \(m.id)") } label: {
                Image(systemName: "doc.on.doc")
            }.buttonStyle(.borderless)
            Button {
                Task { await state.probeChannel(selectedChannel, onlyModel: m.id) }
            } label: {
                Text("重测")
            }
            .buttonStyle(.bordered).controlSize(.small)
            .disabled(state.isProbing)
        }
        .padding(.vertical, 3)
    }

    @ViewBuilder
    private func mediaRow(_ m: ModelView) -> some View {
        HStack(spacing: 10) {
            Image(systemName: m.category == "video" ? "film" : "photo")
                .foregroundStyle(m.category == "video" ? .orange : .pink)
                .frame(width: 16)
            Text(m.id).font(.system(.caption, design: .monospaced))
            Text(m.category == "video" ? "视频" : "生图")
                .font(.system(size: 10)).padding(.horizontal, 5).padding(.vertical, 1)
                .background(Color.pink.opacity(0.15), in: Capsule()).foregroundStyle(.pink)
            Spacer()
            Text(m.formattedCredits).font(.caption).foregroundStyle(.secondary)
            Button { copyToPasteboard(m.id, msg: "已复制媒体模型 ID") } label: {
                Image(systemName: "doc.on.doc")
            }.buttonStyle(.borderless)
        }
        .padding(.vertical, 2)
    }

    @ViewBuilder
    private func unavailableRow(_ m: ModelView) -> some View {
        HStack(spacing: 10) {
            Image(systemName: "xmark.circle").foregroundStyle(.red)
            Text(m.id).font(.system(.caption, design: .monospaced))
            Text(m.statusText).font(.caption2).foregroundStyle(.red)
            Spacer()
            Button {
                Task { await state.probeChannel(selectedChannel, onlyModel: m.id) }
            } label: { Text("重测") }
            .buttonStyle(.bordered).controlSize(.small)
            .disabled(state.isProbing)
        }
        .padding(.vertical, 2)
    }

    @ViewBuilder
    private func statusDot(_ m: ModelView) -> some View {
        Circle()
            .fill(statusColor(m))
            .frame(width: 8, height: 8)
            .help(m.statusText)
    }

    private func statusColor(_ m: ModelView) -> Color {
        switch m.status {
        case "ok": return .green
        case "unavailable": return .red
        case "transient": return .orange
        default: return .secondary
        }
    }

    private func tag(_ text: String, _ color: Color) -> some View {
        Text(text)
            .font(.system(size: 10))
            .padding(.horizontal, 5).padding(.vertical, 1)
            .background(color.opacity(0.14), in: RoundedRectangle(cornerRadius: 4))
            .foregroundStyle(color)
    }

    private func copyToPasteboard(_ s: String, msg: String) {
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(s, forType: .string)
        state.flashBanner(msg, isError: false)
    }
}
