import SwiftUI
import UniformTypeIdentifiers
import AppKit

private enum Dimension: String, CaseIterable {
    case model = "模型", channel = "渠道", account = "账号"
}

private enum Column: String, CaseIterable {
    case calls = "请求", input = "输入", output = "输出", total = "总 Token", percent = "成功率"
    var width: CGFloat {
        switch self {
        case .calls: return 57
        case .percent: return 69
        case .total: return 85
        default: return 71
        }
    }
    func number(_ row: UsageRow) -> Double {
        switch self {
        case .calls: return Double(row.requests)
        case .input: return Double(row.input)
        case .output: return Double(row.output)
        case .total: return Double(row.tokens)
        case .percent: return row.rate
        }
    }
}

private struct GroupKey: Hashable {
    let product: String
    let name: String
}

private struct UsageGroup: Identifiable {
    let id: GroupKey
    let title: String
    let total: UsageRow
    let rows: [UsageRow]
}

struct UsageBreakdown: View {
    @EnvironmentObject var state: AppState
    let rows: [UsageRow]
    let period: String
    @State private var dimension: Dimension = .model
    @State private var product = ""
    @State private var search = ""
    @State private var column: Column = .total
    @State private var descending = true
    @State private var expanded: Set<GroupKey> = []
    @State private var limit = 10

    private var filtered: [UsageRow] {
        let query = search.trimmingCharacters(in: .whitespacesAndNewlines)
        return rows.filter {
            (product.isEmpty || $0.product == product) && (query.isEmpty || $0.model.localizedCaseInsensitiveContains(query))
        }
    }

    private func groups(_ data: [UsageRow], by mode: Dimension) -> [UsageGroup] {
        let buckets = Dictionary(grouping: data) { row in
            GroupKey(product: row.product, name: mode == .model ? row.model : mode == .account ? row.account : "")
        }
        return buckets.map { key, list in
            let name: String
            switch mode {
            case .model: name = key.name.isEmpty ? "未知模型" : key.name
            case .account: name = list.last?.name ?? "未分配"
            case .channel: name = key.product.isEmpty ? "未分配" : AppState.productLabel(key.product)
            }
            return UsageGroup(id: key, title: name, total: UsageRow.sum(list), rows: list)
        }.sorted { a, b in
            let x = column.number(a.total), y = column.number(b.total)
            if x == y { return (a.title, a.id.product, a.id.name) < (b.title, b.id.product, b.id.name) }
            return descending ? x > y : x < y
        }
    }

    var body: some View {
        let data = filtered
        let list = groups(data, by: dimension)
        BGCard(padding: 14) {
            VStack(spacing: 10) {
                HStack(spacing: 8) {
                    Text("用量明细").font(.system(size: 14, weight: .semibold))
                    BGSegmentedControl(options: Dimension.allCases.map { .init(value: $0, title: "按" + $0.rawValue) }, selection: $dimension)
                    Spacer(minLength: 0)
                    Picker("渠道", selection: $product) {
                        Text("全部渠道").tag("")
                        ForEach(usageProducts, id: \.self) { p in Text(AppState.productLabel(p)).tag(p) }
                    }.labelsHidden().frame(width: 126)
                    TextField("搜索模型", text: $search).textFieldStyle(.roundedBorder).frame(maxWidth: 148)
                    Button { export(list) } label: { Label("CSV", systemImage: "square.and.arrow.up") }
                        .buttonStyle(BGButtonStyle(variant: .outline, size: .xs))
                        .disabled(list.isEmpty).help("导出筛选后的全部汇总行")
                }
                HStack(spacing: 4) {
                    Text(dimension == .channel ? "渠道" : "\(dimension.rawValue) / 渠道")
                    Spacer(minLength: 0)
                    ForEach(Column.allCases, id: \.self) { c in
                        Button {
                            descending = column == c ? !descending : true
                            column = c
                        } label: {
                            HStack(spacing: 2) {
                                Text(c.rawValue)
                                if c == column { Image(systemName: descending ? "chevron.down" : "chevron.up").font(.system(size: 9)) }
                            }.frame(width: c.width, alignment: .trailing)
                        }.buttonStyle(.plain)
                    }
                }.foregroundStyle(BGTheme.textSecondary).padding(.vertical, 7)
                    .background(BGTheme.surfaceSunken, in: RoundedRectangle(cornerRadius: 6))
                if list.isEmpty {
                    Text(rows.isEmpty ? "所选时段暂无调用" : "没有符合筛选条件的调用")
                        .foregroundStyle(BGTheme.textSecondary).padding(.vertical, 8)
                }
                ForEach(list.prefix(limit)) { item in
                    line(item, child: false)
                    if dimension == .model && expanded.contains(item.id) {
                        ForEach(groups(item.rows, by: .account)) { line($0, child: true) }
                    }
                }
                if list.count > limit {
                    Button("再显示 \(min(20, list.count - limit)) 项") { limit += 20 }.buttonStyle(.link)
                }
                Divider()
                HStack(spacing: 4) {
                    Text("合计 · \(list.count) 项")
                    Spacer()
                    values(UsageRow.sum(data))
                }.fontWeight(.semibold)
            }.font(.system(size: 12)).lineLimit(1)
        }
        .onChange(of: dimension) { _, _ in limit = 10; expanded.removeAll() }
    }

    private func line(_ item: UsageGroup, child: Bool) -> some View {
        let account = dimension == .account || child
        let p = item.id.product
        let info = account ? state.accounts.first { $0.product == p && $0.id == item.id.name } : nil
        return HStack(spacing: 4) {
            if dimension == .model && !child {
                Button {
                    if !expanded.insert(item.id).inserted { expanded.remove(item.id) }
                } label: {
                    Image(systemName: expanded.contains(item.id) ? "chevron.down" : "chevron.right")
                        .font(.system(size: 10)).frame(width: 16, height: 22).contentShape(Rectangle())
                }.buttonStyle(.plain).help("查看各账号用量")
            }
            if child { Image(systemName: "arrow.turn.down.right").padding(.leading, 16).foregroundStyle(BGTheme.textSecondary) }
            Circle().fill(BGTheme.channelColor(p)).frame(width: 7, height: 7)
            VStack(alignment: .leading, spacing: 2) {
                Text(item.title).fontWeight(child ? .regular : .medium).truncationMode(.middle).help(item.title)
                if dimension != .channel {
                    let label = p.isEmpty ? "未分配" : AppState.productLabel(p)
                    Text(label + (info.map { "  ·  当前积分 " + $0.credits.displayText } ?? ""))
                        .font(.system(size: 11)).foregroundStyle(BGTheme.textSecondary)
                }
            }
            Spacer(minLength: 0)
            values(item.total)
        }.frame(minHeight: 20)
        .help("缓存命中 \(item.total.cached.formatted()) Token，平均首字 \(item.total.firstToken)，平均耗时 \(item.total.average)")
    }

    private func values(_ t: UsageRow) -> some View {
        ForEach(Column.allCases, id: \.self) { c in
            let n = Int(c.number(t))
            Text(c == .percent ? t.percent : (c != .calls && t.missing == t.requests && t.requests > 0 ? "—" : usageNumber(n)))
                .monospacedDigit().foregroundStyle(c == .total ? BGTheme.primary : BGTheme.textPrimary)
                .frame(width: c.width, alignment: .trailing)
                .help(c == .percent ? "\(t.success) / \(t.requests)" : n.formatted())
        }
    }

    private func export(_ list: [UsageGroup]) {
        let panel = NSSavePanel()
        panel.allowedContentTypes = [.commaSeparatedText]
        panel.nameFieldStringValue = "BuddyGateway-\(period)-\(dimension.rawValue).csv"
        guard panel.runModal() == .OK, let url = panel.url else { return }
        func csv(_ field: String) -> String {
            let start = field.trimmingCharacters(in: .whitespacesAndNewlines).prefix(1)
            let safe = ["=", "+", "-", "@"].contains(String(start)) ? "'" + field : field
            return "\"" + safe.replacingOccurrences(of: "\"", with: "\"\"") + "\""
        }
        var lines = ["渠道,分组,请求,成功,失败,取消,限流,未返回用量,输入,输出,总Token,缓存命中,平均首字,平均耗时"]
        for item in list {
            let t = item.total
            let fields = [AppState.productLabel(item.id.product), item.title, String(t.requests), String(t.success),
                          String(t.requests - t.success - t.canceled - t.limited), String(t.canceled), String(t.limited), String(t.missing), String(t.input), String(t.output), String(t.tokens),
                          String(t.cached), t.firstToken, t.average]
            lines.append(fields.map(csv).joined(separator: ","))
        }
        do {
            try ("\u{feff}" + lines.joined(separator: "\r\n")).write(to: url, atomically: true, encoding: .utf8)
        } catch { state.flashBanner("CSV 导出失败，\(error.localizedDescription)", isError: true) }
    }
}
