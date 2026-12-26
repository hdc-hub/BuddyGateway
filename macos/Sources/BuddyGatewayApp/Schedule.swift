import SwiftUI

enum DispatchMode: String, Codable, CaseIterable {
    case sequential, balanced, manual
    var title: String {
        switch self {
        case .sequential: return "顺序消耗"
        case .balanced: return "均衡轮询"
        case .manual: return "手动优先"
        }
    }
}

struct ChannelSchedule: Codable, Equatable {
    var mode: DispatchMode = .sequential
    var order: [String] = []
    var primary = ""
    var current = ""

    func resolved(_ accounts: [AccountInfo]) -> Self {
        let ids = accounts.map(\.id)
        var p = self
        p.order = order.filter { ids.contains($0) } + ids.filter { !order.contains($0) }
        if !ids.contains(p.primary) { p.primary = p.order.first ?? "" }
        if !ids.contains(p.current) { p.current = p.order.first ?? "" }
        return p
    }

    func role(for id: String) -> String {
        switch mode {
        case .balanced: return "轮询"
        case .manual: return id == primary ? "主用" : "备用"
        case .sequential: return id == current ? "主用" : "备用"
        }
    }
}

struct ScheduleBar: View {
    let accounts: [AccountInfo]
    let policy: ChannelSchedule
    let save: (ChannelSchedule) -> Void

    var body: some View {
        HStack(spacing: 12) {
            Label("调度策略", systemImage: "arrow.triangle.swap")
                .font(.system(size: 13, weight: .semibold))
            BGSegmentedControl(options: DispatchMode.allCases.map { .init(value: $0, title: $0.title) },
                selection: Binding(get: { policy.mode }, set: { value in
                    var next = policy
                    next.mode = value
                    save(next)
                }))
            if policy.mode == .manual {
                Picker("主账号", selection: Binding(get: { policy.primary }, set: { value in
                    var next = policy
                    next.primary = value
                    save(next)
                })) {
                    ForEach(accounts) { a in
                        Text("\(a.label) · \(a.email ?? a.id)").tag(a.id)
                    }
                }.frame(maxWidth: 230)
            }
            Spacer(minLength: 0)
            if accounts.count > 1 {
                Label("拖动排序", systemImage: "arrow.left.and.right")
                    .font(.system(size: 11)).foregroundStyle(BGTheme.textSecondary)
                    .help("拖动账号卡片改变顺序。顺序消耗会从新顺序的第一位开始，手动优先保留指定主账号。")
            }
        }
    }
}
