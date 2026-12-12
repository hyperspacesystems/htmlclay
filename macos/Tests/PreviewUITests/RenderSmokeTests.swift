import XCTest
import AppKit
import SwiftUI
import PreviewCore
@testable import PreviewUI

@MainActor
final class RenderSmokeTests: XCTestCase {
    func testEveryScreenLaysOutForEveryPersona() {
        _ = NSApplication.shared
        var count = 0
        for persona in Persona.allCases {
            let host = SampleHost(persona: persona)
            let model = AppModel(host: host, initial: host.current)
            for screen in ScreenCatalog.all(model: model, film: nil) {
                let hosting = NSHostingView(rootView: screen.view)
                hosting.layoutSubtreeIfNeeded()
                XCTAssertGreaterThan(hosting.fittingSize.width, 50, "\(screen.name) \(persona.rawValue)")
                XCTAssertGreaterThan(hosting.fittingSize.height, 50, "\(screen.name) \(persona.rawValue)")
                count += 1
            }
        }
        XCTAssertGreaterThanOrEqual(count, Persona.allCases.count * 3)
    }

    /// Behaviour guarded: the menu bar panel has no New app or Installed apps
    /// sections; they live on the dashboard's Apps page (David, 2026-12-11). Bug
    /// that fails it: either section back in `PanelView`, which makes the panel
    /// taller when apps are on, installed and installable.
    func testPanelLeavesNewAndInstalledAppsToTheDashboard() throws {
        _ = NSApplication.shared
        let persona = try XCTUnwrap(Persona.allCases.first { !SampleData.snapshot(for: $0).installedApps.isEmpty })
        var withApps = SampleData.snapshot(for: persona)
        withApps.preferences.htmlFileApps = true
        withApps.host.can[HostActionType.appInstall] = true

        var withoutApps = withApps
        withoutApps.installedApps = []
        withoutApps.preferences.htmlFileApps = false
        withoutApps.host.can[HostActionType.appInstall] = false

        let host = SampleHost(persona: persona)
        let viewWith = NSHostingView(rootView: KilnRoot {
            PanelView()
        }.environment(AppModel(host: host, initial: withApps)))
        viewWith.layoutSubtreeIfNeeded()

        let viewWithout = NSHostingView(rootView: KilnRoot {
            PanelView()
        }.environment(AppModel(host: host, initial: withoutApps)))
        viewWithout.layoutSubtreeIfNeeded()

        XCTAssertEqual(viewWith.fittingSize.width, 382, accuracy: 1)
        XCTAssertEqual(viewWith.fittingSize.height, viewWithout.fittingSize.height, accuracy: 1)
    }
}
