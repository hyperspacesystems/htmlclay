import AppKit

extension NSApplication {
    /// Quits from code that runs in a task. `terminate` waits in an event loop of its own until
    /// `applicationShouldTerminate` is answered, and no other main actor task gets a turn before the one that
    /// called it ends. An answer that comes from a task would never arrive, and the app would hang for good.
    public func terminateFromTask() {
        RunLoop.main.perform(inModes: [.common]) {
            MainActor.assumeIsolated { NSApp.terminate(nil) }
        }
    }
}
