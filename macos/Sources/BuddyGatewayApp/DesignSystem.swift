import SwiftUI
import AppKit

// MARK: - Theme Palette (Adaptive Light / Dark)

enum BGTheme {
    private static func adaptive(light: NSColor, dark: NSColor) -> Color {
        Color(nsColor: NSColor(name: nil) { appearance in
            appearance.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua ? dark : light
        })
    }

    private static func hex(_ rgb: UInt32, alpha: CGFloat = 1.0) -> NSColor {
        let r = CGFloat((rgb >> 16) & 0xFF) / 255.0
        let g = CGFloat((rgb >> 8) & 0xFF) / 255.0
        let b = CGFloat(rgb & 0xFF) / 255.0
        return NSColor(srgbRed: r, green: g, blue: b, alpha: alpha)
    }

    static let canvas = adaptive(light: hex(0xF6F7F9), dark: hex(0x111317))
    static let surface = adaptive(light: hex(0xFFFFFF), dark: hex(0x1A1D24))
    static let surfaceSunken = adaptive(light: hex(0xF0F2F5), dark: hex(0x14171D))
    static let sidebar = adaptive(light: hex(0xF2F4F7), dark: hex(0x15181F))
    static let codeSurface = adaptive(light: hex(0xF5F7FA), dark: hex(0x12151B))

    static let border = adaptive(
        light: NSColor.black.withAlphaComponent(0.08),
        dark: NSColor.white.withAlphaComponent(0.09)
    )
    static let borderStrong = adaptive(
        light: NSColor.black.withAlphaComponent(0.15),
        dark: NSColor.white.withAlphaComponent(0.18)
    )

    static let primary = adaptive(light: hex(0x159A68), dark: hex(0x24C488))
    static let primarySoft = adaptive(
        light: hex(0x159A68, alpha: 0.12),
        dark: hex(0x24C488, alpha: 0.16)
    )
    static let success = adaptive(light: hex(0x16A34A), dark: hex(0x34D399))
    static let warning = adaptive(light: hex(0xD97706), dark: hex(0xFBBF24))
    static let danger = adaptive(light: hex(0xDC2626), dark: hex(0xF87171))

    static let textPrimary = Color(nsColor: .labelColor)
    static let textSecondary = Color(nsColor: .secondaryLabelColor)
    static let textTertiary = Color(nsColor: .tertiaryLabelColor)

    static func channelColor(_ product: String) -> Color {
        switch product {
        case "workbuddy":
            return adaptive(light: hex(0x2563EB), dark: hex(0x60A5FA))
        case "codebuddy", "workbuddy-ai":
            return adaptive(light: hex(0x7C3AED), dark: hex(0xA78BFA))
        case "qwenwork":
            return adaptive(light: hex(0x0D9488), dark: hex(0x2DD4BF))
        case "qwenwork-intl":
            return adaptive(light: hex(0xEA580C), dark: hex(0xFB923C))
        default:
            return primary
        }
    }

    static func channelIcon(_ product: String) -> String {
        switch product {
        case "workbuddy": return "briefcase.fill"
        case "codebuddy", "workbuddy-ai": return "chevron.left.forwardslash.chevron.right"
        case "qwenwork": return "sparkles"
        case "qwenwork-intl": return "globe"
        default: return "square.grid.2x2"
        }
    }
}

// MARK: - Card Container

struct BGCard<Content: View>: View {
    var padding: CGFloat = 16
    var accentBorder: Color? = nil
    var borderWidth: CGFloat = 1
    var backgroundColor: Color = BGTheme.surface
    @ViewBuilder let content: () -> Content

    var body: some View {
        content()
            .padding(padding)
            .background(backgroundColor, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 12, style: .continuous)
                    .strokeBorder(accentBorder ?? BGTheme.border, lineWidth: borderWidth)
            )
    }
}

// MARK: - Badge

enum BGBadgeTone {
    case neutral
    case primary
    case success
    case warning
    case danger
    case custom(Color)

    var foreground: Color {
        switch self {
        case .neutral: return BGTheme.textSecondary
        case .primary: return BGTheme.primary
        case .success: return BGTheme.success
        case .warning: return BGTheme.warning
        case .danger: return BGTheme.danger
        case .custom(let c): return c
        }
    }

    var background: Color {
        switch self {
        case .neutral: return BGTheme.surfaceSunken
        case .primary: return BGTheme.primarySoft
        case .success: return BGTheme.success.opacity(0.14)
        case .warning: return BGTheme.warning.opacity(0.15)
        case .danger: return BGTheme.danger.opacity(0.14)
        case .custom(let c): return c.opacity(0.14)
        }
    }
}

struct BGBadge: View {
    let text: String
    var tone: BGBadgeTone = .neutral
    var icon: String? = nil

    var body: some View {
        HStack(spacing: 4) {
            if let icon {
                Image(systemName: icon)
                    .font(.system(size: 10, weight: .semibold))
            }
            Text(text)
                .font(.system(size: 11, weight: .medium))
                .lineLimit(1)
        }
        .padding(.horizontal, 7)
        .frame(height: 20)
        .foregroundStyle(tone.foreground)
        .background(tone.background, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
    }
}

// MARK: - Button Style

enum BGButtonVariant {
    case primary
    case outline
    case ghost
    case danger
}

enum BGButtonSize {
    case xs
    case sm
    case md

    var horizontalPadding: CGFloat {
        switch self {
        case .xs: return 8
        case .sm: return 10
        case .md: return 13
        }
    }

    var height: CGFloat {
        switch self {
        case .xs: return 24
        case .sm: return 28
        case .md: return 32
        }
    }

    var font: Font {
        switch self {
        case .xs: return .system(size: 11, weight: .medium)
        case .sm: return .system(size: 12, weight: .medium)
        case .md: return .system(size: 13, weight: .medium)
        }
    }
}

struct BGButtonStyle: ButtonStyle {
    var variant: BGButtonVariant = .outline
    var size: BGButtonSize = .sm
    @Environment(\.isEnabled) private var isEnabled

    func makeBody(configuration: Configuration) -> some View {
        BGButtonBody(
            configuration: configuration,
            variant: variant,
            size: size,
            isEnabled: isEnabled
        )
    }
}

private struct BGButtonBody: View {
    let configuration: ButtonStyle.Configuration
    let variant: BGButtonVariant
    let size: BGButtonSize
    let isEnabled: Bool
    @State private var hovered = false

    private var fgColor: Color {
        switch variant {
        case .primary: return .white
        case .outline: return BGTheme.textPrimary
        case .ghost: return BGTheme.textSecondary
        case .danger: return BGTheme.danger
        }
    }

    private var bgColor: Color {
        let active = configuration.isPressed || hovered
        switch variant {
        case .primary:
            return active ? BGTheme.primary.opacity(0.88) : BGTheme.primary
        case .outline:
            return active ? BGTheme.surfaceSunken : BGTheme.surface
        case .ghost:
            return active ? BGTheme.surfaceSunken : Color.clear
        case .danger:
            return active ? BGTheme.danger.opacity(0.18) : BGTheme.danger.opacity(0.10)
        }
    }

    private var borderColor: Color {
        switch variant {
        case .primary: return Color.clear
        case .outline: return hovered ? BGTheme.borderStrong : BGTheme.border
        case .ghost: return Color.clear
        case .danger: return BGTheme.danger.opacity(0.32)
        }
    }

    var body: some View {
        configuration.label
            .font(size == .xs ? .system(size: 11, weight: .medium) : (size == .sm ? .system(size: 12, weight: .medium) : .system(size: 13, weight: .medium)))
            .foregroundStyle(fgColor)
            .padding(.horizontal, size.horizontalPadding)
            .frame(height: size.height)
            .background(bgColor, in: RoundedRectangle(cornerRadius: 7, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 7, style: .continuous)
                    .strokeBorder(borderColor, lineWidth: 1)
            )
            .opacity(isEnabled ? (configuration.isPressed ? 0.85 : 1.0) : 0.48)
            .onHover { hovered = $0 }
            .animation(.easeOut(duration: 0.12), value: hovered)
    }
}

// MARK: - Avatar

struct BGAvatar: View {
    let initials: String
    let seed: String
    var size: CGFloat = 34

    private static let palette: [Color] = [
        Color(red: 0.15, green: 0.39, blue: 0.88),
        Color(red: 0.45, green: 0.25, blue: 0.82),
        Color(red: 0.07, green: 0.54, blue: 0.47),
        Color(red: 0.78, green: 0.33, blue: 0.15),
        Color(red: 0.18, green: 0.48, blue: 0.62),
        Color(red: 0.65, green: 0.20, blue: 0.48),
    ]

    private var fillColor: Color {
        var hash: UInt64 = 5381
        for b in seed.utf8 {
            hash = ((hash << 5) &+ hash) &+ UInt64(b)
        }
        return Self.palette[Int(hash % UInt64(Self.palette.count))]
    }

    var body: some View {
        Text(initials)
            .font(.system(size: size * 0.38, weight: .semibold, design: .rounded))
            .foregroundStyle(.white)
            .frame(width: size, height: size)
            .background(fillColor, in: RoundedRectangle(cornerRadius: max(6, size * 0.26), style: .continuous))
    }
}

// MARK: - Stat Tile

struct BGStatTile: View {
    let icon: String
    let title: String
    let value: String
    let hint: String
    var tint: Color = BGTheme.primary
    var statusDot: Color? = nil

    var body: some View {
        BGCard(padding: 14) {
            VStack(alignment: .leading, spacing: 10) {
                HStack(spacing: 8) {
                    Image(systemName: icon)
                        .font(.system(size: 13, weight: .semibold))
                        .foregroundStyle(tint)
                        .frame(width: 26, height: 26)
                        .background(tint.opacity(0.12), in: RoundedRectangle(cornerRadius: 7, style: .continuous))
                    Text(title)
                        .font(.system(size: 12, weight: .medium))
                        .foregroundStyle(BGTheme.textSecondary)
                    Spacer()
                    if let statusDot {
                        Circle()
                            .fill(statusDot)
                            .frame(width: 7, height: 7)
                    }
                }

                Text(value)
                    .font(.system(size: 22, weight: .semibold, design: .rounded))
                    .monospacedDigit()
                    .foregroundStyle(BGTheme.textPrimary)
                    .lineLimit(1)
                    .minimumScaleFactor(0.8)

                Text(hint)
                    .font(.system(size: 11))
                    .foregroundStyle(BGTheme.textTertiary)
                    .lineLimit(1)
            }
        }
    }
}

// MARK: - Empty State

struct BGEmptyState: View {
    let icon: String
    let title: String
    let message: String
    var iconTint: Color = BGTheme.textSecondary
    var actionTitle: String? = nil
    var action: (() -> Void)? = nil

    var body: some View {
        VStack(spacing: 10) {
            Image(systemName: icon)
                .font(.system(size: 20, weight: .medium))
                .foregroundStyle(iconTint)
                .frame(width: 44, height: 44)
                .background(iconTint.opacity(0.12), in: RoundedRectangle(cornerRadius: 11, style: .continuous))

            Text(title)
                .font(.system(size: 14, weight: .semibold))
                .foregroundStyle(BGTheme.textPrimary)

            Text(message)
                .font(.system(size: 12))
                .foregroundStyle(BGTheme.textSecondary)
                .multilineTextAlignment(.center)
                .frame(maxWidth: 420)

            if let actionTitle, let action {
                Button(actionTitle, action: action)
                    .buttonStyle(BGButtonStyle(variant: .primary, size: .sm))
                    .padding(.top, 2)
            }
        }
        .padding(.vertical, 24)
        .padding(.horizontal, 16)
        .frame(maxWidth: .infinity)
    }
}

// MARK: - Skeleton & Slow Load Hint

struct BGSkeleton: View {
    var height: CGFloat = 14
    var cornerRadius: CGFloat = 6
    @State private var visible = false
    @State private var pulse = false

    var body: some View {
        RoundedRectangle(cornerRadius: cornerRadius, style: .continuous)
            .fill(BGTheme.surfaceSunken)
            .frame(height: height)
            .opacity(visible ? (pulse ? 0.5 : 0.9) : 0)
            .task {
                try? await Task.sleep(nanoseconds: 400_000_000)
                guard !Task.isCancelled else { return }
                withAnimation(.easeIn(duration: 0.2)) {
                    visible = true
                }
                withAnimation(.easeInOut(duration: 1.0).repeatForever(autoreverses: true)) {
                    pulse = true
                }
            }
    }
}

struct BGSlowLoadHint: View {
    var text: String = "连接内核耗时较长，正在持续重试..."

    var body: some View {
        HStack(spacing: 8) {
            ProgressView().controlSize(.small)
            Text(text)
                .font(.system(size: 12))
                .foregroundStyle(BGTheme.textSecondary)
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .background(BGTheme.warning.opacity(0.12), in: RoundedRectangle(cornerRadius: 8, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 8, style: .continuous)
                .strokeBorder(BGTheme.warning.opacity(0.3), lineWidth: 1)
        )
    }
}

// MARK: - Copy Button

struct BGCopyButton: View {
    let text: String
    var toast: String? = nil
    var label: String? = nil
    @EnvironmentObject private var state: AppState
    @State private var copied = false

    var body: some View {
        Button {
            NSPasteboard.general.clearContents()
            NSPasteboard.general.setString(text, forType: .string)
            copied = true
            if let toast {
                state.flashBanner(toast, isError: false)
            }
            Task {
                try? await Task.sleep(nanoseconds: 1_500_000_000)
                copied = false
            }
        } label: {
            HStack(spacing: 4) {
                Image(systemName: copied ? "checkmark" : "doc.on.doc")
                    .font(.system(size: 11, weight: .medium))
                if let label {
                    Text(copied ? "已复制" : label)
                        .font(.system(size: 11, weight: .medium))
                }
            }
            .foregroundStyle(copied ? BGTheme.success : BGTheme.textSecondary)
            .padding(.horizontal, label == nil ? 6 : 8)
            .frame(height: 24)
            .background(BGTheme.surfaceSunken, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 6, style: .continuous)
                    .strokeBorder(BGTheme.border, lineWidth: 1)
            )
        }
        .buttonStyle(.plain)
        .help(copied ? "已复制" : "复制")
    }
}

// MARK: - Gateway Run Pill

struct BGRunPill: View {
    let running: Bool
    let coreConnected: Bool
    var compact: Bool = false
    var action: (() -> Void)? = nil

    private var dotColor: Color {
        if !coreConnected { return BGTheme.textTertiary }
        return running ? BGTheme.success : BGTheme.warning
    }

    private var labelText: String {
        if compact {
            if !coreConnected { return "连接中" }
            return running ? "运行中" : "已停止"
        }
        if !coreConnected { return "连接内核中" }
        return running ? "代理运行中" : "代理已停止"
    }

    var body: some View {
        Button {
            action?()
        } label: {
            HStack(spacing: compact ? 5 : 6) {
                ZStack {
                    if running && coreConnected {
                        Circle()
                            .fill(dotColor.opacity(0.32))
                            .frame(width: compact ? 10 : 12, height: compact ? 10 : 12)
                    }
                    Circle()
                        .fill(dotColor)
                        .frame(width: compact ? 6 : 7, height: compact ? 6 : 7)
                }
                Text(labelText)
                    .font(.system(size: compact ? 11.5 : 12, weight: .medium))
                    .foregroundStyle(compact ? BGTheme.textSecondary : BGTheme.textPrimary)
            }
            .padding(.horizontal, compact ? 8 : 10)
            .frame(height: compact ? 24 : 26)
            .background(compact ? BGTheme.surface : BGTheme.surfaceSunken, in: Capsule())
            .overlay(Capsule().strokeBorder(BGTheme.border, lineWidth: 1))
        }
        .buttonStyle(.plain)
        .disabled(action == nil || !coreConnected)
        .help(running ? "代理运行中（点击停止）" : "代理已停止（点击启动）")
    }
}

// MARK: - Segmented Control

struct BGSegmentedOption<Value: Hashable>: Identifiable {
    let value: Value
    let title: String
    var id: Value { value }
}

struct BGSegmentedControl<Value: Hashable>: View {
    let options: [BGSegmentedOption<Value>]
    @Binding var selection: Value

    var body: some View {
        HStack(spacing: 2) {
            ForEach(options) { option in
                let isSelected = selection == option.value
                Button {
                    withAnimation(.easeOut(duration: 0.14)) {
                        selection = option.value
                    }
                } label: {
                    Text(option.title)
                        .font(.system(size: 12, weight: isSelected ? .semibold : .medium))
                        .foregroundStyle(isSelected ? BGTheme.textPrimary : BGTheme.textSecondary)
                        .padding(.horizontal, 10)
                        .frame(height: 24)
                        .background(
                            RoundedRectangle(cornerRadius: 6, style: .continuous)
                                .fill(isSelected ? BGTheme.surface : Color.clear)
                        )
                        .overlay(
                            RoundedRectangle(cornerRadius: 6, style: .continuous)
                                .strokeBorder(isSelected ? BGTheme.border : Color.clear, lineWidth: 1)
                        )
                }
                .buttonStyle(.plain)
            }
        }
        .padding(3)
        .background(BGTheme.surfaceSunken, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 8, style: .continuous)
                .strokeBorder(BGTheme.border, lineWidth: 1)
        )
    }
}
