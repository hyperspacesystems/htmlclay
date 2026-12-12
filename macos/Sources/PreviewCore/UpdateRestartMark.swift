import Foundation

/// Set when the app quits so Sparkle can start the new version, so that launch
/// is not taken for a person opening the app and greeted with the Welcome window.
public enum UpdateRestartMark {
    static let key = "restartingForUpdate"
    /// Longer than any install takes; an older mark is from a restart that never came.
    static let freshFor: TimeInterval = 600

    public static func set(_ defaults: UserDefaults, now: Date = Date()) {
        defaults.set(now, forKey: key)
    }

    /// Reads and clears the mark: true when this launch is the restart it was set for.
    public static func take(_ defaults: UserDefaults, now: Date = Date()) -> Bool {
        guard let at = defaults.object(forKey: key) as? Date else { return false }
        defaults.removeObject(forKey: key)
        let age = now.timeIntervalSince(at)
        return age >= 0 && age < freshFor
    }
}
