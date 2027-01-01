import XCTest
@testable import PreviewCore

final class PageNameTests: XCTestCase {
    /// The example names every repo tests, as internal/pagename reads them.
    func testNames() throws {
        let root = URL(fileURLWithPath: #filePath).deletingLastPathComponent().appendingPathComponent("../../..")
        let data = try Data(contentsOf: root.appendingPathComponent("internal/pagename/testdata/names.json"))
        let names = try XCTUnwrap(JSONSerialization.jsonObject(with: data) as? [String: Any])
        let pages = try XCTUnwrap(names["pages"] as? [String: String])
        let notPages = try XCTUnwrap(names["notPages"] as? [String])
        XCTAssertFalse(pages.isEmpty || notPages.isEmpty)
        for name in pages.keys { XCTAssertTrue(PageName.isPage(name), name) }
        for name in notPages { XCTAssertFalse(PageName.isPage(name), name) }
        XCTAssertEqual("." + PageName.appEndings[0], names["newEnding"] as? String)
        XCTAssertTrue(PageName.isOpenable("/a/b.HTM"))
        XCTAssertFalse(PageName.isPage("/a/b.htm"))
    }

    func testInfoPlistRegistersTheAppsEndings() throws {
        let root = URL(fileURLWithPath: #filePath).deletingLastPathComponent().appendingPathComponent("../..")
        let data = try Data(contentsOf: root.appendingPathComponent("Resources/Product/Info.plist"))
        let plist = try XCTUnwrap(PropertyListSerialization.propertyList(from: data, format: nil) as? [String: Any])
        let opens = try XCTUnwrap((plist["CFBundleDocumentTypes"] as? [[String: Any]])?.first)
        let type = try XCTUnwrap((plist["UTExportedTypeDeclarations"] as? [[String: Any]])?.first)
        XCTAssertEqual(opens["CFBundleTypeExtensions"] as? [String], PageName.appEndings)
        let tags = try XCTUnwrap(type["UTTypeTagSpecification"] as? [String: Any])
        XCTAssertEqual(tags["public.filename-extension"] as? [String], PageName.appEndings)
    }
}
