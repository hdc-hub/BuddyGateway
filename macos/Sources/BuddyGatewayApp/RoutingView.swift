import SwiftUI
import AppKit

struct RoutingView: View {
    @EnvironmentObject var state: AppState
    @State private var selectedChannel: String = "workbuddy" // "workbuddy" | "workbuddy-ai" | "qwenwork"
    @State private var searchText: String = ""
    @State private var showMedia: Bool = false
    @State private var showUnavailable: Bool = false
    @State private var onlyAvailable: Bool = true

    private var channelOptions: [BGSegmentedOption<String>] {
        [
            BGSegmentedOption(value: "workbuddy", title: "WorkBuddy"),
            BGSegmentedOption(value: "workbuddy-ai", title: "WorkBuddy AI"),
            BGSegmentedOption(value: "qwenwork", title: "QwenWork"),
        ]
    }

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

    private var channelBasePath: String {
        switch selectedChannel {
        case "workbuddy": return "/workbuddy/v1"
        case "workbuddy-ai": return "/workbuddy-ai/v1"
        case "qwenwork": return "/qwenwork/v1"
        default: return "/workbuddy/v1"
        }
    }

    private var channelURL: String {
        "http://127.0.0.1:\(state.status?.config.port ?? 8787)\(channelBasePath)"
    }

    private var effectiveQuery: String {
        let local = searchText.trimmingCharacters(in: .whitespacesAndNewlines)
        if !local.isEmpty { return local.lowercased() }
        return state.globalSearchQuery.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
    }

    private var filteredChat: [ModelView] {
        guard let ch = channel else { return [] }
        var arr = ch.chat
        if onlyAvailable {
            arr = arr.filter { $0.status != "unavailable" }
        }
        let q = effectiveQuery
        if !q.isEmpty {
            arr = arr.filter { $0.id.lowercased().contains(q) || $0.name.lowercased().contains(q) }
        }
        return arr
    }

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                headerBar
                apiAddressCard
                toolbarRow

                if state.isProbing {
                    probeBanner
                }

                chatModelsTable

                if let ch = channel, ch.mediaTotal > 0 {
                    foldedMediaCard(ch)
                }

                if let ch = channel, ch.unavailableCount > 0 {
                    foldedUnavailableCard(ch)
                }
            }
            .padding(20)
        }
        .background(BGTheme.canvas)
    }

    private var headerBar: some View {
        HStack(alignment: .center) {
            VStack(alignment: .leading, spacing: 3) {
                Text("模型路由（按渠道独立）")
                    .font(.system(size: 20, weight: .semibold))
                    .foregroundStyle(BGTheme.textPrimary)
                Text("三个渠道各有独立 API 与独立模型列表；仅展示可用对话模型，媒体/不可用项单独折叠。")
                    .font(.system(size: 12))
                    .foregroundStyle(BGTheme.textSecondary)
            }
            Spacer()
            BGSegmentedControl(options: channelOptions, selection: $selectedChannel)
        }
    }

    private var apiAddressCard: some View {
        BGCard(padding: 12) {
            HStack(spacing: 10) {
                let color = BGTheme.channelColor(selectedChannel)
                Label(channelTitle, systemImage: BGTheme.channelIcon(selectedChannel))
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(color)

                Text(channelURL)
                    .font(.system(size: 12, design: .monospaced))
                    .foregroundStyle(BGTheme.textSecondary)
                    .textSelection(.enabled)

                BGCopyButton(text: channelURL, toast: "已复制独立 API 地址")

                Spacer()

                HStack(spacing: 6) {
                    BGBadge(text: "对话 \(channel?.chatTotal ?? 0)", tone: .primary)
                    BGBadge(text: "媒体 \(channel?.mediaTotal ?? 0)", tone: .neutral)
                    if let unavail = channel?.unavailableCount, unavail > 0 {
                        BGBadge(text: "不可用 \(unavail)", tone: .warning)
                    }
                }
            }
        }
    }

    private var toolbarRow: some View {
        HStack(spacing: 10) {
            Toggle("仅显示可用", isOn: $onlyAvailable)
                .toggleStyle(.checkbox)
                .font(.system(size: 12))

            HStack(spacing: 6) {
                Image(systemName: "magnifyingglass")
                    .font(.system(size: 11))
                    .foregroundStyle(BGTheme.textTertiary)
                TextField("搜索模型 ID / 名称...", text: $searchText)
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
            .frame(width: 220, height: 28)
            .background(BGTheme.surface, in: RoundedRectangle(cornerRadius: 7, style: .continuous))
            .overlay(RoundedRectangle(cornerRadius: 7, style: .continuous).strokeBorder(BGTheme.border, lineWidth: 1))

            Spacer()

            Button {
                Task { await state.probeChannel(selectedChannel) }
            } label: {
                if state.isProbing {
                    HStack(spacing: 6) {
                        ProgressView().controlSize(.small)
                        Text("探测中...")
                    }
                } else {
                    Label("一键探测全部", systemImage: "waveform.path.ecg")
                }
            }
            .buttonStyle(BGButtonStyle(variant: .primary, size: .sm))
            .disabled(state.isProbing)

            Button {
                Task { await state.clearProbeResults() }
            } label: {
                Label("清除探测", systemImage: "trash")
            }
            .buttonStyle(BGButtonStyle(variant: .outline, size: .sm))
            .disabled(state.isProbing)
        }
    }

    private var probeBanner: some View {
        HStack(spacing: 8) {
            ProgressView().controlSize(.small)
            Text(state.probeProgress)
                .font(.system(size: 12))
                .foregroundStyle(BGTheme.textSecondary)
            Spacer()
        }
        .padding(10)
        .background(BGTheme.primarySoft, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
    }

    private var chatModelsTable: some View {
        BGCard(padding: 0) {
            VStack(spacing: 0) {
                HStack {
                    Text("可用对话模型（\(filteredChat.count)）")
                        .font(.system(size: 14, weight: .semibold))
                        .foregroundStyle(BGTheme.textPrimary)
                    Spacer()
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 10)

                Rectangle().fill(BGTheme.border).frame(height: 1)

                if filteredChat.isEmpty {
                    BGEmptyState(
                        icon: "cube.transparent",
                        title: state.channelModels == nil ? "暂无目录数据" : "无匹配模型",
                        message: state.channelModels == nil ? "请先登录对应渠道账号并刷新模型目录。" : "尝试更换关键词或关闭「仅显示可用」筛选。"
                    )
                } else {
                    HStack(spacing: 10) {
                        Text("模型")
                            .frame(maxWidth: .infinity, alignment: .leading)
                        Text("积分")
                            .frame(width: 70, alignment: .center)
                        Text("上下文")
                            .frame(width: 58, alignment: .trailing)
                        Text("状态")
                            .frame(width: 72, alignment: .center)
                        Text("操作")
                            .frame(width: 96, alignment: .trailing)
                    }
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(BGTheme.textTertiary)
                    .padding(.horizontal, 14)
                    .padding(.vertical, 8)
                    .background(BGTheme.surfaceSunken)

                    Rectangle().fill(BGTheme.border).frame(height: 1)

                    LazyVStack(spacing: 0) {
                        ForEach(filteredChat) { m in
                            modelRow(m)
                            Rectangle().fill(BGTheme.border).frame(height: 1)
                        }
                    }
                }
            }
        }
        .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
    }

    @ViewBuilder
    private func modelRow(_ m: ModelView) -> some View {
        HStack(spacing: 10) {
            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 6) {
                    Circle()
                        .fill(statusColor(m))
                        .frame(width: 7, height: 7)
                    Text(m.id)
                        .font(.system(size: 12.5, weight: .medium, design: .monospaced))
                        .foregroundStyle(BGTheme.textPrimary)
                        .textSelection(.enabled)
                    if m.name != m.id {
                        Text(m.name)
                            .font(.system(size: 11))
                            .foregroundStyle(BGTheme.textTertiary)
                    }
                    if m.alsoOnOther {
                        BGBadge(text: "另一端也有", tone: .custom(BGTheme.channelColor("workbuddy")))
                    }
                }

                HStack(spacing: 5) {
                    if m.supportsReasoning {
                        BGBadge(text: "思考", tone: .custom(BGTheme.channelColor("codebuddy")))
                    }
                    if m.supportsTools {
                        BGBadge(text: "工具", tone: .custom(BGTheme.channelColor("qwenwork")))
                    }
                    if m.supportsImages {
                        BGBadge(text: "视觉", tone: .custom(BGTheme.channelColor("workbuddy")))
                    }
                    Text(m.statusText)
                        .font(.system(size: 11))
                        .foregroundStyle(statusColor(m))
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)

            BGBadge(text: m.formattedCredits, tone: m.free ? .success : .neutral)
                .frame(width: 70, alignment: .center)

            Text(m.formattedContext)
                .font(.system(size: 11.5, design: .monospaced))
                .foregroundStyle(BGTheme.textSecondary)
                .frame(width: 58, alignment: .trailing)

            BGBadge(text: shortStatus(m), tone: statusTone(m))
                .frame(width: 72, alignment: .center)

            HStack(spacing: 6) {
                BGCopyButton(text: m.id, toast: "已复制模型 ID: \(m.id)")
                Button("重测") {
                    Task { await state.probeChannel(selectedChannel, onlyModel: m.id) }
                }
                .buttonStyle(BGButtonStyle(variant: .outline, size: .xs))
                .disabled(state.isProbing)
            }
            .frame(width: 96, alignment: .trailing)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 9)
    }

    @ViewBuilder
    private func foldedMediaCard(_ ch: ChannelModels) -> some View {
        BGCard(padding: 12) {
            DisclosureGroup(isExpanded: $showMedia) {
                VStack(spacing: 6) {
                    ForEach(ch.media) { m in
                        HStack(spacing: 10) {
                            Image(systemName: m.category == "video" ? "film" : "photo")
                                .foregroundStyle(m.category == "video" ? BGTheme.warning : .pink)
                                .frame(width: 16)
                            Text(m.id)
                                .font(.system(size: 12, design: .monospaced))
                                .textSelection(.enabled)
                            BGBadge(text: m.category == "video" ? "视频" : "生图", tone: .custom(.pink))
                            Spacer()
                            Text(m.formattedCredits)
                                .font(.system(size: 11))
                                .foregroundStyle(BGTheme.textSecondary)
                            BGCopyButton(text: m.id, toast: "已复制媒体模型 ID")
                        }
                        .padding(.horizontal, 8)
                        .padding(.vertical, 6)
                        .background(BGTheme.surfaceSunken, in: RoundedRectangle(cornerRadius: 7, style: .continuous))
                    }
                }
                .padding(.top, 8)
            } label: {
                Label("媒体模型（生图 / 视频，\(ch.mediaTotal)）", systemImage: "photo.stack")
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(BGTheme.textPrimary)
            }
        }
    }

    @ViewBuilder
    private func foldedUnavailableCard(_ ch: ChannelModels) -> some View {
        BGCard(padding: 12) {
            DisclosureGroup(isExpanded: $showUnavailable) {
                VStack(spacing: 6) {
                    ForEach(ch.unavailable) { m in
                        HStack(spacing: 10) {
                            Image(systemName: "xmark.circle")
                                .foregroundStyle(BGTheme.danger)
                            Text(m.id)
                                .font(.system(size: 12, design: .monospaced))
                                .textSelection(.enabled)
                            Text(m.statusText)
                                .font(.system(size: 11))
                                .foregroundStyle(BGTheme.danger)
                                .lineLimit(1)
                            Spacer()
                            Button("重测") {
                                Task { await state.probeChannel(selectedChannel, onlyModel: m.id) }
                            }
                            .buttonStyle(BGButtonStyle(variant: .outline, size: .xs))
                            .disabled(state.isProbing)
                        }
                        .padding(.horizontal, 8)
                        .padding(.vertical, 6)
                        .background(BGTheme.surfaceSunken, in: RoundedRectangle(cornerRadius: 7, style: .continuous))
                    }
                }
                .padding(.top, 8)
            } label: {
                Label("不可用模型（\(ch.unavailableCount)，探测失败/静态排除 \(ch.staticExcludedCount)）", systemImage: "exclamationmark.triangle")
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(BGTheme.warning)
            }
        }
    }

    private func shortStatus(_ m: ModelView) -> String {
        switch m.status {
        case "ok": return "可用"
        case "unavailable": return "不可用"
        case "transient": return "波动"
        default: return "未探测"
        }
    }

    private func statusTone(_ m: ModelView) -> BGBadgeTone {
        switch m.status {
        case "ok": return .success
        case "unavailable": return .danger
        case "transient": return .warning
        default: return .neutral
        }
    }

    private func statusColor(_ m: ModelView) -> Color {
        switch m.status {
        case "ok": return BGTheme.success
        case "unavailable": return BGTheme.danger
        case "transient": return BGTheme.warning
        default: return BGTheme.textTertiary
        }
    }
}
