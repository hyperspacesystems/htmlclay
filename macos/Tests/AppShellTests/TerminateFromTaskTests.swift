import XCTest
import AppKit
@testable import AppShell

/// Behaviour guarded: an app that quits itself from a task, such as the restart after an update, gets its
/// answer and quits. Bug that fails it: `NSApp.terminate(nil)` inside the task, which froze the app for good.
@MainActor
final class TerminateFromTaskTests: XCTestCase {
    private final class Answerer: NSObject, NSApplicationDelegate {
        var answered = false

        func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
            Task {
                answered = true
                sender.reply(toApplicationShouldTerminate: false)
            }
            return .terminateLater
        }
    }

    func testAnAnswerThatComesFromATaskArrives() async throws {
        let app = NSApplication.shared
        let before = app.delegate
        let answerer = Answerer()
        app.delegate = answerer
        defer { app.delegate = before }
        let rescue = Timer(timeInterval: 5, repeats: false) { _ in
            MainActor.assumeIsolated { NSApplication.shared.reply(toApplicationShouldTerminate: false) }
        }
        for mode in [RunLoop.Mode.common, .modalPanel, .eventTracking] { RunLoop.main.add(rescue, forMode: mode) }
        defer { rescue.invalidate() }

        Task { app.terminateFromTask() }
        while !answerer.answered, rescue.isValid { try await Task.sleep(nanoseconds: 50_000_000) }

        XCTAssertTrue(answerer.answered)
        XCTAssertTrue(rescue.isValid, "nothing answered until the rescue timer did")
    }
}
