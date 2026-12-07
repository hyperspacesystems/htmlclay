import XCTest
import AppKit
import PreviewCore
@testable import AppShell

@MainActor
final class WelcomeWindowTests: XCTestCase {
    private func manager(_ persona: Persona = .servedFolder) -> (WindowManager, SampleHost) {
        _ = NSApplication.shared
        let host = SampleHost(persona: persona)
        return (WindowManager(model: AppModel(host: host, initial: host.current)), host)
    }

    func testOpeningSettingsClosesTheWelcomeScreen() {
        let (windows, _) = manager()
        windows.showWelcome()
        let welcome = windows.welcome
        XCTAssertEqual(welcome?.isVisible, true)
        windows.showSettings(.general)
        XCTAssertEqual(welcome?.isVisible, false)
    }

    func testOpeningAQuestionClosesTheWelcomeScreen() throws {
        let persona = Persona.allCases.first { SampleHost(persona: $0).current.waiting.contains { $0.kind == .programRequest } }
        let (windows, host) = manager(try XCTUnwrap(persona))
        let item = try XCTUnwrap(host.current.waiting.first { $0.kind == .programRequest })
        windows.showWelcome()
        let welcome = windows.welcome
        XCTAssertEqual(welcome?.isVisible, true)
        windows.showRequest(item)
        XCTAssertEqual(welcome?.isVisible, false)
    }
}

@MainActor
final class RequestPanelTests: XCTestCase {
    /// Behaviour guarded: `WindowManager.prepareRequestPanel` builds a
    /// `RequestPanel` strictly above `.floating`, positions it over the asking
    /// app window's native title bar, and moves it onto the next asking app's
    /// title bar when reusing the panel for a second app's queued question, and
    /// centers it on the screen for a queued question with no asking window.
    /// Bugs that fail it: building `RequestPanel` at `.floating`, keeping the
    /// first app's origin when advancing to another app's question, or leaving a
    /// reused panel where the last app was (another display, or below the Dock).
    func testRequestPanelRisesAboveFloatingAndTracksAskingAppWindow() throws {
        _ = NSApplication.shared
        let firstID = "a1b2c3d4e5f60718"
        let secondID = "0123456789abcdef"

        var first = SampleData.request(.appPower)
        first.request.id = "req-app-1"
        first.request.program = firstID
        first.item = WaitingItem(id: "w-app-1", kind: .programRequest, title: "Focus Timer", detail: "", subjectID: "req-app-1")

        var second = SampleData.request(.appCodeChange)
        second.request.id = "req-app-2"
        second.request.program = secondID
        second.item = WaitingItem(id: "w-app-2", kind: .programRequest, title: "Notes", detail: "", subjectID: "req-app-2")

        var third = SampleData.request(.unknownDocument)
        third.request.id = "req-doc-3"
        third.item = WaitingItem(id: "w-doc-3", kind: .programRequest, title: "notes.html", detail: "", subjectID: "req-doc-3")

        let host = SampleHost(persona: .trustedFolder)
        var snapshot = host.current
        snapshot.requests = [first.request, second.request, third.request]
        snapshot.waiting = [first.item, second.item, third.item]
        let model = AppModel(host: host, initial: snapshot)
        let windows = WindowManager(model: model)

        let screen = NSRect(x: 0, y: 40, width: 1440, height: 860)
        let frames: [String: NSRect] = [
            firstID: NSRect(x: 120, y: 220, width: 640, height: 520),
            secondID: NSRect(x: 700, y: 180, width: 620, height: 500)
        ]
        windows.visibleScreenFrames = { ([screen], screen) }
        windows.askingWindowFrame = { frames[$0] }

        let panel1 = try XCTUnwrap(windows.prepareRequestPanel(first.item))
        XCTAssertFalse(panel1.isVisible)
        XCTAssertGreaterThan(panel1.level.rawValue, NSWindow.Level.floating.rawValue)
        XCTAssertEqual(panel1.frame.midX, try XCTUnwrap(frames[firstID]).midX, accuracy: 1)
        XCTAssertGreaterThan(panel1.frame.maxY, try XCTUnwrap(frames[firstID]).maxY - 28)
        XCTAssertLessThan(panel1.frame.maxY, try XCTUnwrap(frames[firstID]).maxY)

        let panel2 = try XCTUnwrap(windows.prepareRequestPanel(second.item))
        XCTAssertTrue(panel1 === panel2)
        XCTAssertEqual(panel2.frame.midX, try XCTUnwrap(frames[secondID]).midX, accuracy: 1)
        XCTAssertGreaterThan(panel2.frame.maxY, try XCTUnwrap(frames[secondID]).maxY - 28)
        XCTAssertLessThan(panel2.frame.maxY, try XCTUnwrap(frames[secondID]).maxY)

        let panel3 = try XCTUnwrap(windows.prepareRequestPanel(third.item))
        XCTAssertTrue(panel1 === panel3)
        XCTAssertEqual(panel3.frame.midX, screen.midX, accuracy: 1)
        XCTAssertTrue(screen.contains(panel3.frame), "\(panel3.frame) outside \(screen)")
    }
}
