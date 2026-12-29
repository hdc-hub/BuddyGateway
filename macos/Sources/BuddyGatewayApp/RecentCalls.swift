import SwiftUI

private struct CallDetail: Decodable, Identifiable {
    let id, timestamp: Int
    let product, model, account, label: String
    let status, input, output, cached, first, latency: Int
    let protocolName, method, path: String?
    let stream: Bool?
    let error: String?
    let known: Bool?
    let initial, switchReason, retryReason, errorKind: String?
    let attempts, rounds: Int?

    enum CodingKeys: String, CodingKey {
        case id, timestamp, product, model, account, label, status, input, output, cached, first, latency
        case method, path, stream, error, known, initial, switchReason, retryReason, errorKind, attempts, rounds
        case protocolName = "protocol"
    }
}

struct RecentCalls: View {
    @EnvironmentObject var state: AppState
    let period: String
    @State private var entries: [CallDetail] = []
    @State private var failed = false
    @State private var loading = true
    @State private var filter = ""
    @State private var cursors: [Int] = []
    @State private var expandedIds: Set<Int> = []

    private var filterOptions: [BGSegmentedOption<String>] {
        [.init(value: "", title: "全部"), .init(value: "success", title: "成功"),
         .init(value: "failed", title: "失败"), .init(value: "canceled", title: "已取消"),
         .init(value: "limited", title: "限流"), .init(value: "switched", title: "切换"), .init(value: "timeout", title: "超时"), .init(value: "quota", title: "额度")]
    }

    var body: some View {
        BGCard(padding: 14) {
            VStack(spacing: 12) {
                HStack(spacing: 10) {
                    Text("保留 90 天 · 点击行查看详情")
                        .font(.system(size: 11.5))
                        .foregroundStyle(BGTheme.textSecondary)
                    Spacer()
                    BGSegmentedControl(options: filterOptions, selection: $filter)
                }
                if !loading && (failed || entries.isEmpty) && !cursors.isEmpty {
                    Button("返回首页") { cursors.removeAll() }.buttonStyle(.link)
                }
                if loading {
                    ProgressView().frame(height: 60)
                } else if failed {
                    Text("明细读取失败，请刷新重试").foregroundStyle(BGTheme.warning)
                } else if entries.isEmpty {
                    Text(!filter.isEmpty ? "没有符合条件的调用" : "所选时段暂无调用记录")
                        .foregroundStyle(BGTheme.textSecondary)
                        .frame(height: 28)
                } else {
                    HStack(spacing: 8) {
                        Text("时间").frame(width: 82, alignment: .leading)
                        Text("渠道 / 账号").frame(width: 108, alignment: .leading)
                        Text("模型")
                        Spacer()
                        Text("输入 / 输出").frame(width: 100, alignment: .trailing)
                        Text("总 Token").frame(width: 72, alignment: .trailing)
                        Text("耗时").frame(width: 66, alignment: .trailing)
                        Text("状态").frame(width: 46, alignment: .trailing)
                        Spacer().frame(width: 14)
                    }
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(BGTheme.textSecondary)

                    VStack(spacing: 0) {
                        ForEach(entries.prefix(50)) { row in
                            call(row)
                            Divider().overlay(BGTheme.border)
                        }
                    }

                    if !cursors.isEmpty || entries.count > 50 {
                        HStack {
                            Button("上一页") { _ = cursors.popLast() }.disabled(cursors.isEmpty)
                            Text("第 \(cursors.count + 1) 页")
                            Button("下一页") { if entries.count > 50 { cursors.append(entries[49].id) } }.disabled(entries.count <= 50)
                        }
                    }
                }
            }.font(.system(size: 12))
        }
        .onChange(of: filter) { _, _ in
            entries.removeAll()
            cursors.removeAll()
            expandedIds.removeAll()
        }
        .onChange(of: cursors) { _, _ in
            entries.removeAll()
            expandedIds.removeAll()
            loading = true
        }
        .task(id: "\(filter)-\(cursors.last ?? 0)-\(cursors.isEmpty ? state.usageKey : String(state.usageRevision))") {
            if entries.isEmpty { loading = true }
            do {
                let failParam = "&filter=\(filter)"
                let path = "/admin/usage?range=\(period)&details=1&before=\(cursors.last ?? 0)\(failParam)"
                let data: [CallDetail] = try await state.ipc.request(path: path)
                guard !Task.isCancelled else { return }
                entries = data
                failed = false
                loading = false
            } catch { if !Task.isCancelled { failed = true; loading = false } }
        }
    }

    @ViewBuilder
    private func call(_ row: CallDetail) -> some View {
        let date = Date(timeIntervalSince1970: Double(row.timestamp) / 1000)
        let name = row.label.isEmpty ? (row.account.isEmpty ? "未分配" : row.account) : row.label
        let isOK = (200..<300).contains(row.status)
        let isExpanded = expandedIds.contains(row.id)
        let errText = (row.error ?? "").trimmingCharacters(in: .whitespacesAndNewlines)

        VStack(alignment: .leading, spacing: 0) {
            Button {
                withAnimation(.easeOut(duration: 0.14)) {
                    if isExpanded {
                        expandedIds.remove(row.id)
                    } else {
                        expandedIds.insert(row.id)
                    }
                }
            } label: {
                HStack(spacing: 8) {
                    VStack(alignment: .leading, spacing: 1) {
                        Text(date.formatted(.dateTime.hour(.twoDigits(amPM: .omitted)).minute().second()))
                        Text(date.formatted(.dateTime.month().day())).font(.caption).foregroundStyle(BGTheme.textSecondary)
                    }
                    .frame(width: 82, alignment: .leading)

                    VStack(alignment: .leading, spacing: 1) {
                        Text(row.product.isEmpty ? "未分配" : AppState.productLabel(row.product))
                            .foregroundStyle(BGTheme.channelColor(row.product))
                        Text(name)
                            .font(.caption)
                            .foregroundStyle(BGTheme.textSecondary)
                            .help(name)
                    }
                    .frame(width: 108, alignment: .leading)

                    VStack(alignment: .leading, spacing: 2) {
                        HStack(spacing: 6) {
                            Text(row.model.isEmpty ? "—" : row.model)
                                .truncationMode(.middle)
                                .help(row.model)
                            if let proto = row.protocolName, !proto.isEmpty {
                                Text(proto)
                                    .font(.system(size: 10, weight: .medium, design: .monospaced))
                                    .foregroundStyle(BGTheme.textTertiary)
                                    .padding(.horizontal, 5)
                                    .padding(.vertical, 1)
                                    .background(BGTheme.surfaceSunken, in: RoundedRectangle(cornerRadius: 4, style: .continuous))
                            }
                        }
                        if !errText.isEmpty && !isExpanded {
                            Text(errText)
                                .font(.system(size: 11))
                                .foregroundStyle(BGTheme.danger)
                                .lineLimit(1)
                        }
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)

                    Text(row.known == false ? "— / —" : "\(usageNumber(row.input)) / \(usageNumber(row.output))")
                        .frame(width: 100, alignment: .trailing)
                    Text(row.known == false ? "—" : usageNumber(row.input + row.output))
                        .fontWeight(.semibold)
                        .frame(width: 72, alignment: .trailing)
                    Text("\(row.latency) ms")
                        .frame(width: 66, alignment: .trailing)
                    Text(row.status == 499 ? "取消" : row.status == 429 ? "限流" : "\(row.status)")
                        .fontWeight(.medium)
                        .foregroundStyle(isOK ? BGTheme.success : row.status == 499 ? BGTheme.textSecondary : row.status == 429 ? BGTheme.warning : BGTheme.danger)
                        .frame(width: 46, alignment: .trailing)

                    Image(systemName: isExpanded ? "chevron.down" : "chevron.right")
                        .font(.system(size: 10, weight: .semibold))
                        .foregroundStyle(BGTheme.textTertiary)
                        .frame(width: 14)
                }
                .lineLimit(1)
                .monospacedDigit()
                .padding(.vertical, 7)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)

            if isExpanded {
                expandedDetail(row, accountName: name, errText: errText)
            }
        }
    }

    private func dispatchInfo(_ row: CallDetail, _ name: String) -> String {
        let kinds = ["limited":"限流","quota":"额度不足","busy":"服务繁忙","permission":"权限不足",
                     "auth":"登录异常","request":"请求参数","upstream":"上游异常","incomplete":"响应中断",
                     "timeout":"超时","canceled":"取消","network":"网络异常","format":"格式兼容"]
        var parts: [String] = []
        if let n = row.attempts, n > 0 {
            let first = state.accounts.first { $0.id == row.initial }?.label ?? (row.initial == row.account ? name : "历史账号")
            parts = ["首选 \(first)", "最终 \(name)", "推理 \(n) 次", "对话 \(row.rounds ?? 1) 轮"]
        }
        for (title, value) in [("切换", row.switchReason), ("重试", row.retryReason), ("错误", row.errorKind)] {
            if let key = value, !key.isEmpty { parts.append(title + " · " + (kinds[key] ?? key)) }
        }
        return parts.joined(separator: "    ")
    }

    @ViewBuilder
    private func expandedDetail(_ row: CallDetail, accountName: String, errText: String) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            let info = dispatchInfo(row, accountName)
            if !info.isEmpty { Text(info).font(.caption).textSelection(.enabled) }
            HStack(spacing: 12) {
                let reqLine = [row.method, row.path].compactMap { $0 }.filter { !$0.isEmpty }.joined(separator: " ")
                if !reqLine.isEmpty {
                    Text(reqLine)
                        .font(.system(size: 11.5, design: .monospaced))
                        .foregroundStyle(BGTheme.textPrimary)
                        .textSelection(.enabled)
                }
                if row.known == false { Text("用量未返回").font(.caption) }
                if row.stream == true {
                    BGBadge(text: "流式 SSE", tone: .primary)
                }
                if row.first > 0 {
                    Text("首字 \(row.first) ms")
                        .font(.system(size: 11, design: .monospaced))
                        .foregroundStyle(BGTheme.textSecondary)
                }
                if row.cached > 0 {
                    Text("缓存命中 \(row.cached.formatted())")
                        .font(.system(size: 11, design: .monospaced))
                        .foregroundStyle(BGTheme.textSecondary)
                }
                Text("账号: \(accountName)")
                    .font(.system(size: 11))
                    .foregroundStyle(BGTheme.textSecondary)
                Spacer()
                BGCopyButton(text: formatDetail(row, accountName: accountName, errText: errText), toast: "已复制调用详情", label: "复制详情")
            }

            if !errText.isEmpty {
                Text(errText)
                    .font(.system(size: 11.5, design: .monospaced))
                    .foregroundStyle(BGTheme.danger)
                    .textSelection(.enabled)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(9)
                    .background(BGTheme.danger.opacity(0.08), in: RoundedRectangle(cornerRadius: 7, style: .continuous))
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 9)
        .background(BGTheme.surfaceSunken, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
        .padding(.bottom, 6)
    }

    private func formatDetail(_ row: CallDetail, accountName: String, errText: String) -> String {
        var lines: [String] = [
            "Time: \(Date(timeIntervalSince1970: Double(row.timestamp) / 1000).formatted())",
            "Status: \(row.status)",
        ]
        if let proto = row.protocolName, !proto.isEmpty { lines.append("Protocol: \(proto)") }
        let reqLine = [row.method, row.path].compactMap { $0 }.filter { !$0.isEmpty }.joined(separator: " ")
        if !reqLine.isEmpty { lines.append("Request: \(reqLine)") }
        if !row.product.isEmpty { lines.append("Channel: \(AppState.productLabel(row.product))") }
        lines.append("Account: \(accountName)")
        if !row.model.isEmpty { lines.append("Model: \(row.model)") }
        if let s = row.stream, !(row.protocolName ?? "").isEmpty { lines.append("Stream: \(s)") }
        lines.append("Latency: \(row.latency) ms")
        if row.first > 0 { lines.append("FirstToken: \(row.first) ms") }
        lines.append(row.known == false ? "Tokens: unknown" : "Tokens: in=\(row.input) out=\(row.output) cached=\(row.cached)")
        if !errText.isEmpty { lines.append("Error: \(errText)") }
        return lines.joined(separator: "\n")
    }
}
