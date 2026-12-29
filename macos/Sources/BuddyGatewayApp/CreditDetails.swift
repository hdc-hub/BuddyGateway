import SwiftUI

struct CreditLot: Codable, Equatable {
    let source: String
    var remaining: Double
    let expiresAt: Int64?
    let cycleEnd: Int64?

    static func amount(_ value: Double) -> String {
        if value > 0 && value < 0.005 { return "<0.01" }
        return value.formatted(.number.precision(.fractionLength(0...2)))
    }

    var expiry: Date? { expiresAt.map { Date(timeIntervalSince1970: Double($0) / 1000) } }

    var deadline: String {
        if let expiry { return expiry.formatted(date: .numeric, time: .standard) }
        if let cycleEnd {
            let end = Date(timeIntervalSince1970: Double(cycleEnd) / 1000)
            return "本周期至 " + end.formatted(date: .numeric, time: .shortened)
        }
        return "未知"
    }

    var tint: Color {
        guard let expiry else { return BGTheme.textSecondary }
        let cal = Calendar.current
        if expiry <= Date() || cal.isDateInToday(expiry) { return BGTheme.danger }
        let days = cal.dateComponents([.day], from: cal.startOfDay(for: Date()), to: cal.startOfDay(for: expiry)).day
        return (days ?? 4) <= 3 ? BGTheme.warning : BGTheme.textSecondary
    }
}

struct ExpiryLabel: View {
    let lot: CreditLot
    var compact = false

    var body: some View {
        if let date = lot.expiry {
            let when = Calendar.current.isDateInToday(date) ? "今天" :
                Calendar.current.isDateInTomorrow(date) ? "明天" : date.formatted(.dateTime.month(.twoDigits).day(.twoDigits))
            let amount = CreditLot.amount(lot.remaining)
            Text(date <= Date() ? "已到期，待刷新" : compact ? "\(amount) · \(when)" : "\(amount) 积分\(when)到期")
                .foregroundStyle(lot.tint).lineLimit(1).help(lot.deadline)
        }
    }
}

private struct BalanceSample: Decodable {
    let day, account: String
    let remaining: Double
    let opening: Double?
}

struct CreditDetails: View {
    @EnvironmentObject var state: AppState
    @Environment(\.dismiss) private var dismiss
    let accountID: String
    @State private var tab = "lots"
    @State private var history: [BalanceSample]?
    @State private var failed = false
    @State private var limit = 14

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            HStack {
                Text("积分详情").font(.title3.bold())
                Spacer()
                Button("完成") { dismiss() }.keyboardShortcut(.cancelAction)
            }
            if let a = state.accounts.first(where: { $0.id == accountID }) {
                let c = a.credits
                let syncing = state.syncingAccountIds.contains(accountID)
                HStack {
                    VStack(alignment: .leading, spacing: 5) {
                        Text(a.label).fontWeight(.semibold).lineLimit(1)
                        Text("\(AppState.productLabel(a.product)) · \(a.siteLabel)").foregroundStyle(BGTheme.textSecondary)
                    }
                    Spacer()
                    VStack(alignment: .trailing, spacing: 3) {
                        Text("剩余积分")
                        if let total = c.total, total > 0, c.unlimited != true {
                            Text("共 \(CreditLot.amount(total))").font(.caption)
                        }
                    }.foregroundStyle(BGTheme.textSecondary)
                    Text(c.balanceText).font(.system(size: 24, weight: .semibold, design: .rounded)).foregroundStyle(BGTheme.primary)
                }
                BGSegmentedControl(options: [.init(value: "lots", title: "积分明细"), .init(value: "history", title: "历史余额")], selection: $tab)
                if !(c.lastError ?? "").isEmpty {
                    Text("积分未更新，以下为上次记录").foregroundStyle(BGTheme.warning)
                } else if c.incomplete == true {
                    Text("仅获取到部分积分记录，余额和明细可能不完整").foregroundStyle(BGTheme.warning)
                }
                ScrollView {
                    if tab == "history" { balances } else { lots(a) }
                }.frame(maxWidth: .infinity, maxHeight: .infinity)
                Divider()
                HStack {
                    if let ms = c.updatedAt, ms > 0 {
                        Text("更新于 " + Date(timeIntervalSince1970: Double(ms)/1000).formatted(date: .abbreviated, time: .shortened))
                            .foregroundStyle(BGTheme.textSecondary)
                    }
                    Spacer()
                    Button {
                        Task { await state.syncAccount(accountID) }
                    } label: {
                        Label(syncing ? "刷新中…" : "刷新", systemImage: "arrow.clockwise")
                    }.disabled(syncing)
                }
            } else {
                Text("账号已移除")
                Spacer()
            }
        }
        .font(.system(size: 12)).padding(20).frame(width: 510, height: 440)
        .background(BGTheme.canvas)
        .task(id: "\(tab)-\(state.accounts.first { $0.id == accountID }?.credits.updatedAt ?? 0)") {
            guard tab == "history" else { return }
            do {
                let result: [BalanceSample] = try await state.ipc.request(path: "/admin/balances")
                guard !Task.isCancelled else { return }
                history = result.filter { $0.account == accountID }
                failed = false
            } catch { if !Task.isCancelled { failed = true } }
        }
    }

    @ViewBuilder
    private func lots(_ a: AccountInfo) -> some View {
        if let items = a.credits.lots, !items.isEmpty {
            LazyVStack(spacing: 9) {
                HStack {
                    Text("积分来源")
                    Spacer()
                    Text("剩余").frame(width: 82, alignment: .trailing)
                    Text("到期时间 / 周期").frame(width: 189, alignment: .trailing)
                }.foregroundStyle(BGTheme.textSecondary)
                ForEach(items.indices, id: \.self) { i in
                    let item = items[i]
                    Divider()
                    HStack {
                        Text(item.source).lineLimit(2).help(item.source)
                        Spacer()
                        Text(CreditLot.amount(item.remaining)).frame(width: 82, alignment: .trailing)
                        Text(item.deadline).foregroundStyle(item.tint).frame(width: 189, alignment: .trailing)
                    }.monospacedDigit()
                }
            }
        } else {
            Text(a.product.hasPrefix("qwenwork") ? "此渠道仅提供余额，可切换至历史余额查看变化。" :
                 a.isExhausted ? "暂无剩余积分" : "暂无可用的分包明细，可刷新后查看。")
                .foregroundStyle(BGTheme.textSecondary).frame(maxWidth: .infinity, minHeight: 110)
        }
    }

    private var balances: some View {
        LazyVStack(alignment: .leading, spacing: 8) {
            Text("每日首次 → 末次有效余额 · 净变动包含充值和其他客户端用量")
                .foregroundStyle(BGTheme.textSecondary)
            if failed { Text("余额记录暂不可用") }
            else if let history {
                if history.isEmpty { Text("暂无有效余额快照") }
                ForEach(history.prefix(limit), id: \.day) { sample in
                    HStack {
                        Text(sample.day)
                        Spacer()
                        Text(sample.opening.map { String(format: "%.2f →", $0) } ?? "— →")
                        Text(String(format: "%.2f 积分", sample.remaining))
                        if let opening = sample.opening {
                            Text(String(format: "%+.2f", sample.remaining - opening)).frame(width: 85, alignment: .trailing)
                        } else { Text("—").frame(width: 85, alignment: .trailing) }
                    }.monospacedDigit()
                }
                if history.count > limit { Button("更早记录") { limit += 30 }.buttonStyle(.link) }
            } else { ProgressView() }
        }
    }
}
