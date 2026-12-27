struct ChannelDefinition {
    let id, title, path, model, fast, image: String

    static let all = [
        ChannelDefinition(id: "workbuddy", title: "WorkBuddy", path: "/workbuddy/v1", model: "glm-5.4", fast: "minimax-m3.1-flash", image: "hunyuan-image-alpha"),
        ChannelDefinition(id: "codebuddy", title: "WorkBuddy AI", path: "/workbuddy-ai/v1", model: "gpt-5.6-sol", fast: "gpt-5.6-luna", image: "hy-image-3.5"),
        ChannelDefinition(id: "qwenwork", title: "QwenWork", path: "/qwenwork/v1", model: "qwen4-max", fast: "qwenwork-standard", image: ""),
        ChannelDefinition(id: "qwenwork-intl", title: "QwenWork 国际", path: "/qwenwork-intl/v1", model: "qwork-ultimate", fast: "qwork-auto", image: "")
    ]

    static func lookup(_ id: String) -> ChannelDefinition? { all.first { $0.id == id } }
}

let usageProducts = ChannelDefinition.all.map { $0.id }
