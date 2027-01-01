import Foundation

public enum LaunchRole: Equatable, Sendable {
    case app(open: [String])
    case updateNow([String])
    case unregister
    case quitCopy(pid_t)
    case host
}

public enum LaunchWindow: Equatable, Sendable {
    case none
    case welcome
    case dashboard
}

public enum LaunchArguments {
    public static let coreEventClass: FourCharCode = 0x61657674
    public static let openApplicationEventID: FourCharCode = 0x6F617070
    public static let propDataKeyword: FourCharCode = 0x70726474
    public static let launchedAsLoginItemCode: FourCharCode = 0x6C676974

    public static func isLoginItemLaunch(_ event: NSAppleEventDescriptor?) -> Bool {
        guard let event,
              event.eventClass == coreEventClass,
              event.eventID == openApplicationEventID,
              let prop = event.paramDescriptor(forKeyword: propDataKeyword)
        else { return false }
        return prop.typeCodeValue == launchedAsLoginItemCode
    }

    /// What a launch shows. Welcome shows once; after that, opening Hyperclay Desktop by hand
    /// brings up the dashboard, since the app has no Dock icon and an open must show something.
    public static func firstWindow(welcomeDone: Bool, isLoginItem: Bool, hasPendingOpens: Bool, arguments: [String], hasProfile: Bool,
                                   afterUpdateRestart: Bool = false) -> LaunchWindow {
        if hasProfile || afterUpdateRestart || hasPendingOpens || arguments.contains("--no-welcome") { return .none }
        if !welcomeDone { return .welcome }
        return isLoginItem ? .none : .dashboard
    }

    public static func role(_ arguments: [String], fileExists: (String) -> Bool) -> LaunchRole {
        let rest = Array(arguments.dropFirst())
        guard let first = rest.first else { return .app(open: []) }
        if first == "update-now" { return .updateNow(Array(rest.dropFirst())) }
        if first == "--unregister" { return .unregister }
        if first == "quit-copy", rest.count == 2, let pid = pid_t(rest[1]) { return .quitCopy(pid) }
        if first == "--profile" || first == "--no-welcome" { return .app(open: []) }
        if first.hasPrefix("-NS") || first.hasPrefix("-Apple") || first.hasPrefix("-psn_") { return .app(open: []) }
        if rest.allSatisfy({ !$0.hasPrefix("-") && PageName.isOpenable($0) && fileExists($0) }) {
            return .app(open: rest)
        }
        return .host
    }
}
