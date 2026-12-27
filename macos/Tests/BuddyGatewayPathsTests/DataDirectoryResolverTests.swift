import XCTest
import Foundation
@testable import BuddyGatewayPaths

final class DataDirectoryResolverTests: XCTestCase {
    private var root: URL!
    private var home: URL!
    private var fm: FileManager!

    override func setUpWithError() throws {
        fm = FileManager.default
        root = URL(fileURLWithPath: NSTemporaryDirectory()).appendingPathComponent("bg-paths-tests-\(UUID().uuidString)")
        home = root.appendingPathComponent("home")
        try fm.createDirectory(at: home, withIntermediateDirectories: true)
    }

    override func tearDownWithError() throws {
        try? fm.removeItem(at: root)
    }

    private func makeApp(_ relative: String) throws -> URL {
        let app = root.appendingPathComponent(relative + "/BuddyGateway.app")
        try fm.createDirectory(at: app.appendingPathComponent("Contents/MacOS"), withIntermediateDirectories: true)
        return app
    }

    private func resolve(_ app: URL, env: [String: String] = [:], apps: [URL]? = nil, create: Bool = true) -> DataDirectoryResolution {
        DataDirectoryResolver.resolve(
            appBundleURL: app, environment: env, homeDirectory: home,
            applicationsDirectories: apps ?? [], create: create, fileManager: fm)
    }

    private let standardSuffix = "Library/Application Support/BuddyGateway"

    func testFirstRunInNormalWritableDirectoryCreatesPortableData() throws {
        let app = try makeApp("portable/APP")
        let res = resolve(app)
        XCTAssertEqual(res.mode, .portable)
        XCTAssertEqual(res.path, app.deletingLastPathComponent().appendingPathComponent("BuddyGatewayData").path)
        XCTAssertNil(res.error)
        var isDir: ObjCBool = false
        XCTAssertTrue(fm.fileExists(atPath: res.path, isDirectory: &isDir) && isDir.boolValue)
    }

    func testExistingPortableDataIsReusedAndMovedTogether() throws {
        let app = try makeApp("old/Dist")
        let data = app.deletingLastPathComponent().appendingPathComponent("BuddyGatewayData")
        try fm.createDirectory(at: data, withIntermediateDirectories: true)
        try "keep".write(to: data.appendingPathComponent("config.json"), atomically: true, encoding: .utf8)
        let res = resolve(app)
        XCTAssertEqual(res.mode, .portable)
        XCTAssertEqual(res.path, data.path)
        XCTAssertNil(res.error)
        // Move App + data together: resolution follows the new location.
        let moved = root.appendingPathComponent("new/Dist")
        try fm.createDirectory(at: moved, withIntermediateDirectories: true)
        try fm.moveItem(at: app, to: moved.appendingPathComponent("BuddyGateway.app"))
        try fm.moveItem(at: data, to: moved.appendingPathComponent("BuddyGatewayData"))
        let movedRes = resolve(moved.appendingPathComponent("BuddyGateway.app"))
        XCTAssertEqual(movedRes.mode, .portable)
        XCTAssertEqual(movedRes.path, moved.appendingPathComponent("BuddyGatewayData").path)
        XCTAssertEqual(try String(contentsOfFile: movedRes.path + "/config.json", encoding: .utf8), "keep")
    }

    func testApplicationsDirectoriesUseStandardEvenWhenWritable() throws {
        let sysApps = root.appendingPathComponent("Applications")
        let userApps = home.appendingPathComponent("Applications")
        for target in [sysApps.appendingPathComponent("BuddyGateway.app"), userApps.appendingPathComponent("BuddyGateway.app")] {
            try fm.createDirectory(at: target.appendingPathComponent("Contents/MacOS"), withIntermediateDirectories: true)
            let res = resolve(target, apps: [sysApps, userApps])
            XCTAssertEqual(res.mode, .standard, "path \(target.path)")
            XCTAssertEqual(res.path, home.appendingPathComponent(standardSuffix).path)
            XCTAssertNil(res.error)
        }
    }

    func testApplicationsSubdirectoryAndSimilarPrefixAreDistinguished() throws {
        let apps = root.appendingPathComponent("Applications")
        let nested = try makeApp("Applications/Utilities/Deep")
        let res = resolve(nested, apps: [apps])
        XCTAssertEqual(res.mode, .standard)
        // Sibling directory with shared textual prefix is NOT inside Applications.
        let sibling = try makeApp("Applications2/BuddyGateway.app")
        let res2 = resolve(sibling, apps: [apps])
        XCTAssertEqual(res2.mode, .portable)
    }

    func testSymlinkedApplicationsPathResolvesToStandard() throws {
        let realApps = root.appendingPathComponent("RealApps")
        try fm.createDirectory(at: realApps, withIntermediateDirectories: true)
        let app = try makeApp("RealApps/BuddyGateway.app")
        let link = root.appendingPathComponent("Applications")
        try fm.createSymbolicLink(at: link, withDestinationURL: realApps)
        let res = resolve(app, apps: [link])
        XCTAssertEqual(res.mode, .standard)
        XCTAssertEqual(res.path, home.appendingPathComponent(standardSuffix).path)
    }

    func testCustomEnvWinsAndPathWithSpacesAndChineseWorks() throws {
        let app = try makeApp("portable/Dist")
        let custom = root.appendingPathComponent("我的 数据 Dir")
        let res = resolve(app, env: ["BUDDY_GATEWAY_DATA_DIR": custom.path])
        XCTAssertEqual(res.mode, .custom)
        XCTAssertEqual(res.path, custom.path)
        XCTAssertNil(res.error)
        var isDir: ObjCBool = false
        XCTAssertTrue(fm.fileExists(atPath: custom.path, isDirectory: &isDir) && isDir.boolValue)
    }

    func testCustomEnvEmptyFallsThroughToPortable() throws {
        let app = try makeApp("portable/Dist")
        let res = resolve(app, env: ["BUDDY_GATEWAY_DATA_DIR": "   "])
        XCTAssertEqual(res.mode, .portable)
    }

    func testTranslocatedPlaceholderFallsBackToStandard() throws {
        let app = try makeApp("private/var/folders/xx/AppTranslocation/abc/d/BuddyGateway.app")
        let res = resolve(app, apps: [])
        XCTAssertEqual(res.mode, .standard)
        XCTAssertEqual(res.path, home.appendingPathComponent(standardSuffix).path)
    }

    func testReadOnlyParentFallsBackToStandard() throws {
        let app = try makeApp("readonly/Dist")
        let parent = app.deletingLastPathComponent()
        try fm.setAttributes([.posixPermissions: 0o555], ofItemAtPath: parent.path)
        defer { try? fm.setAttributes([.posixPermissions: 0o755], ofItemAtPath: parent.path) }
        let res = resolve(app)
        XCTAssertEqual(res.mode, .standard)
        XCTAssertFalse(fm.fileExists(atPath: parent.appendingPathComponent("BuddyGatewayData").path),
                       "must not create portable data in read-only location")
    }

    func testUnaccessibleExistingDataReturnsErrorAndDoesNotCreateEmptyFallback() throws {
        let app = try makeApp("portable/Dist")
        let data = app.deletingLastPathComponent().appendingPathComponent("BuddyGatewayData")
        try fm.createDirectory(at: data, withIntermediateDirectories: true)
        try fm.setAttributes([.posixPermissions: 0o000], ofItemAtPath: data.path)
        defer { try? fm.setAttributes([.posixPermissions: 0o700], ofItemAtPath: data.path) }
        let res = resolve(app)
        XCTAssertEqual(res.mode, .portable)
        XCTAssertNotNil(res.error)
        XCTAssertEqual(res.path, data.path)
        let standardPath = home.appendingPathComponent(standardSuffix).path
        XCTAssertFalse(fm.fileExists(atPath: standardPath), "must not silently switch to an empty standard dir")
    }

    func testBothStandardAndPortableExistChoosesPortableAndTouchesNeither() throws {
        let app = try makeApp("portable/Dist")
        let portable = app.deletingLastPathComponent().appendingPathComponent("BuddyGatewayData")
        let standard = home.appendingPathComponent(standardSuffix)
        try fm.createDirectory(at: portable, withIntermediateDirectories: true)
        try fm.createDirectory(at: standard, withIntermediateDirectories: true)
        try "portable".write(to: portable.appendingPathComponent("marker"), atomically: true, encoding: .utf8)
        try "standard".write(to: standard.appendingPathComponent("marker"), atomically: true, encoding: .utf8)
        let res = resolve(app)
        XCTAssertEqual(res.mode, .portable)
        XCTAssertEqual(res.path, portable.path)
        XCTAssertNotNil(res.otherDataNotice)
        XCTAssertEqual(try String(contentsOfFile: standard.appendingPathComponent("marker").path, encoding: .utf8), "standard")
        XCTAssertEqual(try String(contentsOfFile: portable.appendingPathComponent("marker").path, encoding: .utf8), "portable")
    }

    func testLegacyDataBesideApplicationsInformsWithoutDeleting() throws {
        let apps = root.appendingPathComponent("Applications")
        let app = try makeApp("Applications")
        let legacy = apps.appendingPathComponent("BuddyGatewayData")
        try fm.createDirectory(at: legacy, withIntermediateDirectories: true)
        try "legacy".write(to: legacy.appendingPathComponent("accounts.json"), atomically: true, encoding: .utf8)
        let res = resolve(app, apps: [apps])
        XCTAssertEqual(res.mode, .standard)
        XCTAssertNotNil(res.legacyNotice)
        XCTAssertTrue(res.legacyNotice?.contains(legacy.path) ?? false)
        XCTAssertEqual(try String(contentsOfFile: legacy.appendingPathComponent("accounts.json").path, encoding: .utf8), "legacy")
    }
}
