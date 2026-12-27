import Foundation
#if canImport(Darwin)
import Darwin
#endif

/// Resolved location and mode for BuddyGateway runtime data.
public struct DataDirectoryResolution: Equatable, Sendable {
    public enum Mode: String, Sendable {
        case custom
        case portable
        case standard

        /// Human-readable label shown in Settings.
        public var displayName: String {
            switch self {
            case .custom: return "自定义模式"
            case .portable: return "便携模式"
            case .standard: return "标准模式"
            }
        }
    }

    public let mode: Mode
    public let path: String
    /// Non-nil when the selected directory cannot be created or accessed.
    /// When set, callers must not start the core or write any file.
    public let error: String?
    /// Legacy data found next to Applications when running in standard mode.
    public let legacyNotice: String?
    /// Existing data at the other (unused) location when both standard and
    /// portable data exist. Never merged, moved or deleted automatically.
    public let otherDataNotice: String?

    public init(mode: Mode, path: String, error: String? = nil,
                legacyNotice: String? = nil, otherDataNotice: String? = nil) {
        self.mode = mode
        self.path = path
        self.error = error
        self.legacyNotice = legacyNotice
        self.otherDataNotice = otherDataNotice
    }
}

public enum DataDirectoryResolver {
    public static let dataDirectoryName = "BuddyGatewayData"
    public static let appSupportFolder = "BuddyGateway"

    /// Resolve (and by default create) the runtime data directory.
    ///
    /// Order of rules (first match wins):
    ///  1. non-empty BUDDY_GATEWAY_DATA_DIR -> custom (exact path).
    ///  2. bundle inside /Applications or ~/Applications (any depth) -> standard.
    ///  3. App Translocation, read-only / DMG volume, unwritable parent -> standard.
    ///  4. normal writable directory with existing sibling BuddyGatewayData -> portable.
    ///  5. normal writable directory, first run -> create sibling BuddyGatewayData.
    ///  6. anything else -> standard (~/Library/Application Support/BuddyGateway).
    ///
    /// Existing data at the other location is never overwritten, merged or
    /// deleted. When an explicit or existing selected directory is not
    /// accessible, an error is returned instead of falling back to an empty
    /// directory.
    public static func resolve(
        appBundleURL: URL,
        environment: [String: String] = ProcessInfo.processInfo.environment,
        homeDirectory: URL? = nil,
        applicationsDirectories: [URL]? = nil,
        create: Bool = true,
        fileManager: FileManager = .default
    ) -> DataDirectoryResolution {
        let home = canonical(homeDirectory ?? fileManager.homeDirectoryForCurrentUser)
        let app = canonical(appBundleURL)
        let parent = app.deletingLastPathComponent()

        let appsRoots: [URL]
        if let applicationsDirectories {
            appsRoots = applicationsDirectories.map(canonical)
        } else {
            appsRoots = [canonical(URL(fileURLWithPath: "/Applications")),
                         canonical(home.appendingPathComponent("Applications"))]
        }

        // 1. Explicit override always wins.
        if let rawEnv = environment["BUDDY_GATEWAY_DATA_DIR"]?.trimmingCharacters(in: .whitespacesAndNewlines),
           !rawEnv.isEmpty {
            let expanded = (rawEnv as NSString).expandingTildeInPath
            let target = canonical(URL(fileURLWithPath: expanded))
            return prepare(mode: .custom, path: target, create: create, fileManager: fileManager)
        }

        let standard = canonical(home.appendingPathComponent("Library/Application Support/\(appSupportFolder)"))
        let portable = parent.appendingPathComponent(dataDirectoryName)
        let inApplications = appsRoots.contains { isWithin(app, $0) }
        let translocated = isTranslocated(app)
        let readOnly = isReadOnlyVolumeOrLocation(parent: parent, fileManager: fileManager)

        // 2/3. Standard installation or read-only/translocated launch.
        if inApplications || translocated || readOnly {
            var legacyNotice: String?
            var otherNotice: String?
            // Old builds placed data next to the app bundle inside Applications.
            let legacy = parent.appendingPathComponent(dataDirectoryName)
            let legacyIsDir = isDirectory(legacy, fileManager: fileManager)
            if inApplications && legacyIsDir && !samePath(legacy, standard) {
                legacyNotice = "检测到旧版在 \(legacy.path) 留有数据。当前标准数据目录为 \(standard.path)。" +
                    "安全迁移：退出 App，备份旧目录后，将其中的文件移动到上述标准数据目录（不要覆盖已有文件，也不要删除旧数据，确认无误后再清理）。"
            }
            if isDirectory(portable, fileManager: fileManager) && !samePath(portable, standard) && !inApplications && !translocated && readOnly {
                // Read-only launch cannot use portable; note its presence.
                otherNotice = "检测到便携数据 \(portable.path)，但当前为只读/DMG 或隔离运行，按规则使用标准目录 \(standard.path)。未修改便携数据。"
            }
            let base = prepare(mode: .standard, path: standard, create: create, fileManager: fileManager)
            return DataDirectoryResolution(mode: base.mode, path: base.path, error: base.error,
                                           legacyNotice: legacyNotice ?? base.legacyNotice,
                                           otherDataNotice: otherNotice ?? base.otherDataNotice)
        }

        // 4. Normal writable directory: keep existing portable data.
        if isDirectory(portable, fileManager: fileManager) {
            let prepared = prepare(mode: .portable, path: portable, create: create, fileManager: fileManager)
            if prepared.error != nil { return prepared }
            var notice: String?
            if isDirectory(standard, fileManager: fileManager) && hasData(standard, fileManager: fileManager) {
                notice = "检测到标准目录 \(standard.path) 也有数据。当前按规则使用便携目录 \(portable.path)，未修改、合并或删除标准目录中的任何数据。"
            }
            return DataDirectoryResolution(mode: prepared.mode, path: prepared.path, error: nil,
                                           legacyNotice: nil, otherDataNotice: notice)
        }

        // 5. First run in a normal writable directory -> create portable data.
        if isNormalWritableDirectory(parent, fileManager: fileManager) {
            let prepared = prepare(mode: .portable, path: portable, create: create, fileManager: fileManager)
            if prepared.error != nil { return prepared }
            return prepared
        }

        // 6. Fallback: standard data directory.
        return prepare(mode: .standard, path: standard, create: create, fileManager: fileManager)
    }

    /// Canonical real path: resolve symlinks in the longest existing prefix,
    /// then append the non-existent remainder in normalized form.
    public static func canonical(_ url: URL) -> URL {
        let fm = FileManager.default
        var existing = url.standardizedFileURL
        var suffix: [String] = []
        while !fm.fileExists(atPath: existing.path) && existing.path != "/" {
            suffix.insert(existing.lastPathComponent, at: 0)
            existing = existing.deletingLastPathComponent()
        }
        var resolved = existing.resolvingSymlinksInPath()
        for component in suffix {
            resolved.appendPathComponent(component)
        }
        return resolved.standardizedFileURL
    }

    /// True when `child` equals `parent` or is below it on path-component
    /// boundaries (so /Applications2 is not inside /Applications).
    public static func isWithin(_ child: URL, _ parent: URL) -> Bool {
        let c = canonical(child).pathComponents
        let p = canonical(parent).pathComponents
        guard !p.isEmpty, c.count >= p.count else { return false }
        return Array(c.prefix(p.count)) == p
    }

    private static func samePath(_ a: URL, _ b: URL) -> Bool {
        canonical(a).path == canonical(b).path
    }

    private static func isDirectory(_ url: URL, fileManager: FileManager) -> Bool {
        var isDir: ObjCBool = false
        return fileManager.fileExists(atPath: canonical(url).path, isDirectory: &isDir) && isDir.boolValue
    }

    private static func hasData(_ dir: URL, fileManager: FileManager) -> Bool {
        guard let entries = try? fileManager.contentsOfDirectory(atPath: canonical(dir).path) else { return false }
        return !entries.filter { !$0.hasPrefix(".") }.isEmpty
    }

    private static func isTranslocated(_ app: URL) -> Bool {
        app.pathComponents.contains("AppTranslocation")
    }

    private static func isNormalWritableDirectory(_ dir: URL, fileManager: FileManager) -> Bool {
        var isDir: ObjCBool = false
        guard fileManager.fileExists(atPath: dir.path, isDirectory: &isDir), isDir.boolValue else { return false }
        return access(dir.path, W_OK | X_OK) == 0
    }

    private static func isReadOnlyVolumeOrLocation(parent: URL, fileManager: FileManager) -> Bool {
        var isDir: ObjCBool = false
        guard fileManager.fileExists(atPath: parent.path, isDirectory: &isDir), isDir.boolValue else {
            return true
        }
        if access(parent.path, W_OK | X_OK) != 0 { return true }
        if let values = try? parent.resourceValues(forKeys: [.volumeIsReadOnlyKey]), values.volumeIsReadOnly == true {
            return true
        }
        // A mounted disk image is exposed under /Volumes. Read-only images
        // already fail volumeIsReadOnly; treat any /Volumes image as DMG so a
        // writable image also falls back to standard mode.
        if parent.path == "/Volumes" || parent.path.hasPrefix("/Volumes/") { return true }
        return false
    }

    private static func prepare(
        mode: DataDirectoryResolution.Mode,
        path: URL,
        create: Bool,
        fileManager: FileManager
    ) -> DataDirectoryResolution {
        var isDir: ObjCBool = false
        let exists = fileManager.fileExists(atPath: path.path, isDirectory: &isDir)
        if exists {
            if !isDir.boolValue {
                return DataDirectoryResolution(mode: mode, path: path.path,
                    error: "数据路径不可用：\(path.path) 已存在但不是目录。已停止写入，不会改用空目录。") 
            }
            if !canAccessDirectory(path) {
                let reason = "权限不足或目录不可读写"
                return DataDirectoryResolution(mode: mode, path: path.path,
                    error: "已选中的\(mode.displayName)数据目录不可访问（\(reason)：\(path.path)）。请修复该目录权限或备份后处理，应用不会改用其他目录或创建空数据。")
            }
            return DataDirectoryResolution(mode: mode, path: path.path, error: nil, legacyNotice: nil, otherDataNotice: nil)
        }
        guard create else {
            return DataDirectoryResolution(mode: mode, path: path.path, error: nil, legacyNotice: nil, otherDataNotice: nil)
        }
        do {
            try fileManager.createDirectory(at: path, withIntermediateDirectories: true,
                                            attributes: [.posixPermissions: 0o700])
        } catch {
            return DataDirectoryResolution(mode: mode, path: path.path,
                error: "无法创建\(mode.displayName)数据目录（\(error.localizedDescription)：\(path.path)）。已停止写入，不会改用空目录。")
        }
        guard isDirectory(path, fileManager: fileManager), canAccessDirectory(path) else {
            return DataDirectoryResolution(mode: mode, path: path.path,
                error: "数据目录创建后不可访问：\(path.path)。已停止写入，不会改用空目录。")
        }
        return DataDirectoryResolution(mode: mode, path: path.path, error: nil, legacyNotice: nil, otherDataNotice: nil)
    }

    private static func canAccessDirectory(_ path: URL) -> Bool {
        access(path.path, R_OK | W_OK | X_OK) == 0
    }
}
