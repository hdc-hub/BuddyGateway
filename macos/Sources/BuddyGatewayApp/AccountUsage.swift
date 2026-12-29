import SwiftUI

struct AccountUsage: View {
    @EnvironmentObject var state: AppState
    let today: [UsageRow]?
    @State private var selected: AccountInfo?

    var body: some View {
        let byAccount = Dictionary(grouping: today ?? [], by: \.account)
        BGCard(padding: 14) {
            VStack(alignment: .leading, spacing: 8) {
                HStack {
                    Label("账号与积分", systemImage: "person.2").font(.system(size: 14, weight: .semibold))
                    Spacer()
                    if !state.accounts.isEmpty {
                        Text("点击账号查看积分明细").foregroundStyle(BGTheme.textSecondary)
                    }
                }
                if state.accounts.isEmpty {
                    Text(state.isInitialLoading ? "正在载入账号…" : "从左侧选择渠道，添加第一个账号")
                        .foregroundStyle(BGTheme.textSecondary).frame(maxWidth: .infinity, minHeight: 54)
                } else {
                    HStack(spacing: 8) {
                        Text("渠道 / 账号")
                        Spacer()
                        Text("调度").frame(width: 38)
                        Text("剩余积分").frame(width: 80, alignment: .trailing)
                        Text("最近到期").frame(width: 120, alignment: .trailing)
                        Text("请求").frame(width: 48, alignment: .trailing)
                        Text("Token").frame(width: 62, alignment: .trailing)
                        Text("最近调用").frame(width: 62, alignment: .trailing)
                        Color.clear.frame(width: 8, height: 1)
                    }.foregroundStyle(BGTheme.textSecondary)
                    ForEach(usageProducts, id: \.self) { p in
                        let users = state.accounts.filter { $0.product == p }
                        let policy = (state.status?.config.schedules?[p] ?? ChannelSchedule()).resolved(users)
                        ForEach(policy.order, id: \.self) { id in
                            if let a = users.first(where: { $0.id == id }) {
                                Divider().overlay(BGTheme.border)
                                accountLine(a, policy, UsageRow.sum((byAccount[id] ?? []).filter { $0.product == p }))
                            }
                        }
                    }
                }
            }.font(.system(size: 12))
        }
        .sheet(item: $selected) { CreditDetails(accountID: $0.id) }
    }

    private func accountLine(_ a: AccountInfo, _ policy: ChannelSchedule, _ t: UsageRow) -> some View {
        let role = a.enabled ? policy.role(for: a.id) : "停用"
        let date = Date(timeIntervalSince1970: Double(t.last) / 1000)
        return Button {
            selected = a
        } label: {
            HStack(spacing: 8) {
                Circle().fill(BGTheme.channelColor(a.product)).frame(width: 7, height: 7)
                Text(AppState.productLabel(a.product)).frame(width: 94, alignment: .leading)
                Text(a.label).truncationMode(.middle).help(a.label)
                Spacer(minLength: 0)
                Text(role).foregroundStyle(role == "主用" ? BGTheme.primary : BGTheme.textSecondary).frame(width: 38)
                Text(a.credits.balanceText).fontWeight(.medium)
                    .foregroundStyle(a.isExhausted ? BGTheme.danger : BGTheme.textPrimary)
                    .frame(width: 80, alignment: .trailing).help(a.credits.displayText)
                Group {
                    if !(a.credits.lastError ?? "").isEmpty {
                        Text("未更新").foregroundStyle(BGTheme.warning)
                    } else if let lot = a.credits.nextExpiry {
                        ExpiryLabel(lot: lot, compact: true)
                    } else {
                        Text("—").foregroundStyle(BGTheme.textTertiary)
                    }
                }.frame(width: 120, alignment: .trailing)
                Text(today == nil ? "—" : t.requests.formatted()).frame(width: 48, alignment: .trailing)
                Text(today == nil || (t.requests > 0 && t.missing == t.requests) ? "—" : usageNumber(t.tokens))
                    .frame(width: 62, alignment: .trailing).help(t.tokens.formatted())
                Text(t.last == 0 ? "—" : date.formatted(.dateTime.hour().minute().second()))
                    .frame(width: 62, alignment: .trailing)
                Image(systemName: "chevron.right").foregroundStyle(BGTheme.textTertiary).font(.caption2).frame(width: 8)
            }.lineLimit(1).minimumScaleFactor(0.85).monospacedDigit().contentShape(Rectangle())
        }.buttonStyle(.plain)
    }
}
