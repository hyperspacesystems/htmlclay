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

    /// Behaviour guarded: `PanelView` renders the `Installed apps` section with
    /// the install button even when `installedApps` is empty (adding vertical
    /// height over a snapshot where `app.install` is disabled), and stays within
    /// the 382 pt panel width. Bug that fails it: gating the entire `appsCard`
    /// on `!installedApps.isEmpty` so a person with zero installed apps never
    /// sees the install button on the panel.
    func testPanelShowsInstallEntryWhenNoAppsAreInstalledYet() {
        _ = NSApplication.shared
        var withInstall = SampleData.snapshot(for: .newPerson)
        withInstall.installedApps = []
        withInstall.preferences.htmlFileApps = true
        withInstall.host.can = [HostActionType.appInstall: true]

        var withoutInstall = withInstall
        withoutInstall.host.can = [HostActionType.appInstall: false]

        let host = SampleHost(persona: .newPerson)
        let viewWith = NSHostingView(rootView: KilnRoot {
            PanelView()
        }.environment(AppModel(host: host, initial: withInstall)))
        viewWith.layoutSubtreeIfNeeded()

        let viewWithout = NSHostingView(rootView: KilnRoot {
            PanelView()
        }.environment(AppModel(host: host, initial: withoutInstall)))
        viewWithout.layoutSubtreeIfNeeded()

        XCTAssertEqual(viewWith.fittingSize.width, 382, accuracy: 1)
        XCTAssertGreaterThan(viewWith.fittingSize.height, viewWithout.fittingSize.height + 30)
    }
}
