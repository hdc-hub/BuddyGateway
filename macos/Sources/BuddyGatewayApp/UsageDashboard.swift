import SwiftUI
import Charts



func usageNumber(_ n: Int) -> String {
    if n >= 1_000_000 { return String(format: "%.2fM", Double(n) / 1_000_000) }
    if n >= 10_000 { return String(format: "%.1fK", Double(n) / 1000) }
    return n.formatted()
}

struct UsageRow: Decodable {
    var slot = "", product = "", model = "", account = "", label = ""
    var requests = 0, success = 0, input = 0, output = 0, cached = 0
    var attempts = 0, switches = 0, tracked = 0
    var first = 0, samples = 0, latency = 0
    var canceled = 0, limited = 0, missing = 0, last = 0
    var cacheRate: String { input > 0 ? String(format: "%.1f%%", Double(cached) * 100 / Double(input)) : "—" }
    var serviceRate: String { requests > canceled ? String(format: "%.1f%%", Double(success) * 100 / Double(requests - canceled)) : "—" }

    var tokens: Int { input + output }
    var rate: Double { requests == 0 ? 0 : Double(success) / Double(requests) }
    var percent: String { requests == 0 ? "—" : String(format: "%.1f%%", rate * 100) }
    var average: String { requests == 0 ? "—" : "\(latency / requests) ms" }
    var firstToken: String { samples == 0 ? "—" : "\(first / samples) ms" }
    var name: String { label.isEmpty ? (account.isEmpty ? "未分配" : account) : label }

    static func sum(_ rows: [Self]) -> Self {
        rows.reduce(into: Self()) { a, r in
            a.requests += r.requests
            a.attempts += r.attempts
            a.switches += r.switches
            a.tracked += r.tracked
            a.success += r.success
            a.input += r.input
            a.output += r.output
            a.cached += r.cached
            a.first += r.first
            a.samples += r.samples
            a.latency += r.latency
            a.canceled += r.canceled
            a.limited += r.limited
            a.missing += r.missing
            a.last = max(a.last, r.last)
        }
    }
}

struct UsageDashboard: View {
    @EnvironmentObject var state: AppState
    let span: String
    let overview: Bool
    @State private var loaded = ""
    @State private var historyKey = ""
    @State private var rows: [UsageRow] = []
    @State private var failed = false
    static let periods = [
        BGSegmentedOption(value: "today", title: "今日"), .init(value: "yesterday", title: "昨日"),
        .init(value: "7d", title: "近 7 天"), .init(value: "30d", title: "近 30 天"),
        .init(value: "all", title: "累计")
    ]

    var body: some View {
        VStack(spacing: 12) {
            if overview {
                let t = loaded == span && !failed ? UsageRow.sum(rows) : nil
                HStack(spacing: 10) {
                    tile("已启用账号", "\(state.accounts.filter(\.enabled).count) / \(state.accounts.count)", "person.2.fill", BGTheme.primary)
                    tile("今日请求", t.map { $0.requests.formatted() } ?? "—", "arrow.up.arrow.down", .blue)
                    tile("今日 Token", t.map { $0.requests > 0 && $0.missing == $0.requests ? "—" : usageNumber($0.tokens) } ?? "—", "bolt.fill", .purple)
                    tile("请求成功率", t?.percent ?? "—", "checkmark.circle.fill", BGTheme.primary)
                }
                AccountUsage(today: t == nil ? nil : rows)
            }
            if let warning = state.status?.usageWarning, !warning.isEmpty {
                Label(warning, systemImage: "exclamationmark.triangle").foregroundStyle(BGTheme.warning)
            }
            if failed {
                Label("用量暂时无法读取，请刷新状态重试", systemImage: "exclamationmark.circle")
                    .foregroundStyle(BGTheme.warning)
            } else if loaded != span {
                ProgressView().frame(height: 180)
            } else if overview {
                if !rows.isEmpty {
                    BGCard(padding: 14) { UsageTrend(rows: rows, period: span, compact: true) }
                }
            } else {
                BGCard {
                    VStack(spacing: 15) {
                        summary(UsageRow.sum(rows))
                        Divider()
                        UsageTrend(rows: rows, period: span)
                    }
                }
                UsageBreakdown(rows: rows, period: span)
            }
        }
        .task(id: span + state.usageKey) {
            do {
                let formatter = DateFormatter()
                formatter.locale = Locale(identifier: "en_US_POSIX")
                formatter.dateFormat = "yyyy-MM-dd"
                let date = formatter.string(from: Date())
                let key = "\(date)-\(state.usageRevision)"
                let incremental = span == "all" && loaded == span && key == historyKey
                let range = incremental ? "today" : span
                let data: [UsageRow] = try await state.ipc.request(path: "/admin/usage?range=\(range)")
                guard !Task.isCancelled else { return }
                if incremental {
                    rows = rows.filter { $0.slot != date } + data.map { row in
                        var current = row
                        current.slot = date
                        return current
                    }
                } else {
                    rows = data
                }
                historyKey = key
                loaded = span
                failed = false
            } catch { if !Task.isCancelled { failed = true } }
        }
    }

    private func tile(_ title: String, _ value: String, _ symbol: String, _ tint: Color) -> some View {
        BGCard(padding: 13) {
            VStack(alignment: .leading, spacing: 6) {
                HStack(spacing: 6) {
                    Image(systemName: symbol).foregroundStyle(tint)
                    Text(title).foregroundStyle(BGTheme.textSecondary)
                }.font(.system(size: 12, weight: .medium))
                Text(value).font(.system(size: 23, weight: .semibold, design: .rounded))
                    .monospacedDigit().lineLimit(1).minimumScaleFactor(0.7)
            }.frame(maxWidth: .infinity, alignment: .leading)
        }
    }

    private func summary(_ t: UsageRow) -> some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 10) {
                metric("总 Token", t.requests > 0 && t.missing == t.requests ? "—" : usageNumber(t.tokens), "输出 \(usageNumber(t.output))", BGTheme.primary)
                    .help("输入 \(t.input.formatted()) + 输出 \(t.output.formatted()) = \(t.tokens.formatted())")
                metric("非缓存输入", usageNumber(max(0, t.input - t.cached)), "总输入 \(usageNumber(t.input))")
                metric("缓存命中率", t.cacheRate, "命中 \(usageNumber(t.cached))")
                metric("请求次数", usageNumber(t.requests), "成功 \(t.success)")
                metric("请求成功率", t.percent, "服务成功率 \(t.serviceRate)")
                    .help("服务成功率排除客户端取消和中断（499），限流仍计入分母")
            }
            Text(t.tracked > 0 ? "已追踪对话请求 \(t.tracked) 次   ·   上游推理 \(t.attempts) 次   ·   切换账号 \(t.switches) 次" : "上游推理次数 —   ·   账号切换 —")
                .font(.caption).foregroundStyle(BGTheme.textSecondary)
                .help("上游次数包括重试和多轮工具调用。旧记录和媒体请求不参与该项统计。")
            HStack(spacing: 12) {
                Text("失败 \(t.requests - t.success - t.canceled - t.limited)   ·   取消 \(t.canceled)   ·   限流 \(t.limited)")
                if t.missing > 0 { Text("用量未返回 \(t.missing) 次").foregroundStyle(BGTheme.warning) }
                Spacer()
                Text("平均首字 \(t.firstToken)   ·   平均耗时 \(t.average)")
            }.font(.system(size: 11)).foregroundStyle(BGTheme.textSecondary)
        }
    }

    private func metric(_ name: String, _ value: String, _ note: String, _ tint: Color = BGTheme.textPrimary) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(name).font(.system(size: 12)).foregroundStyle(BGTheme.textSecondary)
            Text(value).font(.system(size: 22, weight: .semibold)).monospacedDigit().foregroundStyle(tint)
            Text(note).font(.system(size: 11)).foregroundStyle(BGTheme.textSecondary)
        }
        .lineLimit(1).minimumScaleFactor(0.8).frame(maxWidth: .infinity, alignment: .leading)
    }
}

private struct UsageTrend: View {
    let rows: [UsageRow]
    let period: String
    var compact = false
    @State private var unit = "Token"
    @State private var hover: Int?

    private var hourly: Bool { period == "today" || period == "yesterday" }

    private var slots: [String] {
        if hourly { return (0..<24).map { String(format: "%02d", $0) } }
        let f = DateFormatter()
        f.locale = Locale(identifier: "en_US_POSIX")
        f.dateFormat = "yyyy-MM-dd"
        let cal = Calendar.current
        let end = cal.startOfDay(for: Date())
        var days = period == "7d" ? 7 : 30
        if period == "all", let start = rows.map(\.slot).min().flatMap(f.date(from:)) {
            days = max(1, (cal.dateComponents([.day], from: start, to: end).day ?? 0) + 1)
        }
        return (0..<days).compactMap { cal.date(byAdding: .day, value: $0 + 1 - days, to: end).map(f.string(from:)) }
    }

    private func amount(_ rows: [UsageRow]) -> Int {
        let t = UsageRow.sum(rows)
        return unit == "Token" ? t.tokens : t.requests
    }

    var body: some View {
        let days = slots
        let monthly = days.count > 365
        let weekly = days.count > 60 && !monthly
        let mapping = Dictionary(uniqueKeysWithValues: days.enumerated().map { i, day in
            (day, monthly ? String(day.prefix(7)) : weekly ? days[i / 7 * 7] : day)
        })
        let labels = Array(Set(mapping.values)).sorted()
        let buckets = Dictionary(grouping: rows) { mapping[$0.slot] ?? $0.slot }
        let total = amount(rows)
        HStack(alignment: .top, spacing: 18) {
            VStack(alignment: .leading, spacing: 12) {
                HStack {
                    Text(compact ? "今日调用趋势" : monthly ? "月趋势" : weekly ? "周趋势" : "调用趋势").fontWeight(.semibold)
                    if let hover, labels.indices.contains(hover) {
                        let key = labels[hover]
                        Text("\(key)\(hourly ? ":00" : "")  ·  \(amount(buckets[key] ?? []).formatted()) \(unit)")
                            .font(.system(size: 11)).foregroundStyle(BGTheme.textSecondary)
                    }
                    Spacer()
                    BGSegmentedControl(options: [.init(value: "Token", title: "Token"), .init(value: "次", title: "请求")], selection: $unit)
                }
                if total == 0 {
                    Text(rows.isEmpty ? "所选时段暂无调用" : "暂无 Token 用量")
                        .foregroundStyle(BGTheme.textSecondary)
                        .frame(maxWidth: .infinity, minHeight: 98)
                        .background(BGTheme.surfaceSunken, in: RoundedRectangle(cornerRadius: 8))
                } else {
                    plot(labels, buckets).frame(height: 98)
                }
            }
            if !compact {
                Divider().frame(height: 140)
                VStack(spacing: 11) {
                    HStack {
                        Text("渠道占比").fontWeight(.semibold)
                        Spacer()
                        Text(unit).foregroundStyle(BGTheme.textSecondary)
                    }.frame(height: 24)
                    ForEach(usageProducts + (rows.contains { !usageProducts.contains($0.product) } ? [""] : []), id: \.self) { p in
                        let n = amount(rows.filter { p.isEmpty ? !usageProducts.contains($0.product) : $0.product == p })
                        let ratio = total > 0 ? Double(n) / Double(total) : 0
                        VStack(spacing: 5) {
                            HStack {
                                Circle().fill(BGTheme.channelColor(p)).frame(width: 7, height: 7)
                                Text(p.isEmpty ? "未分配" : AppState.productLabel(p))
                                Spacer()
                                Text(usageNumber(n)).help(n.formatted())
                                Text(total > 0 ? String(format: "%.1f%%", ratio * 100) : "—")
                                    .foregroundStyle(BGTheme.textSecondary).frame(width: 46, alignment: .trailing)
                            }.font(.system(size: 11)).monospacedDigit()
                            GeometryReader { g in
                                Capsule().fill(BGTheme.surfaceSunken)
                                Capsule().fill(BGTheme.channelColor(p)).frame(width: g.size.width * ratio)
                            }.frame(height: 4)
                        }
                    }
                }.frame(width: 228)
            }
        }.font(.system(size: 13))
    }

    private func plot(_ labels: [String], _ buckets: [String: [UsageRow]]) -> some View {
        let ticks = Array(stride(from: 0, to: labels.count, by: max(1, (labels.count + 6) / 7)))
        return Chart {
            ForEach(labels.indices, id: \.self) { index in
                let groups = Dictionary(grouping: buckets[labels[index]] ?? [], by: \.product)
                ForEach(groups.keys.sorted(), id: \.self) { p in
                    BarMark(x: .value("时段", index), y: .value("用量", amount(groups[p] ?? [])))
                        .foregroundStyle(BGTheme.channelColor(p))
                }
            }
            if let hover { RuleMark(x: .value("时段", hover)).foregroundStyle(BGTheme.textSecondary.opacity(0.5)) }
        }
        .chartXScale(domain: -0.5...(Double(labels.count) - 0.5))
        .chartXAxis {
            AxisMarks(values: ticks) { v in
                if let i = v.as(Int.self), labels.indices.contains(i) {
                    AxisValueLabel { Text(hourly ? "\(labels[i])时" : (labels[i].count == 7 ? labels[i] : String(labels[i].suffix(5)))) }
                }
            }
        }
        .chartYAxis { AxisMarks(position: .leading, values: .automatic(desiredCount: 3)) }
        .chartOverlay { proxy in
            GeometryReader { g in
                Rectangle().fill(.clear).contentShape(Rectangle()).onContinuousHover { phase in
                    if case .active(let location) = phase, let frame = proxy.plotFrame,
                       let x: Double = proxy.value(atX: location.x - g[frame].minX), labels.indices.contains(Int(x.rounded())) {
                        hover = Int(x.rounded())
                    } else { hover = nil }
                }
            }
        }
    }
}
