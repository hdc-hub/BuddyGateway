import SwiftUI

private struct BalanceSample: Decodable {
    let day, account: String
    let remaining: Double
    let opening: Double?
}

struct AccountUsage: View {
    @EnvironmentObject var state: AppState
    let today: [UsageRow]?
    @State private var extra: [UsageRow] = []
    @State private var history: [BalanceSample] = []
    @State private var selected: String?
    @State private var unavailable = false
    @State private var balanceError = false
    @State private var limit = 14

    var body: some View {
        BGCard(padding: 14) {
            VStack(alignment: .leading, spacing: 10) {
                HStack {
                    Label("今日账号用量", systemImage: "person.2").font(.system(size: 14, weight: .semibold))
                    Spacer()
                    Text("点击账号查看每日积分余额").foregroundStyle(BGTheme.textSecondary)
                }
                if unavailable && today == nil {
                    Text("今日用量暂不可用").foregroundStyle(BGTheme.warning)
                } else {
                    HStack {
                        Text("渠道 / 账号")
                        Spacer()
                        Text("调度").frame(width: 65)
                        Text("剩余积分").frame(width: 95, alignment: .trailing)
                        Text("请求").frame(width: 55, alignment: .trailing)
                        Text("Token").frame(width: 87, alignment: .trailing)
                        Text("今日最近调用").frame(width: 94, alignment: .trailing)
                    }.foregroundStyle(BGTheme.textSecondary)
                    ForEach(usageProducts, id: \.self) { p in
                        let users = state.accounts.filter { $0.product == p }
                        let policy = (state.status?.config.schedules?[p] ?? ChannelSchedule()).resolved(users)
                        ForEach(policy.order, id: \.self) { id in
                            if let account = users.first(where: { $0.id == id }) {
                                accountLine(account, policy)
                            }
                        }
                    }
                }
            }.font(.system(size: 12))
        }
        .task(id: state.usageKey + (today == nil ? "-extra" : "")) {
            guard today == nil else { return }
            do {
                let result: [UsageRow] = try await state.ipc.request(path: "/admin/usage?range=today")
                guard !Task.isCancelled else { return }
                extra = result
                unavailable = false
            } catch { if !Task.isCancelled { unavailable = true } }
        }
        .task(id: "\(selected ?? "")-\(state.usageRevision)-\((state.status?.uptimeSeconds ?? 0) / 60)") {
            guard selected != nil else { return }
            do {
                let result: [BalanceSample] = try await state.ipc.request(path: "/admin/balances")
                guard !Task.isCancelled else { return }
                history = result
                balanceError = false
            } catch { if !Task.isCancelled { balanceError = true } }
        }
    }

    @ViewBuilder
    private func accountLine(_ a: AccountInfo, _ policy: ChannelSchedule) -> some View {
        let t = UsageRow.sum((today ?? extra).filter { $0.product == a.product && $0.account == a.id })
        let role = a.enabled ? policy.role(for: a.id) : "停用"
        Button {
            selected = selected == a.id ? nil : a.id
            limit = 14
        } label: {
            HStack {
                Image(systemName: selected == a.id ? "chevron.down" : "chevron.right").font(.caption2).frame(width: 9)
                Circle().fill(BGTheme.channelColor(a.product)).frame(width: 7, height: 7)
                Text(AppState.productLabel(a.product)).frame(width: 93, alignment: .leading)
                Text(a.label).truncationMode(.middle).help(a.label)
                Spacer()
                Text(role).foregroundStyle(role == "主用" ? BGTheme.primary : BGTheme.textSecondary).frame(width: 65)
                Text(a.credits.displayText).frame(width: 95, alignment: .trailing)
                Text(t.requests.formatted()).frame(width: 55, alignment: .trailing)
                Text(t.requests > 0 && t.missing == t.requests ? "—" : usageNumber(t.tokens))
                    .frame(width: 87, alignment: .trailing).help(t.tokens.formatted())
                Text(t.last == 0 ? "—" : Date(timeIntervalSince1970: Double(t.last)/1000).formatted(.dateTime.hour().minute().second()))
                    .frame(width: 94, alignment: .trailing)
            }.lineLimit(1).monospacedDigit().contentShape(Rectangle())
        }.buttonStyle(.plain)
        if selected == a.id { balances(a.id) }
    }

    private func balances(_ id: String) -> some View {
        let samples = history.filter { $0.account == id }
        return VStack(alignment: .leading, spacing: 6) {
            Text("每日首次 → 末次有效余额 · 净变动包含充值和其他客户端用量，旧记录缺失项显示 —")
                .foregroundStyle(BGTheme.textSecondary)
            if balanceError { Text("余额记录暂不可用") }
            else if samples.isEmpty { Text("暂无有效余额快照") }
            ForEach(0..<min(limit, samples.count), id: \.self) { i in
                HStack {
                    Text(samples[i].day)
                    Spacer()
                    Text(samples[i].opening.map { String(format: "%.2f →", $0) } ?? "— →")
                    Text(String(format: "%.2f 积分", samples[i].remaining))
                    if let opening = samples[i].opening {
                        Text(String(format: "%+.2f", samples[i].remaining - opening))
                            .frame(width: 85, alignment: .trailing)
                    } else { Text("—").frame(width: 85, alignment: .trailing) }
                }.monospacedDigit()
            }
            if samples.count > limit { Button("更早记录") { limit += 30 }.buttonStyle(.link) }
        }.padding(10).background(BGTheme.surfaceSunken, in: RoundedRectangle(cornerRadius: 8))
    }
}
