import Foundation

struct GatewayConfig: Codable, Equatable {
    var schedules: [String: ChannelSchedule]?
    var host: String
    var port: Int
    var workbuddyApiKey: String
    var workbuddyAiApiKey: String
    var qwenworkApiKey: String
    var qwenworkIntlApiKey: String?
    var requireApiKey: Bool
    var desensitize: Bool
    var routeOverrides: [String: String]?
    // Legacy unified key (optional, config may omit).
    var apiKey: String?
}

struct GatewayStatus: Codable, Equatable {
    var usageWarning: String?
    var running: Bool
    var address: String
    var lastError: String?
    var uptimeSeconds: Int64
    var memoryMB: Double
    var totalRequests: Int64
    var successRequests: Int64
    var totalPromptTokens: Int64
    var totalOutputTokens: Int64
    var workbuddyAccounts: Int
    var codebuddyAccounts: Int
    var qwenworkAccounts: Int
    var qwenworkIntlAccounts: Int?
    var workbuddyModels: Int
    var codebuddyModels: Int
    var qwenworkModels: Int
    var qwenworkIntlModels: Int?
    var workbuddyMedia: Int?
    var codebuddyMedia: Int?
    var qwenworkMedia: Int?
    var qwenworkIntlMedia: Int?
    var workbuddyExcluded: Int?
    var codebuddyExcluded: Int?
    var qwenworkExcluded: Int?
    var qwenworkIntlExcluded: Int?
    var config: GatewayConfig

    static func == (lhs: GatewayStatus, rhs: GatewayStatus) -> Bool {
        lhs.usageWarning == rhs.usageWarning &&
        lhs.running == rhs.running &&
        lhs.address == rhs.address &&
        lhs.lastError == rhs.lastError &&
        (lhs.uptimeSeconds / 60) == (rhs.uptimeSeconds / 60) &&
        Int(lhs.memoryMB.rounded()) == Int(rhs.memoryMB.rounded()) &&
        lhs.totalRequests == rhs.totalRequests &&
        lhs.successRequests == rhs.successRequests &&
        lhs.totalPromptTokens == rhs.totalPromptTokens &&
        lhs.totalOutputTokens == rhs.totalOutputTokens &&
        lhs.workbuddyAccounts == rhs.workbuddyAccounts &&
        lhs.codebuddyAccounts == rhs.codebuddyAccounts &&
        lhs.qwenworkAccounts == rhs.qwenworkAccounts &&
        lhs.qwenworkIntlAccounts == rhs.qwenworkIntlAccounts &&
        lhs.workbuddyModels == rhs.workbuddyModels &&
        lhs.codebuddyModels == rhs.codebuddyModels &&
        lhs.qwenworkModels == rhs.qwenworkModels &&
        lhs.qwenworkIntlModels == rhs.qwenworkIntlModels &&
        lhs.workbuddyMedia == rhs.workbuddyMedia &&
        lhs.codebuddyMedia == rhs.codebuddyMedia &&
        lhs.qwenworkMedia == rhs.qwenworkMedia &&
        lhs.qwenworkIntlMedia == rhs.qwenworkIntlMedia &&
        lhs.workbuddyExcluded == rhs.workbuddyExcluded &&
        lhs.codebuddyExcluded == rhs.codebuddyExcluded &&
        lhs.qwenworkExcluded == rhs.qwenworkExcluded &&
        lhs.qwenworkIntlExcluded == rhs.qwenworkIntlExcluded &&
        lhs.config == rhs.config
    }

    var formattedUptime: String {
        let s = max(0, uptimeSeconds)
        let days = s / 86400
        let hours = (s % 86400) / 3600
        let mins = (s % 3600) / 60
        if days > 0 { return "\(days) 天 \(hours) 小时" }
        if hours > 0 { return "\(hours) 小时 \(mins) 分" }
        return "\(max(1, mins)) 分钟"
    }
}

struct ModelInfo: Codable, Identifiable, Hashable {
    var id: String
    var upstreamId: String?
    var name: String
    var product: String
    var site: String
    var credits: String?
    var creditMultiplier: Double?
    var free: Bool
    var description: String?
    var maxInputTokens: Int?
    var maxOutputTokens: Int?
    var supportsImages: Bool
    var supportsTools: Bool
    var supportsReasoning: Bool
    var category: String?

    var formattedContext: String {
        guard let n = maxInputTokens, n > 0 else { return "-" }
        if n >= 1_000_000 {
            let m = Double(n) / 1_000_000.0
            return m == floor(m) ? "\(Int(m))M" : String(format: "%.1fM", m)
        }
        return "\(n / 1000)K"
    }

    var formattedCredits: String {
        if free { return "免费" }
        if let c = credits, !c.isEmpty, c != "-" { return c }
        return "-"
    }
}

// ModelView = ModelInfo + availability probe state (from /admin/models/channels).
struct ModelView: Codable, Identifiable, Hashable {
    var id: String
    var upstreamId: String?
    var name: String
    var product: String
    var site: String
    var credits: String?
    var creditMultiplier: Double?
    var free: Bool
    var description: String?
    var maxInputTokens: Int?
    var maxOutputTokens: Int?
    var supportsImages: Bool
    var supportsTools: Bool
    var supportsReasoning: Bool
    var category: String?
    var status: String          // "ok" | "unprobed" | "unavailable" | "transient"
    var statusText: String
    var alsoOnOther: Bool

    var formattedContext: String {
        guard let n = maxInputTokens, n > 0 else { return "-" }
        if n >= 1_000_000 {
            let m = Double(n) / 1_000_000.0
            return m == floor(m) ? "\(Int(m))M" : String(format: "%.1fM", m)
        }
        return "\(n / 1000)K"
    }
    var formattedCredits: String {
        if free { return "免费" }
        if let c = credits, !c.isEmpty, c != "-" { return c }
        return "-"
    }
    var statusColor: String {
        switch status {
        case "ok": return "green"
        case "unavailable": return "red"
        case "transient": return "orange"
        default: return "gray"
        }
    }
}

struct ChannelModels: Codable, Equatable {
    var product: String
    var chat: [ModelView]
    var media: [ModelView]
    var unavailable: [ModelView]
    var chatTotal: Int
    var mediaTotal: Int
    var unavailableCount: Int
    var staticExcludedCount: Int
}

struct ChannelModelsResponse: Codable, Equatable {
    var workbuddy: ChannelModels
    var workbuddyAi: ChannelModels
    var qwenwork: ChannelModels
    var qwenworkIntl: ChannelModels?
    var byAccount: [String: ChannelModels]?
    var quickCount: Int?
    var fullCount: Int?
    var probeStatuses: [String: [String: ModelStatus]]?
}

struct ModelStatus: Codable, Equatable {
    var available: Bool
    var reason: String?
    var checkedAt: Int64?
    var detail: String?
}

struct ProbeOutcome: Codable {
    var accountId: String
    var modelId: String
    var status: String
    var statusText: String
    var latencyMs: Int64
}

struct ProbeProgress: Codable {
    let Total, Done, Success, Attempts: Int
    let Model: String
}

struct ProbeResponse: Codable {
    var stopped: Bool?
    var progress: ProbeProgress?
    var ok: Bool
    var outcomes: [ProbeOutcome]?
    var group: ChannelModels?
    var error: String?
}

struct CreditsSnapshot: Codable, Equatable {
    var remaining: Double?
    var total: Double?
    var used: Double?
    var unlimited: Bool?
    var updatedAt: Int64?
    var lastError: String?
    var packageCount: Int?
    var lots: [CreditLot]?
    var incomplete: Bool?

    var balanceText: String {
        if unlimited == true { return "无限" }
        guard let remaining else { return "—" }
        return CreditLot.amount(remaining)
    }

    var nextExpiry: CreditLot? {
        guard incomplete != true, unlimited != true, let lots,
              var next = lots.first(where: { $0.expiresAt != nil && $0.remaining > 0 }) else { return nil }
        next.remaining = lots.filter { $0.expiresAt == next.expiresAt }.reduce(0) { $0 + $1.remaining }
        return next
    }

    var displayText: String {
        if unlimited == true { return "无限" }
        if let rem = remaining {
            if let tot = total, tot > 0 {
                return String(format: "%.1f / %.0f", rem, tot)
            }
            return String(format: "%.1f", rem)
        }
        if let err = lastError, !err.isEmpty { return "查询失败" }
        return "-"
    }
}

struct AccountInfo: Codable, Identifiable, Equatable {
    var id: String
    var label: String
    var product: String
    var site: String
    var enabled: Bool
    var userId: String?
    var userName: String?
    var email: String?
    var enterpriseId: String?
    var domain: String?
    var hasRefreshToken: Bool
    var tokenExpiresAt: Int64
    var createdAt: Int64
    var updatedAt: Int64
    var lastError: String?
    var cooldownUntil: Int64?
    var credits: CreditsSnapshot
    var models: [ModelInfo]
    var modelsUpdatedAt: Int64?
    var modelsSource: String?
    var health: String?
    var catalogWarning: String?

    var refreshWarnings: [String] {
        var result: [String] = []
        if !(lastError ?? "").isEmpty || needsRelogin { result.append("登录状态异常") }
        if !(credits.lastError ?? "").isEmpty { result.append("积分未更新") }
        if !(catalogWarning ?? "").isEmpty { result.append("模型目录未更新") }
        return result
    }

    var siteLabel: String {
        site == "domestic" ? "国内站" : "国际站"
    }

    var tokenExpiryText: String {
        guard tokenExpiresAt > 0 else { return "未知" }
        let remSec = Double(tokenExpiresAt) / 1000.0 - Date().timeIntervalSince1970
        if remSec <= 0 { return hasRefreshToken ? "待自动刷新" : "已过期" }
        let hours = Int(remSec / 3600)
        if hours >= 24 { return "\(hours / 24) 天" }
        if hours >= 1 { return "\(hours) 小时" }
        return "\(max(1, Int(remSec / 60))) 分钟"
    }

    var needsRelogin: Bool {
        if let health, health != "disabled" { return health == "login" }
        let combined = ((lastError ?? "") + " " + (credits.lastError ?? "")).lowercased()
        guard !combined.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return false }
        return combined.contains("refresh token")
            || combined.contains("token refresh failed")
            || combined.contains("invalid_grant")
            || combined.contains("invalid_token")
            || combined.contains("revoked")
            || combined.contains("session not active")
            || combined.contains("http 401")
            || combined.contains("(401)")
            || combined.contains("authorization required")
    }

    var isExhausted: Bool {
        guard let rem = credits.remaining else { return false }
        return rem <= 0 && credits.unlimited != true
    }

    var tokenExpiringSoon: Bool {
        guard tokenExpiresAt > 0 else { return false }
        let remSec = Double(tokenExpiresAt) / 1000.0 - Date().timeIntervalSince1970
        return remSec > 0 && remSec < 24 * 3600
    }

    var creditRatio: Double? {
        guard credits.unlimited != true,
              let rem = credits.remaining,
              let tot = credits.total,
              tot > 0 else { return nil }
        return min(max(rem / tot, 0), 1)
    }

    var avatarInitials: String {
        let raw = [label, userName, email, userId]
            .compactMap { $0?.trimmingCharacters(in: .whitespacesAndNewlines) }
            .first { !$0.isEmpty } ?? "U"
        let chars = Array(raw.filter { !$0.isWhitespace })
        if chars.isEmpty { return "U" }
        return String(chars.prefix(2)).uppercased()
    }
}

struct AccountsResponse: Codable {
    var accounts: [AccountInfo]
}

struct OAuthStartResponse: Codable {
    var ok: Bool
    var sessionId: String?
    var authUrl: String?
    var product: String?
    var site: String?
    var error: String?
}

struct SyncResponse: Decodable {
    let ok: Bool
    let account: AccountInfo
}

struct OAuthPollResponse: Codable {
    var created: Bool?
    var status: String
    var message: String?
    var account: AccountInfo?
}

struct AccountTestResponse: Codable, Equatable {
    var ok: Bool
    var latencyMs: Int64?
    var firstTokenMs: Int64?
    var reply: String?
    var error: String?
}

struct SimpleOKResponse: Codable {
    var ok: Bool?
    var error: String?
}
