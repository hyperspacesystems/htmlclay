import Foundation

public enum Strings {
    public enum App {
        public static let name = "Hyperclay Desktop Preview"
    }
    public enum Panel {
        public static let openDashboard = "Open dashboard"
        public static let recentDocuments = "Recent HTML files"
        // COPY:C27.empty
        public static let noDocumentsTitle = "No recent HTML files"
        // COPY:C27.empty
        public static let noDocumentsSub = "Files you open from Finder or the dashboard show up here."
        public static let openAFile = "Open a file…"
        public static let installAnApp = "Install an app…"
        public static let startFromTemplate = "Start from a template"
        public static let review = "Review"
        public static let answer = "Answer"
        public static let pauseSyncing = "Pause syncing"
        public static let resumeSyncing = "Resume syncing"
        public static let syncPaused = "Syncing paused"
        public static let wantsSuffix = " wants"
        private static let homePrefix = "~/"
        public static func conflicts(folder: String, count: Int) -> String {
            count == 1 ? "\(folder): 1 HTML file changed in both places" : "\(folder): \(count) HTML files changed in both places"
        }
        public static func wantsProgram(document: String) -> String { "\(document) wants to run a program" }
        public static func fileMissing(versions: Int) -> String { "File moved or deleted · \(versions) versions kept" }
        public static let panelRunningNowTitle = "Running now"
        public static func panelRunningAIRow(engine: String, duration: String) -> String { Apps.runningAIRow(engine: engine, duration: duration) }
        public static let panelStop = "Stop"
        public static func panelRunningServiceRow(duration: String) -> String { Apps.runningServiceRow(duration: duration) }
        // COPY:C19
        public static let askAINoEngineNotice = "No AI tool is set up yet. Install Claude Code, Codex or Antigravity CLI, then try again."
        public static func followedCodeChanged(_ app: String) -> String { "\(app)'s code changed; full access still follows it" }
        public static let followedShowActivity = "Show Activity"
        // COPY:C19
        public static let newAppNoEngine = "No AI tool is set up yet. Install Claude Code, Codex or Antigravity CLI, then try again."
        public static let openAIEditingSettings = "Open AI Editing Settings"
        public static func documentSubtitle(place: String, opened: String) -> String { "\(droppingHome(place)) · \(opened)" }
        public static func syncing(_ count: Int, username: String) -> String { "Syncing \(count) \(count == 1 ? "file" : "files")… · @\(username)" }
        public static func upToDate(_ username: String) -> String { "Up to date · @\(username)" }
        public static func syncLine(_ sync: SyncState) -> String {
            if sync.paused { return syncPaused }
            if sync.syncingFiles > 0 { return syncing(sync.syncingFiles, username: sync.username) }
            return upToDate(sync.username)
        }
        private static func droppingHome(_ place: String) -> String {
            place.hasPrefix(homePrefix) ? String(place.dropFirst(homePrefix.count)) : place
        }
    }
    public enum Recover {
        public static let title = "Recover missing file"
        public static let save = "Recover"
    }
    public enum Menu {
        public static let settings = "Settings…"
        public static let checkForUpdates = "Check for updates…"
        public static let quit = "Quit Hyperclay Desktop"
        public static let rowOpen = "Open"
        public static let versionHistory = "Version history…"
        public static let installApp = "Install an app…"
        public static let showInFinder = "Show in Finder"
        public static let downloadFile = "Download as one HTML file…"
        public static let exportZip = "Export as zip…"
        public static let recoverMissing = "Recover missing file…"
        public static let removeFromRecent = "Remove from Recent"
        public static let recoveredChanges = "Recovered changes…"
        public static let noRecent = "No recent HTML files"
        public static let gear = "Hyperclay Desktop menu"
        public static func needsYou(_ count: Int) -> String { "Needs you (\(count))" }
        public static func version(_ version: String) -> String { "Hyperclay Desktop \(version)" }
        public static func restartToUpdate(_ version: String) -> String { "Restart to update to \(version)" }
    }
    public enum Welcome {
        public static let appName = "Hyperclay Desktop"
        // COPY:C27.title
        public static let windowTitle = "Welcome to Hyperclay Desktop"
        public static let title = "Build software in a single HTML file"
        public static let lead = "Open or create any HTML file with whatever interface you want. It saves changes straight back into itself, talks to local tools on your Mac, and syncs live with Hyperclay."
        public static let filesTitle = "Any interface you can imagine"
        public static let filesSub = "Edit in the browser. The file on your Mac updates as you go."
        public static let versionsTitle = "Single portable HTML file"
        public static let versionsSub = "Hyperclay Desktop keeps earlier versions of each HTML file."
        public static let localTitle = "Reshape files with your local AI agent"
        public static let localSub = "No account needed. It works offline."
        public static let moreTitle = "Local sites and folder sync"
        public static let openDashboard = "Open Dashboard"
        // copy: the welcome screen's secondary button, left of Open Dashboard (David's wording, 2026-12-05)
        public static let openFile = "Open a .hyperclay file"
        public static let allSet = "I'm all set"
        public static let openSettings = "Open Settings"
        public static let menuBarHint = "Hyperclay Desktop stays in your menu bar:"
    }
    public enum Settings {
        public static func title(_ pane: SettingsPane) -> String {
            switch pane {
            case .general: return "General"
            case .aiEditing: return "AI Editing"
            case .folders: return "Folders"
            case .sync: return "Sync"
            case .updates: return "Updates"
            case .apps: return "Apps"
            case .advanced: return "Advanced"
            }
        }
    }
    public enum Apps {
        public static let retiredBanner = "On the Mac, installed HTML file apps replace programs and AI tools in folders. To install one, open an HTML file and choose Install as app… in its menu. Hyperclay Desktop leaves your script files in ~/htmlclay/programs and keeps your old settings."
        public static let retiredDismiss = "Got it"
        public static let servicesRetiredBanner = "Background services will be removed in a later release. Yours keep working for now, and new ones can't be installed. HTML files can now run programs themselves, so ask each service's maker for a version that does."
        public static let showInstall = "Allow HTML file apps"
        public static let showInstallSub = "When off, installed apps do not open, open app windows save and close, and background services stop."
        public static let aiRead = "Read apps from elsewhere with AI"
        public static let aiReadSub = "Off by default. When on, installing an app from elsewhere sends its code and page structure, never text, saved data or embedded images, to the AI tool picked in the AI tab (or another if that one is missing) on your account. Findings are advice that never allows or blocks, and finding nothing never means safe."
        public static let dangerTitle = "Treat apps from somewhere else as yours"
        public static let dangerSub = "When on, every HTML file app from elsewhere is treated as one you made, with no questions or network limit."
        public static let dangerOnTitle = "Treat every HTML file app from somewhere else as your own?"
        public static let dangerOnMessage = "A downloaded app could quietly read what you copy (passwords, bank details, messages), use your AI account, change its own code without asking, reach any web address, and after one click on Full access run programs that read, change, delete or send away any file. A page still reaches only its own file unless you added its folder, Full access still asks once per app, and turning this off puts every check back."
        public static let dangerOnConfirm = "Turn On"
        public static let dangerOnNotice = "HTML file apps from somewhere else act as yours until you turn this off."
        // COPY:C27.picker
        public static let installPickerMessage = "Choose an HTML file (.hyperclay, .htmlclay or .html) to install as its own app"
        public static let installedTitle = "Installed apps"
        public static let empty = "Open an HTML file and choose Install as app… in its menu to add it here."
        public static let missingBadge = "HTML file missing"
        public static let open = "Open"
        public static let showInFinder = "Show in Finder"
        public static let showHTMLFile = "Show HTML File"
        public static let rename = "Rename…"
        public static let uninstall = "Uninstall…"
        public static let locate = "Locate File…"
        public static let originMine = "Made on this Mac"
        public static let originEcosystem = "Signed by Hyperclay Desktop"
        public static let originTeam = "From a shared folder"
        public static let originUnknown = "From outside this Mac"
        public static let unnamedApp = "HTML file app"
        public static let ownerYours = "Yours"
        public static let ownerElsewhere = "From elsewhere"
        public static let codeStateTitle = "Code"
        public static let codeStateAccepted = "Accepted"
        public static let codeStatePending = "Waiting for approval"
        public static let codeStatePendingSub = "Full access and kept folders wait until you review the updated code."
        public static let clipboardReadsTitle = "Clipboard reads"
        public static func clipboardReadsValue(_ count: Int) -> String {
            count == 1 ? "1 background read" : "\(count) background reads"
        }
        public static func activityClipboardReads(_ reads: Int) -> String {
            reads == 1 ? "1 clipboard read" : "\(reads) clipboard reads"
        }
        public static let claimTitle = "Ownership"
        public static let claimSub = "Confirm this HTML file is yours with a typed phrase so it runs as your own app."
        public static let claimButton = "I made this…"
        public static func stopNoticeBanner(name: String, command: String) -> String {
            "\(name) started \(command) for the first time after an outside edit."
        }
        public static let spotlightDescription = "HTML file app"
        public static let renameField = "App name"
        public static let renameConfirm = "Rename"
        public static let renameCancel = "Cancel"
        public static let renameNote = "If the app is open, renaming quits and reopens it."
        public static let uninstallLead = "This removes the app and its permissions, and deletes data it stored in its own window outside the HTML file. The HTML file and its versions stay where they are."
        public static let uninstallConfirm = "Uninstall"
        public static let uninstallCancel = "Cancel"
        public static let mayAskNoteYours = "Your app can use these right away, except full access, which asks first."
        public static let mayAskNoteElsewhere = "Notifications, copying to the clipboard, tray or menu bar items and staying on top work right away. Shortcuts, reading the clipboard, Ask AI and full access ask first."
        public static func renameTitle(_ name: String) -> String { "Rename \(name)" }
        public static func uninstallTitle(_ name: String) -> String { "Uninstall \(name)?" }
        public static let runningNowTitle = "Running now"
        public static func runningAIRow(engine: String, duration: String) -> String {
            let who = engine.isEmpty ? "AI" : engine
            return duration.isEmpty ? "Asking \(who)…" : "Asking \(who)… · \(duration)"
        }
        public static func runningMenuBarRow(duration: String) -> String {
            duration.isEmpty ? "Running in the menu bar" : "Running in the menu bar · \(duration)"
        }
        public static func runningServiceRow(duration: String) -> String {
            duration.isEmpty ? "Background service" : "Background service · \(duration)"
        }
        public static let servicesTitle = "Background services"
        public static let serviceStatusRunning = "Running"
        public static let serviceStatusStopped = "Idle"
        public static let serviceStatusRestarting = "Restarting…"
        public static let serviceStatusFailed = "Stopped (error)"
        public static let serviceStopButton = "Stop"
        public static let serviceRestartButton = "Restart"
        public static let serviceOpenFile = "Open HTML File"
        public static func serviceUninstallTitle(_ name: String) -> String { "Uninstall \(name)?" }
        public static let serviceUninstallBody = "Uninstalling stops the service and removes its permissions and access for allowed HTML files and folders. It can't be installed again. Your HTML file and its versions stay untouched on disk."
        public static let serviceCallersTitle = "Allowed HTML files and folders"
        public static let serviceCallersEmpty = "No HTML files or folders allowed yet."
        public static func serviceCallerFolder(_ folder: String) -> String { "Every HTML file in \(folder)" }
        public static func serviceCallerFile(_ file: String) -> String { "HTML file · \(file)" }
        public static func serviceCallerApp(_ app: String) -> String { "Installed app · \(app)" }
        public static let serviceCallerNever = "Never asks to use this service"
        public static let serviceGrantsTitle = "Pages allowed to use services"
        public static func serviceGrantRemoveTitle(caller: String, service: String) -> String { "Remove \(caller) from \u{201c}\(service)\u{201d}?" }
        public static let serviceGrantRemoveBody = "It will ask again the next time it calls this service."
        public static let activityServiceInstall = "Installed as a background service"
        public static func activityCallerAllowed(_ caller: String) -> String { "Allowed \(caller) to call this service" }
        public static func activityCallerNever(_ caller: String) -> String { "Chose Never for \(caller)" }
        public static func activityCallerRemoved(_ caller: String) -> String { "Removed permission for \(caller)" }
        public static func activityServiceCall(caller: String, op: String) -> String { "\(caller) called \u{201c}\(op)\u{201d}" }
        public static func runningAskFolderRow(engine: String, folder: String, duration: String) -> String {
            let who = engine.isEmpty ? "AI" : engine
            return duration.isEmpty ? "Asking \(who) about \(folder)…" : "Asking \(who) about \(folder)… · \(duration)"
        }
        public static func smallPowerAllowedRow(_ power: String) -> String {
            let name = Strings.powerName(power)
            return name.prefix(1).uppercased() + name.dropFirst() + " · Allowed"
        }
        public static func shortcutAllowedRow(_ combos: String) -> String { "Global shortcut \(combos) · Allowed" }
        public static let stop = "Stop"
        public static let keptTitle = "Kept folders and files"
        public static let removeKept = "Remove"
        public static let keptEmpty = "No folders or files kept for next time."
        public static let askAITitle = "Ask AI"
        public static let askAISub = "When on, this HTML file app can send questions to your AI Editing engine without asking."
        public static let askAIServiceSub = "When on, this service can send questions to your AI Editing engine without asking."
        public static let askAISubElsewhere = "When on, this app asks once before sending questions to your AI Editing engine. When off, it never can."
        public static func neverLine(_ power: String) -> String { "You chose Never for \(powerName(power))" }
        public static let allowAsking = "Allow Asking"
        public static let revokeAll = "Revoke All"
        public static let revokeAllRow = "Remove every permission this app holds"
        public static func revokeAllTitle(_ app: String) -> String { "Revoke all permissions for \(app)?" }
        public static let revokeAllBody = "Every kept folder and file and every permission you allowed will be removed, and the app will ask again next time. Your Ask AI setting and Never choices stay as they are."
        public static let revokeAllCancel = "Cancel"
        public static let revokeAllConfirm = "Revoke All"
        public static let pagesTitle = "Pages that can run commands"
        public static let pageAllowed = "Can run commands and change files on this Mac"
        public static let pageNever = "Never asks to run commands"
        public static func pageCommandAllowed(_ command: String) -> String { "Can run \(command)" }
        public static func pageCommandNever(_ command: String) -> String { "Never runs \(command)" }
        public static func pageFolderAllowed(_ command: String) -> String { "HTML files in this folder can run \(command)" }
        public static func pageTreeAllowed(_ command: String) -> String { "HTML files in this folder and its subfolders can run \(command)" }
        public static func pageFolderNever(_ command: String) -> String { "HTML files in this folder never run \(command)" }
        public static func pageCommandStarts(_ dir: String) -> String { ", started in \(dir)" }
        public static func pageRemoveCommandBody(_ command: String) -> String { "If \(command) is running, it stops now. Hyperclay Desktop asks again the next time it runs." }
        public static let pageRemove = "Remove…"
        public static func pageRemoveTitle(_ page: String) -> String { "Remove \(page)?" }
        public static let pageRemoveBody = "Commands it started stop now, and Hyperclay Desktop asks again the next time it runs a command or uses a file."
        public static let pageRemoveCancel = "Cancel"
        public static let pageRemoveConfirm = "Remove"
        public static let activityTitle = "Recent activity"
        public static let clearActivity = "Clear"
        public static let activityEmpty = "No activity yet."
        public static let activityInstall = "Installed as an HTML file app"
        public static func activityGrant(power: String, item: String = "") -> String { item.isEmpty ? "Allowed \(powerName(power))" : "Allowed keeping \(item)" }
        public static func appCommandStarts(_ dir: String) -> String { "Starts in \(dir)" }
        public static func activityCommandGrant(_ command: String, typed: Bool = false) -> String {
            typed ? "Allowed running \(command) (typed I UNDERSTAND)" : "Allowed running \(command)"
        }
        public static func activityCommandNever(_ command: String) -> String { "Chose Never for running \(command)" }
        public static func activityCommandRevoke(_ command: String) -> String { "Removed permission to run \(command)" }
        public static func activityNever(_ power: String) -> String { power == "ai" ? "Turned off Ask AI" : "Chose Never for \(powerName(power))" }
        public static func activityRevoke(power: String, item: String = "") -> String { item.isEmpty ? "Removed permission for \(powerName(power))" : "Removed access to \(item)" }
        public static let activityCodeChange = "Allowed updated code"
        public static let activityFollowedCode = "Code changed without asking while this HTML file stays yours"
        public static func activityFollowGrant(power: String = "", item: String = "") -> String {
            if !item.isEmpty { return "Allowed keeping \(item) while this HTML file stays yours" }
            return "Allowed \(power == "full-access" ? "full access" : powerName(power)) while this HTML file stays yours"
        }
        public static let activityUnfollowNotMine = "Asking again on code changes because this HTML file is no longer yours"
        public static let activityUnfollowAskAgain = "Chose Ask Again on Code Changes"
        public static let activityHourlyGrant = "Allowed asking AI more than 60 times an hour until midnight"
        public static let activityClaim = "Marked this HTML file as yours (typed I UNDERSTAND)"
        public static let followsRow = "Doesn't ask again after code changes while this HTML file stays yours"
        public static let fullAccessAllowed = "Full access · Allowed"
        public static func fullAccessAllowedRow(typed: Bool) -> String {
            typed ? Strings.Apps.fullAccessAllowed + " (typed I UNDERSTAND)" : Strings.Apps.fullAccessAllowed
        }
        public static let askAgainOnCodeChanges = "Ask Again on Code Changes"
        public static let revoke = "Revoke"
        public static func activityCommandStart(_ command: String) -> String { "Started \(command)" }
        public static func activityCommandEnd(_ end: String, exitCode: Int? = nil, duration: String = "", command: String = "") -> String {
            let subject = command.isEmpty ? "Command" : command
            let base: String
            switch end {
            case "exited": base = "\(subject) exited with code \(exitCode ?? 0)"
            case "stopped": base = "\(subject) stopped"
            case "timeout": base = "\(subject) timed out"
            case "revoked": base = "\(subject) stopped when permission was removed"
            case "reload": base = "\(subject) stopped when the page reloaded"
            case "quit": base = "\(subject) stopped when the app quit"
            case "code-change": base = "\(subject) stopped because the file's code changed"
            case "host-gone": base = "\(subject) stopped when Hyperclay Desktop quit"
            default: base = "\(subject) ended"
            }
            return duration.isEmpty ? base : "\(base) · \(duration)"
        }
        public static func activityFullAccessGrant(typed: Bool = false, follow: Bool = false) -> String {
            if follow { return "Allowed full access while this file stays yours" }
            return typed ? "Allowed full access (typed I UNDERSTAND)" : "Allowed full access"
        }
        public static func activityAllowedCode(follow: Bool = false, typed: Bool = false) -> String {
            if follow { return "Code changed while full access followed this file" }
            return typed ? "Allowed updated code (typed I UNDERSTAND)" : "Allowed updated code"
        }
        public static let filterCommands = "Commands"
        public static let filterFiles = "Files"
        public static let filterAskAI = "Ask AI"
        public static func runningCommandRow(command: String, duration: String) -> String {
            duration.isEmpty ? command : "\(command) · \(duration)"
        }
        public static func activityFiles(folder: String, reads: Int, writes: Int, trashed: Int) -> String {
            var parts: [String] = []
            if reads > 0 { parts.append(reads == 1 ? "1 read" : "\(reads) reads") }
            if writes > 0 { parts.append(writes == 1 ? "1 write" : "\(writes) writes") }
            if trashed > 0 { parts.append(trashed == 1 ? "1 item moved to the Trash" : "\(trashed) items moved to the Trash") }
            guard !parts.isEmpty else { return "" }
            return "\(folder): \(parts.joined(separator: ", "))"
        }
        public static func activityFullAccessFiles(reads: Int, writes: Int, trashed: Int) -> String {
            activityFiles(folder: "Full access", reads: reads, writes: writes, trashed: trashed)
        }
        public static func activityAI(engine: String, duration: String, end: String, folder: String = "", files: Int = 0) -> String {
            let who = engine.isEmpty ? "AI" : engine
            let base: String
            if !folder.isEmpty {
                base = "Asked \(who) about \(folder)"
            } else if files == 1 {
                base = "Asked \(who) about 1 file"
            } else if files > 1 {
                base = "Asked \(who) about \(files) files"
            } else {
                base = "Asked \(who)"
            }
            let outcome: String
            switch end {
            case "done": outcome = "answered"
            case "stopped": outcome = "stopped"
            case "too_large": outcome = "too long"
            case "bad_json": outcome = "no valid JSON reply"
            default: outcome = "failed"
            }
            return duration.isEmpty ? "\(base) · \(outcome)" : "\(base) · \(duration) · \(outcome)"
        }
        public static func activityStop(_ power: String = "") -> String { power == "ai" ? "Stopped an Ask AI request" : "Stopped a running task" }
        public static func activityTimed(_ line: String, time: String) -> String { time.isEmpty ? line : "\(line) · \(time)" }
        public static func mayAskLine(_ power: String) -> String? {
            switch power {
            case "full-access": return "May ask for: run commands and change files"
            case "files": return "May ask for: read and change files and folders you choose"
            case "menu-bar": return "May ask for: add a menu bar item and keep running when closed"
            case "shortcuts": return "May ask for: use global keyboard shortcuts"
            case "clipboard": return "May ask for: use the clipboard"
            case "notifications": return "May ask for: show notifications"
            case "always-on-top": return "May ask for: stay on top of other windows"
            case "ai": return "May ask for: use Ask AI"
            default: return nil
            }
        }
    }
    public enum Folders {
        public static let title = "Folders"
        public static let intro = "Choose folders on this Mac to open in your dashboard, serve locally or sync."
        public static let serveCardTitle = "Trust and serve a folder"
        public static let serveCardSub = "Gives a folder its own local web address so HTML files save changes to disk and share assets."
        public static let addFolder = "Add Folder…"
        public static let open = "Open"
        public static let openInDashboard = "Open in Dashboard"
        public static let openInFinder = "Open in Finder"
        public static let finder = "Finder"
        public static let more = "More"
        public static let less = "Less"
        // David's wording (2026-11-30): removes the folder from Hyperclay Desktop, which stops trusting, serving and syncing it
        public static let remove = "Remove"
        // David (2026-11-30): the button under More
        public static let removeFolder = "Remove folder"
        public static let openLink = "Open Link"
        public static let copyAddress = "Copy Address"
        public static let httpPrefix = "http://"
        public static func addressURL(url: String, address: String) -> URL? {
            if !url.isEmpty, let parsed = URL(string: url) { return parsed }
            if !address.isEmpty { return URL(string: httpPrefix + address) }
            return nil
        }
        public static func copyPathLabel(_ name: String) -> String { "Copy path for \(name)" }
        public static func copyPathHelp(_ path: String) -> String { "Copy full path (\(path))" }
        public static func copiedPath(_ path: String) -> String { "Copied \(path) to the clipboard." }
        public static func insideParent(_ parent: String) -> String { "Inside \(parent)" }
        public static let serveLocally = "Serve on this Mac"
        public static let copy = "Copy"
        public static let stopSyncing = "Stop Syncing"
        public static let syncNotConnected = "Not connected"
        public static let connectHyperclay = "Connect Hyperclay…"
        public static let elbow = "└"
        public static let serveMenu = "Add a folder…"
        public static let connectMenu = "Connect Hyperclay…"
        public static let openHyperclayNote = "Build 1: this would open your folders on Hyperclay."
        public static let emptyTitle = "Add a folder to open and save HTML files"
        public static let emptySub = "HTML files in an added folder save changes to disk and can link to each other."
        public static let readAccessTitle = "Read access"
        public static let readAccessHelp = "Folders you allowed a page to read. Removing one makes the page ask again."
        public static let readAccessRemove = "Remove access"
        public static func readAccessRemoveLabel(_ folder: String) -> String { "Remove access to \(folder)" }
        public static func readAccessPages(_ pages: [String]) -> String {
            guard let first = pages.first.map(ProgramControls.documentLabel) else { return "No HTML files open right now" }
            return pages.count == 1 ? "Readable by \(first)" : "Readable by \(first) and \(pages.count - 1) more"
        }
        public static let moveTitle = "Add Hyperclay Local folders"
        public static let moveSub = "Trust and serve your existing folders in Hyperclay Desktop. Your files stay where they are."
        public static let move = "Add folders…"
        public static let onThisMac = "On this Mac"
        public static let onlyOnThisMac = "Only on this Mac"
        public static let setUp = "Set up…"
        public static let openHyperclay = "Open Hyperclay ↗"
        public static func rootRoute(_ id: String) -> String { "/roots/\(id)/files" }
        public static func trustedRoute(_ id: String) -> String { "/trusted/\(id)/files" }
        public static func pathAndAddress(path: String, address: String) -> String { "\(path) · \(address)" }
        public static func copied(_ address: String) -> String { "Copied \(address) to the clipboard." }
        public static func accountGroup(username: String) -> String { "Hyperclay · @\(username)" }
        public static func inside(parent: String, path: String) -> String { "Inside \(parent) · \(path)" }
        public static func viewOnlyTeams(_ count: Int) -> String {
            count == 1 ? "1 team you can only view" : "\(count) teams you can only view"
        }
    }
    public enum Sync {
        public static let title = "Sync with Hyperclay"
        // copy: the sync pane before connecting, beside Connect: answers "does connecting sync at once" (Carbon, picked by David 2026-11-25)
        public static let inviteLead = "Connecting syncs nothing."
        public static let invite = "You need to pick a folder before syncing starts."
        public static let connect = "Connect Hyperclay…"
        public static let benefit1Title = "Cloud backup & sync"
        public static let benefit1Sub = "Keep synced folders backed up online so you can edit anywhere."
        public static let benefit2Title = "Work with your team"
        public static let benefit2Sub = "Edit the same HTML file together live and share links anytime."
        public static let benefit3Title = "Publish to the web"
        public static let benefit3Sub = "Give any HTML file or folder its own web address to share."
        // copy: the sync pane's three steps before connecting, matching ConnectSheet, AccountFolderSheet and TeamSetupSheet
        public static let stepsTitle = "What happens when you connect"
        public static let step1Title = "Enter your sync key"
        public static let step1Body = "Paste your username and hcsk_ key from your dashboard."
        public static let step2Title = "Choose one Mac folder"
        public static let step2Body = "Pick a new or existing folder for your whole account."
        public static let step3Title = "Confirm to start sync"
        public static let step3Body = "Click Set up and sync to start. Set up teams later in empty folders."
        public static let replaceKey = "Replace key…"
        public static let disconnect = "Disconnect…"
        public static let viewOnly = "Can't sync here"
        public static let disconnectTitle = "Disconnect from Hyperclay?"
        public static let disconnectMessage = "Syncing stops and Hyperclay Desktop removes your sync key from this Mac. Your files stay here. Connect the same account again to sync the same folders."
        public static let disconnectConfirm = "Disconnect"
        public static let syncing = "Syncing to Hyperclay"
        public static let folders = "Folders"
        public static let syncingWord = "syncing"
        public static let setUp = "Set up…"
        public static let keyRefusedTitle = "Your sync key no longer works"
        public static let keyRefusedSub = "All folders stopped syncing. Your files are safe on this Mac."
        public static let reconnect = "Reconnect…"
        public static let wouldReplaceKey = "Build 1: this would ask for a new sync key."
        public static let keyInFile = "Your sync key stays in a file only you can read because this computer has no keychain."
        public static let wouldOpenSite = "Build 1: this would open Hyperclay in your browser."
        public static func account(_ username: String) -> String { "@\(username)" }
        public static func connected(keySuffix: String, server: String = "") -> String {
            // copy: the account row when the server is not hyperclay.com, its address and the key's last characters
            server.isEmpty ? "Connected · sync key ending \(keySuffix)" : "Connected to \(server) · sync key ending \(keySuffix)"
        }
        public static func syncingFiles(_ n: Int, lastFinished: String) -> String {
            let base = "Syncing \(n) \(n == 1 ? "file" : "files")…"
            return lastFinished.isEmpty ? base : base + " · last finished \(lastFinished)"
        }
        public static func upToDate(lastFinished: String) -> String {
            lastFinished.isEmpty ? "Up to date" : "Up to date · last finished \(lastFinished)"
        }
        public static func folderLine(path: String, state: String) -> String { "\(path) · \(state)" }
        public static let stateUpToDate = "up to date"
        public static let statePaused = "paused"
        public static let stateOff = "not syncing"
        public static let stateConflicts = "needs you"
        public static func diskAway(_ folder: String) -> String { "\(folder) not connected" }
        public static func downloading(done: Int, total: Int) -> String { "downloading \(done) of \(total)" }
        public static func review(_ n: Int) -> String { "Review \(n) in dashboard" }
    }
    public enum FolderPage {
        public static let trusted = "Trusted"
        public static let trustedSub = "Lets HTML files in this folder save changes to disk and link to each other. Turning this off also stops serving and syncing."
        public static let trustedSubNotServed = trustedSub
        public static let trustedSubServed = trustedSub
        public static let serve = "Serve on this Mac"
        public static let serveSubOff = "Gives a web address on this Mac, and lets .html files save too"
        public static let serveSubOn = "Local web address and .html saving enabled."
        public static let serveSubOnlyOnThisMac = " · Only on this Mac"
        public static let address = "Address"
        public static let copy = "Copy address"
        public static let versions = "Versions and uploads"
        public static let show = "Show"
        public static let sync = "Sync with Hyperclay"
        public static let syncSub = "Turning off disconnects sync while keeping files served on this Mac."
        public static let onlyOnThisMac = "Only on this Mac"
        public static let onlyOnThisMacSub = "Connect your Hyperclay account to sync folders."
        public static let connect = "Connect…"
        public static let folderHistory = "Folder history"
        public static func sharedTitle(_ service: String) -> String { "Ask before new code from \(service) runs" }
        public static let sharedSub = "Apps in this folder ask you before running code that changed somewhere other than this computer."
        public static let sharedAppSub = "Applies to every app in this HTML file's folder."
        /// Placeholders for Carbon: Send from hyperclay.com in a synced folder's
        /// settings, the same lines and limits as the dashboard's foldersRemoteSend*.
        public static let remoteSendTitle = "Send from hyperclay.com"
        public static let remoteSendSub = "Switch on a folder to let its HTML files on hyperclay.com send to their linked agent sessions on this Mac."
        public static let remoteSendSessionsOff = "Agent sessions are off. Turn on Let HTML files send to agent sessions in AI Editing."
        public static let remoteSendSettingUp = "Switching on…"
        public static let remoteSendNested = "Inside or around a folder already switched on"
        public static let remoteSendNotEligible = "Collection folders cannot be switched on"
        public static let remoteSendError = "Could not switch on. Will try again"
        public static let remoteSendUnavailable = "Not available on hyperclay.com right now"
        public static func remoteSendWaiting(_ count: Int) -> String { "\(count) waiting" }
        public static let remotePasskeysTitle = "Trusted passkeys"
        public static let remotePasskeysSub = "Switch on a passkey to let this Mac deliver sends it confirms; sends confirmed with a passkey that is off wait until you switch it on."
        public static func remotePasskeyAdded(_ date: String) -> String { "Added \(date)" }
        public static func remotePasskeyFirstSeen(_ date: String) -> String { "First seen here \(date)" }
        public static let remotePasskeyChanged = "This passkey's public key changed on hyperclay.com, so its sends wait."
        public static func remotePasskeyChangedTitle(_ name: String) -> String { "Trust a new key for \(name)?" }
        public static let remotePasskeyChangedMessage = "hyperclay.com now reports a different public key for this passkey. A real passkey never changes its key, so either you replaced it or hyperclay.com was tampered with. If you did not replace it, leave it off and check your passkeys on hyperclay.com."
        public static let remotePasskeyChangedConfirm = "Trust new key"
        /// The question before a shared switch turns off: the host's words
        /// (TextGrantSharedOff and TextGrantSharedOffYes in internal/appcore/copy.go),
        /// which Windows and Linux ask in a dialog of their own.
        public static let sharedOffTitle = "Stop asking before new code runs in this folder?"
        public static func sharedOffMessage(_ path: String, _ service: String) -> String {
            "\(path)\n\nApps here will run code that arrives through \(service) without asking you first."
        }
        public static let sharedOffConfirm = "Stop asking"
        public static let cancel = "Cancel"
        public static let disconnect = "Disconnect"
        public static func pathLine(path: String, documents: Int) -> String { "\(path) · \(documents) HTML files" }
        public static func childrenTitle(count: Int, parent: String) -> String { "\(count) trusted folders inside \(parent) keep their own address" }
        public static func childrenSub(parent: String) -> String { "HTML files in them stay separate from \(parent) and keep their own browser data." }
        public static func mergeButton(parent: String) -> String { "Merge into \(parent)…" }
        public static func versionsSub(size: String) -> String { "Kept in this folder · \(size)" }
        public static func versionsNote(folder: String) -> String { "Build 1: this would list the versions and uploads kept in \(folder)." }
        public static func accountTitle(username: String) -> String { "@\(username)" }
        // Carbon High, copy-trust-serve-move/carbon-remove.json (2026-11-30)
        public static func removeTitle(_ name: String) -> String { "Remove \(name) from Hyperclay Desktop?" }
        public static let removeMessage = "Hyperclay Desktop stops serving this folder. Open HTML files there stop saving until you open them in Hyperclay Desktop or add the folder again. Your files stay on this Mac."
        public static let removeSyncedMessage = "Hyperclay Desktop stops serving and syncing this folder. Open HTML files there stop saving. Your files stay on this Mac, and the copy on Hyperclay is not deleted."
        public static func unsavedRemoveTitle(_ name: String) -> String { "Unsaved edits in \(name)" }
        public static func unsavedRemoveMessage(_ documents: [String]) -> String {
            "Open HTML files with unsaved edits: \(documents.joined(separator: ", ")). Save them in their browser tabs first, or discard those edits and remove this folder."
        }
        public static let discardAndRemove = "Discard edits and remove"
        public static func disconnectTitle(_ name: String) -> String { "Disconnect \(name)?" }
        public static func disconnectMessage(_ name: String, team: Bool) -> String {
            let base = "Your files stay on this Mac and keep being served. Changes no longer sync."
            return team ? base + " AI editing keeps treating it as a team folder." : base
        }
        public static func mergeTitle(child: String, parent: String) -> String { "Merge \(child) into \(parent)?" }
        public static func mergeMessage(child: String, parent: String, documents: Int) -> String {
            "\(child)'s \(documents) HTML files will move to \(parent)'s address, where HTML files in \(parent) can link to and change each other. Anything those HTML files saved in the browser stays behind at \(child)'s old address. Your files on disk stay right where they are."
        }
        public static func mergeAction(parent: String) -> String { "Merge into \(parent)" }
        public static func relinkTitle(_ name: String) -> String { "Find \(name)?" }
        public static let relinkLead = "Choose where this folder moved. It keeps its id, name, and address."
    }
    public enum Programs {
        public static let addProgram = "Add program…"
        public static let intro = "Allow trusted HTML files to run programs and scripts on this Mac."
        public static let waitingForYou = "Waiting for you"
        public static let builtin = "Built-in programs"
        public static let programs = "Your programs"
        public static let openExample = "Open example"
        public static let noPermissionYet = "No HTML file has permission yet. Open the example above to try it."
        public static func enableBuiltin(_ title: String) -> String { "Enable \(title)" }
        public static let fileSearch = "File search"
        public static let fileConverter = "Image converter"
        public static let folderWatcher = "Folder watcher"
        public static let builtinDot = " · "
        public static let noneYetOn = "No HTML file may run it yet"
        public static let searchDoes = "Searches file names and text inside files"
        public static let searchOffSub = "Searches file names and text inside files in a folder you allow."
        public static let searchEnableSub = "Lets allowed HTML files search file names and text inside files in a folder you choose. HTML files ask for it as “file-search”."
        public static let searchExample = "filesearch.htmlclay"
        public static let searchExampleSub = "Search a folder by word or file type and reveal matches in Finder."
        public static let convertDoes = "Converts and resizes images"
        public static let convertOffSub = "Converts and resizes PNG, JPEG, GIF, BMP, TIFF and WebP images, and converts HEIC photos to those formats."
        public static let convertEnableSub = "Lets allowed HTML files convert and resize PNG, JPEG, GIF, BMP, TIFF and WebP images, and save HEIC photos in those formats. HTML files ask for it as “file-convert”."
        public static let convertExample = "imageconverter.htmlclay"
        public static let convertExampleSub = "Convert images between formats and sizes right inside a page."
        public static let watchDoes = "Tells an HTML file when files in a folder change"
        public static let watchOffSub = "Tells an HTML file when files in an allowed folder are added, changed or removed."
        public static let watchEnableSub = "Lets allowed HTML files watch an allowed folder and hear when files are added, changed or removed. HTML files ask for it as “folder-watch”."
        public static let watchExample = "folderactivity.htmlclay"
        public static let watchExampleSub = "Watch a folder live as files arrive, change or get deleted."
        public static func example(_ name: String) -> String { "Example: \(name)" }
        public static let answer = "Answer…"
        public static let findIt = "Find it…"
        public static let allTrusted = "All HTML files in trusted folders"
        public static let blockedDocuments = "Blocked HTML files"
        public static let askAgain = "Ask again"
        public static let noneYet = "No HTML file may run it until you allow one."
        public static func wants(document: String, program: String) -> String { "\(document) wants “\(program)”" }
        public static func mayRun(_ document: String) -> String { "\(document) may run it" }
        public static func mayRunCount(_ count: Int) -> String { "\(count) HTML files may run it" }
        public static func fileMissing(_ count: Int) -> String {
            count == 1 ? "file missing · 1 HTML file uses it" : "file missing · \(count) HTML files use it"
        }
        public static func wouldFind(_ name: String) -> String { "Build 1: this would ask you where \(name) went." }
        public static func aiEditAllowedFor(_ document: String) -> String { "Allowed for \(document)" }
        public static func aiEditAllowedCount(_ count: Int) -> String { "Allowed for \(count) HTML files" }
        public static func aiEditWaiting(document: String) -> String { "Allow AI editing for \(document)?" }
        public static let aiAgent = "AI agent"
    }
    public enum ProgramPage {
        public static let runsAsYou = "This program runs as you. It can read and change any file you can."
        public static let whoMayRun = "Who may run it"
        public static let aiEditNote = "An AI tool on this Mac rewrites selected text when you press ⌘J. Turn AI editing on or off in Settings › AI Editing."
        public static let allTrustedTitle = "All HTML files in my trusted folders"
        public static let allTrustedSub = "HTML files in your own trusted folders run it without asking, after the one warning for an HTML file nobody vouches for. Team folders still ask one HTML file at a time."
        public static let removeAccess = "Remove access"
        public static let accessRemoved = "Access removed"
        public static let allowAgain = "Allow again…"
        public static let chooseAnotherFile = "Choose another file…"
        public static let removeAllAccess = "Remove all access"
        public static func removeAllTitle(_ title: String) -> String { "Remove all access to \(title)?" }
        public static let removeAllBody = "No HTML file can use it until you allow it again."
        public static let cancel = "Cancel"
        public static let showInFinder = Menu.showInFinder
        public static func pathLine(path: String, ready: Bool, name: String) -> String {
            "\(path) · \(ready ? "ready" : "file missing") · HTML files ask for it as “\(name)”"
        }
    }
    public enum General {
        public static let title = "General"
        public static let openAtLogin = "Open Hyperclay Desktop at login"
        public static let aiTitle = "AI editing"
        public static let aiEnableTitle = "Enable AI editing"
        public static let aiSub = "Press ⌘J in an HTML file to rewrite selected elements using an AI CLI on this Mac. Only the selected HTML and your prompt are sent."
        public static let aiColTool = "TOOL"
        public static let aiColModel = "MODEL"
        public static let aiColEffort = "EFFORT"
        public static let aiFoundHere = "Found on this Mac"
        public static let aiNotFound = "Not found on PATH"
        public static let aiAgyFound = "Antigravity CLI (agy)"
        public static let aiAgyNotFound = "Install Antigravity CLI (agy)"
        public static let aiModel = "Model"
        public static func aiModelLabel(_ tool: String) -> String { "\(tool) model" }
        public static let aiToolClaude = "Claude"
        public static let aiToolCodex = "Codex"
        public static let aiToolGemini = "Gemini"
        public static let aiCodexDefault = "Codex default"
        public static let aiEffort = "Effort"
        public static func aiModelDisplayName(_ id: String) -> String {
            switch id {
            case "claude-opus-5-5": return "Claude Opus 5.5"
            case "claude-sonnet-5-5": return "Claude Sonnet 5.5"
            case "claude-fable-5-2": return "Claude Fable 5.2"
            case "gpt-5.6-sol": return "GPT-5.6 Sol"
            case "gpt-6-astra": return "GPT-6 Astra"
            case "gemini-4-carbon": return "Gemini 4 Carbon"
            case "gemini-4-neon": return "Gemini 4 Neon"
            case "gemini-4-argon": return "Gemini 4 Argon"
            case "gemini-3.8-flash": return "Gemini 3.8 Flash"
            default: return id
            }
        }
        public static func aiEffortName(_ effort: String) -> String {
            switch effort {
            case "low": return "Low"
            case "medium": return "Medium"
            case "high": return "High"
            case "xhigh": return "Extra high"
            case "max": return "Max"
            default: return effort
            }
        }
        // COPY:C19
        public static let aiNoTools = "No AI tool is set up yet. Install Claude Code, Codex or Antigravity CLI, or set a custom command above."
        public static let aiCustomTitle = "Custom command"
        public static let aiCustomSub = "Use any other command line tool on this Mac"
        public static let aiCustomButton = "Configure…"
        public static let aiCustomSheetTitle = "Custom AI command"
        public static let aiCustomLead = "Enter the command Hyperclay Desktop should run when you rewrite selected text. Hyperclay Desktop sends your selection and request to this command and puts its reply into the page."
        public static let aiCommand = "Command"
        public static let aiCommandPlaceholder = "ollama run qwen2.5-coder:14b"
        public static let aiCommandNote = "Write {prompt} where the request text belongs. If you leave {prompt} out, Hyperclay Desktop sends the request straight into the command."
        public static let aiSaveCommand = "Save command"
        public static let aiSaveFailed = "That command could not be saved."
        public static let appearanceTitle = "Appearance"
        public static let appearanceSub = "Controls Hyperclay Desktop's Mac windows and the browser dashboard."
        public static let appearanceSystem = "System"
        public static let appearanceLight = "Light"
        public static let appearanceDark = "Dark"
        public static let dashboard = "Dashboard"
        public static let dashboardAddress = "htmlclay.localhost:1212"
        public static let open = "Open"
        public static let welcome = "Welcome window"
        public static let showAgain = "Show again"
        public static let documentsLine = ".hyperclay files open in your default browser."
    }
    public enum YourName {
        public static let heading = "Your name"
        public static let useName = "Use my name in HTML files"
        public static let offSub = "Shown in HTML files that support showing your name beside your edits and comments."
        public static let name = "Name"
        public static let placeholder = "Your name"
        public static let accountSub = "Your Hyperclay name"
        public static let change = "Change on Hyperclay ↗"
        public static let note = "Saved in supported HTML files beside your edits and comments, and visible when shared."
        public static let wouldChange = "Build 1: this would open your Hyperclay profile."
    }
    public enum Files {
        public static let title = ".hyperclay files"
        public static let switchTitle = "Open .hyperclay files in Hyperclay Desktop"
        public static let headline = "Single files that save their own changes"
        public static let lead = "Double-click any .hyperclay or .htmlclay file in Finder. It opens in your default browser, and every edit saves right back into that same file on your Mac."
        public static let opensTitle = "Hyperclay Desktop opens .hyperclay files"
        public static let opensSub = "Double-click any .hyperclay or .htmlclay file to open it in your browser and save changes back to disk."
        public static let defaultPill = "Default"
        public static let otherTitle = "Another app opens .hyperclay files"
        public static let otherUnknownSub = "Hyperclay Desktop is not currently the default app for .hyperclay files."
        public static let makeDefault = "Make Hyperclay Desktop the default"
        public static let openWithTitle = "Show Hyperclay Desktop in Open With for .html files"
        public static let openWithSub = "Right-click any regular .html file in Finder and choose Open With to edit and save it in Hyperclay Desktop. Your default app for .html files stays the same."
        public static let openWithMac = "macOS always includes Hyperclay Desktop in Open With for .html files while Hyperclay Desktop is installed on your Mac."
        public static let openWithTip = "Tip: Right-click any regular .html file in Finder and choose Open With › Hyperclay Desktop."
        public static let stopTitle = "Stop opening .hyperclay files"
        public static let stopSubOn = "Turns off double-click opening in Finder so macOS hands .hyperclay files to another app."
        public static let stopSubOff = "Hyperclay Desktop is not currently set to open .hyperclay files."
        public static let turnOff = "Turn off…"
        public static let stopConfirmTitle = "Stop opening .hyperclay files with Hyperclay Desktop?"
        public static let stopConfirmBody = "Double-clicking a .hyperclay file in Finder will no longer open it in Hyperclay Desktop. Your files do not change, and you can make Hyperclay Desktop the default again here anytime."
        public static let stopConfirm = "Stop opening"
        public static let cancel = "Cancel"
        public static func otherSub(_ app: String) -> String {
            "Currently opens in \(app). Turn on to make Hyperclay Desktop the default."
        }
    }
    public enum Updates {
        public static let youAreOnLatest = "You're on the latest version"
        public static let unavailableTitle = "Automatic updates are off for this build"
        public static func unavailableBuildSub(_ version: String) -> String {
            "Hyperclay Desktop \(version) · Test and development builds don't auto-update"
        }
        public static func unavailableMoveSub(_ version: String) -> String {
            "Hyperclay Desktop \(version) · Move Hyperclay Desktop to Applications to enable updates"
        }
        public static func latest(_ version: String) -> String { "Hyperclay Desktop \(version)" }
        public static func latest(_ version: String, checked: String) -> String { "Hyperclay Desktop \(version) · Checked \(checked)" }
        public static let justNow = "just now"
        public static let checkFailed = "Couldn't check for updates"
        public static func checkFailedSub(_ version: String, tried: String) -> String { "Hyperclay Desktop \(version) · Tried \(tried)" }
        public static let checking = "Checking for updates…"
        public static func checkingYouHave(_ version: String) -> String { "You have Hyperclay Desktop \(version)" }
        public static func readySub(_ current: String) -> String { "You have \(current) · Downloaded and ready to install" }
        public static func ready(_ version: String) -> String { "Hyperclay Desktop \(version) is ready" }
        public static func youHave(_ version: String, checked: String) -> String { "You have \(version) · checked \(checked)" }
        public static let restart = "Restart to update"
        public static func current(_ version: String) -> String { "Hyperclay Desktop \(version)" }
        public static func upToDate(checked: String) -> String { "Up to date · checked \(checked)" }
        public static let checkNow = "Check now"
        public static let automatic = "Update automatically"
        public static let restartNote = "Hyperclay Desktop finishes saves and sync before it restarts."
        public static let whatsNew = "What's new"
        public static let changelogRowTitle = "See our latest updates"
        public static let viewChangelog = "View changelog"
        public static let versionDot = "."
        public static func wouldRestart(_ version: String) -> String { "Build 1: this would restart Hyperclay Desktop into \(version)." }
        public static let wouldCheck = "Build 1: this would check for a new version."
        public static let whatsNewURL = "https://htmlclay.com/changelog"
        /// What's new opens the changelog page at the running version's entry.
        public static func whatsNewLink(_ version: String) -> URL? {
            let bare = version.hasPrefix("v") ? String(version.dropFirst()) : version
            return URL(string: whatsNewURL + "#v" + bare)
        }
        // copy: dialog title when an AI edit or a document's program is still running at Restart to update, max 50 chars
        public static let runningWorkTitle = "Something is still running"
        // copy: dialog body for the same, says restarting stops it, max 140 chars
        public static let runningWorkBody = "Restarting Hyperclay Desktop stops any running AI edit, Ask AI request, command or sync."
        // copy: the destructive button in that dialog, max 20 chars
        public static let restartAnyway = "Restart anyway"
        // copy: notice title when Restart to update was chosen but Hyperclay Desktop has not restarted after 40 seconds, max 50 chars
        public static let notStartedTitle = "The update hasn't started yet"
        // copy: notice body for the same, what the person can do, max 140 chars
        public static let notStartedBody = "Quit and reopen Hyperclay Desktop to finish the update, or keep working and it will install the next time you quit."
        // copy: notice title when Hyperclay Desktop could not get ready to restart for an update, max 50 chars
        public static let restartFailedTitle = "Hyperclay Desktop couldn't restart to update"
        // copy: notice body for the same, says nothing was lost and it keeps running, max 140 chars
        public static let restartFailedBody = "Nothing was lost and Hyperclay Desktop is still running. Try Restart to update again in a moment."
        // copy: Updates pane status row, the status menu row and the panel while Sparkle downloads a found update, %@ is the version, max 40 chars
        public static func downloading(_ version: String) -> String { "Downloading Hyperclay Desktop \(version)…" }
        // copy: alert title after a Check for updates the person asked for found nothing newer, max 50 chars
        public static let latestAlertTitle = "Hyperclay Desktop is up to date"
        // copy: alert body for the same, %@ is this version, max 140 chars
        public static func latestAlertBody(_ version: String) -> String { "Hyperclay Desktop \(version) is the newest version." }
        // copy: alert title when a Check for updates the person asked for could not check, max 50 chars
        public static let failedAlertTitle = "Hyperclay Desktop couldn't check for updates"
        // copy: alert body for the same, what to do, max 140 chars
        public static let failedAlertBody = "The update server could not be reached, or the download stopped. Check your connection and try again in a moment."
    }
    public enum Advanced {
        public static let port = "Port"
        public static let portSub = "The number at the end of every local web address on this Mac, such as htmlclay.localhost:1212."
        public static let portNumber = "1212"
        public static let changePort = "Change port…"
        public static let changePortTitle = "Change Hyperclay Desktop's port?"
        public static let changePortField = "New port"
        public static let changePortAction = "Change port"
        public static let portRange = "Enter a port number between 1024 and 65535."
        public static let appLog = "App log"
        public static let appLogSub = "Errors from opening or saving HTML files, trusting folders, and installed HTML file apps."
        public static let syncLog = "Sync log"
        public static let syncLogSub = "Uploads, downloads, and connection details for Hyperclay."
        public static func portCurrent(_ port: Int) -> String { "Currently \(port)" }
        public static func portMoveBody(_ port: Int) -> String {
            "Every Hyperclay Desktop address on this Mac will use the new port, so you will need to update your bookmarks. Anything a page saved in your browser stays with the old address and starts fresh at the new one. Visits to port \(port) will keep forwarding to the new port."
        }
        public static func openDocuments(_ documents: [String]) -> String { documents.joined(separator: ", ") }
        public static let liveService = "Serving folders"
        public static let liveServiceSub = "Runs served and synced folders"
        public static let running = "Running"
        public static let starting = "Starting"
        public static let stopped = "Stopped"
        public static let off = "Not running"
        public static let storage = "Storage"
        public static let versions = "Versions of HTML files outside served folders"
        public static let versionsSize = "240 MB"
        public static let uploads = "Uploads"
        public static let uploadsSize = "1.2 GB"
        public static let showInFinder = Menu.showInFinder
        public static let troubleshooting = "Troubleshooting"
        public static let logs = "Logs"
        public static let showAppLog = "Show app log"
        public static let showSyncLog = "Show sync log"
        public static let stopOpening = "Stop opening .hyperclay files with Hyperclay Desktop"
        public static let remove = "Remove…"
        public static let wouldShowVersions = "Build 1: this would show the versions folder in Finder."
        public static let wouldShowUploads = "Build 1: this would show the uploads folder in Finder."
        public static let wouldShowAppLog = "Build 1: this would open the app log."
        public static let wouldShowSyncLog = "Build 1: this would open the sync log."
        public static let wouldRemoveFileType = "Build 1: this would ask before Hyperclay Desktop stops opening .hyperclay files."
    }
    public enum Offline {
        public static let title = "Works offline"
        public static let switchTitle = "Keep offline copies of assets"
        public static let help = "Saves local copies of online files in your cache folder so HTML files still work when you are offline."
        public static let modeDefault = "Default"
        public static let modeDefaultHelp = "Copies scripts, stylesheets, fonts, data, and images from pages you open. Also copies online files for trusted and served folders ahead of time, except images. Skips video and audio."
        public static let space = "Space limit"
        public static let spaceHelp = "When full, Hyperclay Desktop removes the copies used longest ago first. Copies unused for 180 days are also removed."
        public static let space500 = "500 MB"
        public static let space2 = "2 GB"
        public static let space10 = "10 GB"
        public static let modeFull = "Fully offline"
        public static let modeFullHelp = "Copies everything your HTML files load, including video, audio, and images ahead of time, with no space or age limit by default."
        public static let limitsSwitch = "Set limits"
        public static let limitsHelp = "Choose which media to copy or set a space limit in MB."
        public static let mediaImages = "Images"
        public static let mediaVideo = "Video"
        public static let mediaAudio = "Audio"
        public static let customSpace = "Space limit"
        public static let customSpaceHelp = "Leave empty for unlimited space. When full, the copies used longest ago go first."
        public static let customSpacePlaceholder = "Unlimited"
        public static let customSpaceUnit = "MB"
        public static let customSpaceAria = "Space limit in MB"
        public static let customSpaceRange = "Use 50 MB or more, or leave empty for no limit."
        public static let usageNone = "No offline copies yet"
        public static func usage(bytes: Int64, files: Int) -> String {
            let size = ByteCountFormatter.string(fromByteCount: bytes, countStyle: .file)
            if files == 0 { return usageNone }
            if files == 1 { return "\(size) in 1 file" }
            return "\(size) in \(files) files"
        }
        public static let clear = "Clear offline copies"
        public static let clearConfirmTitle = "Clear offline copies?"
        public static let clearConfirmBody = "This deletes every offline copy on this Mac, leaves your HTML files untouched, and keeps offline copies turned on."
        public static let clearConfirmButton = "Clear copies"
        public static let offConfirmTitle = "Turn off offline copies?"
        public static let offConfirmBody = "Turning this off deletes every offline copy on this Mac and leaves your saved HTML files untouched."
        public static let offConfirmButton = "Turn off"
        public static let privacyNote = "Copies stay on this Mac and are never synced or uploaded. They never include anything sent with a login, and your saved HTML files never change."
        public static let unavailable = "Hyperclay Desktop could not open its cache folder on this Mac, so offline copies are unavailable right now."
        public static let cancel = "Cancel"
    }
    // Carbon High, agent sessions and linked HTML files (matching hyperclay-workspace settings-copy.ts).
    public enum AgentSessions {
        public static let title = "Let HTML files send to agent sessions"
        public static let help = "Linked HTML files can message or send ⌘J edits to Claude Code and Antigravity sessions on this Mac."
        public static let linkedHeading = "Linked HTML files"
        public static let linkedHelp = "HTML files listed here are linked to a running or resumable agent session."
        public static let linkedEmpty = "No HTML files are linked yet."
        public static let unlink = "Unlink"
        public static let unlinkAll = "Unlink all"
        public static let unlinkAllTitle = "Unlink all HTML files?"
        public static let unlinkAllBody = "This removes every session link and leaves your HTML files untouched on disk."
        public static let unlinkAllConfirm = "Unlink all"
        public static let runningTurnStopNote = "Stopping leaves your terminal session running and only stops watching in Hyperclay Desktop."
        public static let cancel = "Cancel"
    }
    public enum Request {
        public static func title(_ document: String) -> String { "Let \(document) run a program?" }
        public static let dontAllow = "Don't allow"
        public static let allow = "Allow"
        public static let keepAskingToday = "Keep Asking Today"
        public static func installTitle(_ name: String) -> String { "Install \(name) as an app?" }
        public static func installLead(_ document: String) -> String { "It opens in its own window and saves to \(document). It goes in Hyperclay Desktop Apps, in the Applications folder in your home folder." }
        public static let installApp = "Install"
        public static let installMine = "I made this"
        public static let installCancel = "Cancel"
        public static func installServiceTitle(_ name: String) -> String { "Install \(name) as a background service?" }
        public static func installServiceBodyYours(_ name: String, serviceName: String) -> String {
            "\(name) provides \u{201c}\(serviceName)\u{201d} in the background when HTML files you allow call it. It adds no app icon or window, and double-clicking the HTML file still opens it as usual."
        }
        public static func installServiceReplaceNote(_ existing: String, serviceName: String) -> String {
            "Installing replaces \(existing), which currently provides \u{201c}\(serviceName)\u{201d}."
        }
        public static let installServiceOpsHeading = "Operations it provides"
        public static let installServiceButton = "Install Service"
        public static let installServiceCancel = "Cancel"
        public static func installServiceClaimTitle(_ name: String) -> String { "Trust \(name) as a background service?" }
        public static let installServiceClaimBody = "Downloaded HTML files can't run as background services unless you made this file or checked its code yourself. Review its code and type I UNDERSTAND to mark this HTML file as yours and install it."
        public static let installServiceDeny = "Don't Trust"
        public static let installServiceMine = "This File Is Mine"
        public static func serviceCallerTitle(caller: String, service: String) -> String { "Let \(caller) use \u{201c}\(service)\u{201d}?" }
        public static func serviceCallerBody(caller: String, service: String, summary: String) -> String {
            let trimmed = summary.hasSuffix(".") ? String(summary.dropLast()) : summary
            let lead = trimmed.isEmpty
                ? "\(caller) wants to use your \u{201c}\(service)\u{201d} background service."
                : "\(caller) wants to use your \u{201c}\(service)\u{201d} background service (\(trimmed))."
            return lead + " Hyperclay Desktop remembers your choice, and you can change it anytime in Settings \u{203a} Apps."
        }
        public static let serviceCallerFullAccessWarning = "This service has full access to run commands and change files on this Mac."
        public static let serviceCallerAllowFile = "Allow This HTML File"
        public static func serviceCallerAllowFolder(_ folder: String) -> String { "Allow for Folder \(folder)" }
        public static let serviceCallerDeny = "Don't Allow"
        public static let serviceCallerNever = "Never"
        public static func runCommandTitle(caller: String, program: String) -> String { "Let \(caller) run \(program)?" }
        public static func runCommandElsewhere(_ caller: String) -> String { "\(caller) wasn't made on this Mac." }
        public static func runCommandStarts(_ dir: String) -> String { "The program starts in \(dir)." }
        public static let runCommandBody = "This HTML file can run this exact command any time it is open and send any text to the program. Hyperclay Desktop does not limit what the program does."
        public static func runCommandWholeFolder(_ folder: String) -> String { "Your answer is for every HTML file in \(folder) and its subfolders, because you trust the whole folder." }
        public static let runCommandChange = "You can change this anytime in Settings \u{203a} Apps."
        public static let runCommandNever = "Never for This Command"
        public static let runCommandAny = "Allow any command instead\u{2026}"
        public static let installOwnerYours = "Yours"
        public static let installOwnerElsewhere = "From elsewhere"
        public static func installAddresses(_ addresses: [String]) -> String {
            "It can reach only these sites: \(addresses.joined(separator: ", "))"
        }
        public static let installNoAddresses = "It can't reach any websites."
        public static func aiReadRunning(_ engine: String) -> String { "\(engine) is reading this HTML file now. Anything it finds will show here, and you do not have to wait to choose." }
        public static let aiReadNoTool = "The AI read did not run because no AI tool (Claude Code, Codex or Antigravity CLI) was found on this Mac. Install one and sign in to use it."
        public static let aiReadTooLarge = "This HTML file is too large for the AI read, so it was not read."
        public static func aiReadFailed(_ engine: String) -> String { "The AI read by \(engine) did not finish (it may be signed out, offline or too slow), so there are no notes about this HTML file." }
        public static func aiReadFound(_ engine: String) -> String { "\(engine) found these items and Hyperclay Desktop checked them in the HTML file. Weigh this advice before you choose:" }
        public static func aiReadClean(_ engine: String) -> String { "\(engine) read this HTML file and found none of the problems it looks for. This does not mean the HTML file is safe." }
        /// The sentence for one confirmed problem of the AI read, or nil for a
        /// kind Hyperclay Desktop has no sentence for.
        public static func aiReadFinding(_ kind: String, host: String, line: Int) -> String? {
            switch kind {
            case "sendsData": return "This HTML file may send what you type or open to \(host), on line \(line)."
            case "loadsCode": return "This HTML file may load code from \(host) while it runs, so what it does can change after install, on line \(line)."
            case "tracks": return "This HTML file may tell \(host) when and how you use it, on line \(line)."
            case "runsCommands": return "This HTML file may take commands from \(host) and run them on this Mac, on line \(line)."
            default: return nil
            }
        }
        public static func codeChangeAddresses(_ addresses: [String]) -> String {
            "The new code also reaches: \(addresses.joined(separator: ", "))"
        }
        public static let installClipboardBackground = "Can read your clipboard in the background while open."
        public static func keepTitle(_ app: String, _ folder: String) -> String { "Let \(app) keep using \(folder)?" }
        public static func smallPowerTitle(_ power: String, app: String, target: String) -> String {
            switch power {
            case "ai": return "Let \(app) use Ask AI?"
            case "ai-hourly": return "\(app) has asked AI 60 times in the last hour. Let it keep asking today?"
            case "notifications": return "Let \(app) show notifications?"
            case "clipboard": return "Let \(app) copy to the clipboard?"
            case "clipboard-read": return "Let \(app) read the clipboard?"
            case "shortcuts": return "Let \(app) use the shortcut \(target)?"
            case "menu-bar": return "Let \(app) add an item to the menu bar?"
            case "always-on-top": return "Let \(app) stay on top of other windows?"
            default: return keepTitle(app, target)
            }
        }
        public static func smallPowerBody(_ power: String, app: String, target: String, keepRunning: Bool) -> String {
            switch power {
            case "ai": return "Ask AI runs your AI agent and uses your AI plan. You can turn this off in Settings › Apps."
            case "ai-hourly": return "Each Ask AI request runs your AI agent and uses your AI plan. Keep Asking Today removes the hourly limit for this HTML file app until midnight. Not Now makes the app wait until it is under 60 in an hour again. Never for This App keeps the 60 an hour limit for good and never asks about it again, while Ask AI stays on."
            case "notifications": return "\(app) can show alerts on this Mac while it runs. You can turn this off anytime in Settings › Apps."
            case "clipboard": return "\(app) can copy text to your clipboard, replacing what you copied last, without reading what is there now. You can remove this anytime in Settings › Apps."
            case "clipboard-read": return "\(app) can read text from your clipboard while it runs, including passwords or other private text you copied. You can remove this anytime in Settings › Apps."
            case "shortcuts": return "Pressing \(target) triggers \(app) even when another app is in front. You can remove this shortcut anytime in Settings › Apps."
            case "menu-bar":
                return keepRunning
                    ? "\(app) will show its own menu in the macOS menu bar and keep running after you close its window. You can quit it from that menu or turn this off in Settings › Apps."
                    : "\(app) will show its own menu in the macOS menu bar while its window is open. You can turn this off anytime in Settings › Apps."
            case "always-on-top": return "\(app)'s window will float above other windows even when you switch to another app. You can turn this off anytime in Settings › Apps."
            default: return keepBody(app, target)
            }
        }
        public static func keepFileTitle(_ app: String, _ file: String) -> String { "Let \(app) keep using \(file)?" }
        public static func keepBody(_ app: String, _ target: String) -> String { "Next time you open \(app), it can use \(target) again without asking. You can remove it anytime in Settings › Apps." }
        public static func loadsCodeFrom(_ hosts: [String]) -> String {
            guard let first = hosts.first else { return "" }
            return hosts.count == 1 ? "This app runs code from an outside site that would get the same access: \(first)." : "This app runs code from outside sites that would get the same access: \(hosts.joined(separator: ", "))."
        }
        public static let notNow = "Not Now"
        public static let neverForThisApp = "Never for This App"
        public static let neverForThisService = "Never for This Service"
        public static let neverForThisPage = "Never for This Page"
        public static func codeChangeTitle(_ app: String) -> String { "The code in \(app) changed since you last allowed it. Keep its access?" }
        public static func codeChangeCovers(_ held: [String]) -> String { held.isEmpty ? "" : "This answer covers: \(held.map(powerName).joined(separator: ", "))." }
        public static func codeChangeAdded(_ added: [String]) -> String { added.isEmpty ? "" : "It now also asks for: \(added.map(powerName).joined(separator: ", "))." }
        public static func codeChangeRemoved(_ removed: [String]) -> String { removed.isEmpty ? "" : "It no longer asks for: \(removed.map(powerName).joined(separator: ", "))." }
        public static func codeChangeCounts(scripts: Int, handlers: Int, other: Int) -> String {
            var parts: [String] = []
            if scripts > 0 { parts.append(scripts == 1 ? "1 script" : "\(scripts) scripts") }
            if handlers > 0 { parts.append(handlers == 1 ? "1 event handler" : "\(handlers) event handlers") }
            if other > 0 { parts.append(other == 1 ? "1 other code part" : "\(other) other code parts") }
            switch parts.count {
            case 0: return ""
            case 1: return "\(parts[0]) changed."
            case 2: return "\(parts[0]) and \(parts[1]) changed."
            default: return "\(parts[0]), \(parts[1]), and \(parts[2]) changed."
            }
        }
        public static let codeChangeValuesOnly = "Only values inside event handlers changed, which usually means the app keeps its data in its code. That is usually harmless, but check what changed if you're not sure."
        public static let showWhatChanged = "Show what changed"
        public static let diffCutNote = "Showing only the first 400 changed lines."
        public static let noBeforeNote = "Hyperclay Desktop has no saved copy of the version you last allowed, so only permission changes are shown."

        /// The full-access question: one click on the person's own file, the
        /// typed warning on anyone else's.
        public static func fullAccessQuestion(_ app: String, command: String = "", fileAction: String = "") -> String {
            let trying = !fileAction.isEmpty ? fileAction : (command.isEmpty ? "" : "It's trying to run: \(command)")
            return trying.isEmpty ? "Allow \(app) to run commands and change files on this Mac?" : "Allow \(app) to run commands and change files on this Mac? \(trying)"
        }
        public static func fullAccessFileAction(_ call: String, path: String) -> String {
            switch call {
            case "read": return "It's trying to read: \(path)"
            case "write": return "It's trying to write: \(path)"
            case "list": return "It's trying to list: \(path)"
            case "stat": return "It's trying to look at: \(path)"
            case "mkdir": return "It's trying to make a folder: \(path)"
            case "remove": return "It's trying to move to the Trash: \(path)"
            default: return "It's trying to use: \(path)"
            }
        }
        public static let allowFullAccess = "Allow Full Access"
        public static let followMineCheckbox = "Don't ask again while this file stays mine"
        public static let showCode = "Show Code"
        public static let noCodeNote = "Hyperclay Desktop couldn't show the code for this version of the HTML file."

        /// The typed warning for a file that was not made on this Mac.
        public static func fullAccessWarning(_ app: String) -> String {
            "\(app) wasn't made on this Mac. Full access lets it run any command and read, change or delete any file you can reach."
        }
        public static func fullAccessClaimedWarning(_ app: String) -> String {
            "Full access lets \(app) run any command and read, change or delete any file you can reach."
        }
        public static let fullAccessLimit = "A command can also make changes on your Mac that stay after the app stops, and can change Hyperclay Desktop's own settings."
        public static let typeToConfirm = "Type I UNDERSTAND to confirm"
        public static let keepLimited = "Keep Limited"
        public static let codeChangeNeedsPhrase = "This HTML file wasn't made on this Mac, so its updated code needs I UNDERSTAND again to keep full access."
        public static let followMineNote = "Covers every permission this app has now and any you allow later when this HTML file's code changes. Hyperclay Desktop asks again if the file stops being yours or you choose Ask Again on Code Changes in Settings."

        /// The refusal panel for outside scripts no hash covers.
        public static func unpinnedOtherLead(_ app: String) -> String {
            "\(app) can't have full access because this HTML file loads outside scripts without a fixed hash. Ask the author to pin each script with a hash or copy it into the file."
        }
        public static let ok = "OK"
        public static func unpinnedMineLead(_ app: String, canFix: Bool = true) -> String {
            canFix
                ? "\(app) can't have full access yet because this HTML file loads outside scripts without a fixed hash. Hyperclay Desktop can update your file now and keep the previous version in history."
                : "\(app) can't have full access yet because this HTML file loads outside scripts without a fixed hash. Update the scripts marked below in your file, then try again."
        }
        public static let notNowUnpinned = "Not Now"
        public static let pinTheseScripts = "Pin These Scripts"
        public static let copyIntoFile = "Copy Into File"
        public static func scriptFixStatus(action: String, why: String = "") -> String {
            switch (action, why) {
            case ("pin", _): return "Will be pinned with its hash"
            case ("copy", _): return "Will be copied into the file"
            case ("cannot", "http"): return "Can't fix here: address isn't https"
            case ("cannot", "deferred"): return "Can't fix here: loads with async, defer or module from a site that blocks hash checks"
            case ("cannot", "unreadable"): return "Can't fix here: couldn't download or read this script"
            case ("cannot", "too-large"): return "Can't fix here: larger than 5 MB"
            case ("cannot", "markup"): return "Can't fix here: not a plain script tag"
            case ("cannot", "too-many"): return "Can't fix here: more than 20 unpinned scripts"
            case ("cannot", "not-yours"): return "Can't fix here: not your file"
            default: return "Can't fix this script automatically"
            }
        }
        public static let unpinnedNoVersionWarning = "If this script changes later, it will stop loading until you pin it again."
        public static let windowTitle = "Hyperclay Desktop"
        public static func counter(_ position: Int, _ total: Int) -> String { "\(position) of \(total)" }
        public static let ended = "This request ended"
        public static func callsIt(_ program: String) -> String { "The HTML file calls it “\(program)”." }
        public static let foundHere = "Found in a folder where you keep programs."
        public static let runsAsYou = "A program runs as you. It can read, change or delete any file you can, and use the internet. Allow only a program you trust."
        public static let moreOptions = "More options"
        public static func only(_ document: String) -> String { "Only \(document)" }
        public static func allowFile(_ name: String) -> String { "Allow \(name)" }
        public static func runNamed(document: String, program: String) -> String { "Let \(document) run “\(program)”?" }
        public static func useAIEditing(document: String) -> String { "Let \(document) use AI editing?" }
        public static func aiEditTeamLead(_ folder: String) -> String { "This HTML file is in \(folder), a team folder where others can edit HTML files later." }
        public static let noFileLead = "Hyperclay Desktop didn't find this program on your Mac. The HTML file should come with instructions. If you're not sure, choose Don't allow: the HTML file still opens and saves."
        public static let chooseAFile = "Choose a file…"
        public static func fromTeam(_ folder: String) -> String { "From \(folder). Its editors can change this HTML file later." }
        public static let teamAsksEachTime = "Team HTML files always ask one at a time."
        public static let teamCodeChanged = "This page's code changed since you last allowed it."
        public static let allowForThisDocument = "Allow for this HTML file"
        public static func builtinTitle(document: String, program: String) -> String {
            "Let \(document) use \(program)?"
        }
        public static func builtinLead(program: String, folder: String) -> String {
            "\(program) will work only for this HTML file and only inside \(folder). After allowing, go back to the page and try again."
        }
        public static func aiToolsTitle(_ document: String, level: String = "") -> String {
            level == "change"
                ? "Which folder may your AI agent read and change for \(document)?"
                : "Which folder may your AI agent read for \(document)?"
        }
        public static let aiToolsLead = "Your AI agent reads the folder you choose, and nothing outside it, to answer this page. It cannot change files or run commands. The page sees its answer."
        /// The folder question's lead for the level the page asked: "change" lets the agent edit files.
        public static func aiToolsLead(level: String) -> String { level == "change" ? aiToolsChangeLead : aiToolsLead }
        public static let aiToolsChangeLead = "Your AI agent can read, edit and create files in the folder you choose, and nothing outside it, to do what this page asks. It cannot run commands. Choose a folder whose changes you can undo, such as one kept in git."
        public static func programFolderTitle(program: String, document: String, level: String = "") -> String {
            level == "change"
                ? "Which folder may the program \(program) in \(document) read and change?"
                : "Which folder may the program \(program) in \(document) read?"
        }
        public static let programFolderLead = "The program can read files and git history in the folder you choose, and nothing outside it. It cannot reach the internet or start other programs. The page sees what it returns."
        public static let programFolderChangeLead = "The program can read, edit and create files only in the folder you choose. It cannot reach the internet or start other programs. Choose a folder whose changes you can undo, such as one kept in git."
        /// The folder question's lead for a page's own program at the level it was given: "change" lets it edit files.
        public static func programFolderLead(level: String) -> String { level == "change" ? programFolderChangeLead : programFolderLead }
        public static let chooseAFolder = "Choose a folder…"
        public static func unknownTitle(_ document: String) -> String { "Allow \(document)?" }
        public static let unknownLead = "If you allow it, this page can:"
        public static let unknownCanFolder = "Read and change every file in"
        public static let unknownCanInternet = "Send what it reads to any website"
        public static let unknownHolds = "Hyperclay Desktop remembers your choice until this file's code changes."
        public static func unknownProgram(_ name: String) -> String { "If you allow this page, the question about running “\(name)” comes next." }
        public static let unknownDownloaded = "This file was downloaded from the internet."
        public static let unknownUnrecorded = "Hyperclay Desktop has no record of where this file came from."
        public static let unknownBrokenSignature = "This file's signature does not match its code."
        public static let trustLikeMine = "Trust it like a file I made"
        public static let thisFileIsMine = "This File Is Mine"
        public static func claimTitle(_ document: String) -> String { "Treat \(document) as an HTML file you made?" }
        public static let claimLead = "Hyperclay Desktop stops warning about this HTML file, and AI editing works without that warning. An HTML file app installed from it asks fewer questions, such as showing notifications without asking and offering the checkbox to skip prompts after code changes. Only this file counts as yours, not other copies of it."
        public static let claimLimit = "Do not choose this if you did not write this HTML file and do not trust where it came from. You can undo it later by running hyperclay untrust on the file in Terminal."
        public static let useThisFile = "Use this file?"
        public static let riskyNote = "Programs that just arrived are the most common way to be tricked."
        public static let chooseAnother = "Choose another"
        public static let allowAnyway = "Allow anyway"
        public static func readFolder(_ document: String) -> String { "Let \(document) read a folder?" }
        public static func readNote(_ folder: String) -> String { "Allow once lasts as long as this HTML file can save. Trust lets every HTML file in \(folder) save and link." }
        public static let allowOnce = "Allow once"
        public static let trustThisFolder = "Trust this folder"
        public static func trustOwnFolder(_ document: String) -> String { "Trust the folder \(document) is in?" }
        public static let ownFolderNote = "HTML files there will save, link to each other and keep one address."
        public static func trustNamed(_ folder: String) -> String { "Trust \(folder)" }
        public static func folderLine(path: String, detail: String) -> String {
            guard let sentence = detailText(detail) else { return path }
            return "\(path) \u{00b7} \(sentence)"
        }
        public static let mainFolders = ["~", "~/Desktop", "~/Documents", "~/Downloads"]
        /// The sentence for one of the host's detail codes, or the prose sample
        /// data sends instead. nil when there is nothing to say.
        public static func detailText(_ detail: String) -> String? {
            if detail.isEmpty { return nil }
            switch detail {
            case "in-downloads":
                return "It's in Downloads, where files from the internet land."
            case "in-temp":
                return "It's in the temporary folder, where installers leave files."
            case "just-arrived":
                return "It changed a moment ago."
            case "downloaded":
                return "It came from the internet."
            case "not-executable":
                return "It isn't marked as runnable."
            case "script-interpreter":
                return "It's a script another program runs for you."
            case "scope-unknown":
                return "Hyperclay Desktop can't tell which folder this program may touch."
            case "main-folder":
                return "This is one of your main folders."
            default:
                return detail
            }
        }
    }
    public enum Sheets {
        public static let cancel = "Cancel"
        public static let choose = "Choose…"
        public static func taken(_ name: String) -> String { "“\(name)” is already taken. Try another name." }
    }
    public enum ServeSheet {
        public static let title = "Trust and serve a folder"
        public static let leadStart = "It gets a local address on this Mac, and regular "
        public static let leadMono = ".html"
        public static let leadEnd = " files save without asking too. The dashboard can create, rename and move files."
        public static let folder = "Folder"
        public static let name = "Name"
        public static let addressPrefix = "Address: "
        public static let serve = "Serve"
        public static let localStillServing = "Hyperclay Local is still serving this folder. Use Add Hyperclay Local folders first."
        public static func insideServed(_ parent: String) -> String { "This is inside \(parent), which is already served." }
        public static func alreadyServed(_ name: String) -> String { "\(name) is already served." }
    }
    public enum AddFolderSheet {
        public static func title(_ name: String) -> String { "Add \(name)?" }
        public static let add = "Add Folder"
    }
    public enum TrustSheet {
        public static let endings = ".hyperclay or .htmlclay"
        public static func mainTitle(_ name: String) -> String { "Trust all of \(name)?" }
        public static func mainStart(_ name: String) -> String { "\(name) is one of your main personal folders. Every " }
        public static let mainEnd = " file in it could change every other one. Most people want a single project folder instead."
        public static let chooseAnother = "Choose another folder…"
        public static func title(_ name: String) -> String { "Trust \(name)?" }
        public static let every = "Every "
        public static let fileIn = " file in "
        public static let willSave = " will save as you edit, link to the others, and share one address. HTML files in "
        public static let canChange = " can also change each other."
        public static func inside(_ name: String, count: Int) -> String {
            count == 1 ? "\(name) already has 1 trusted folder inside. It keeps its own address." : "\(name) already has \(count) trusted folders inside. They keep their own address."
        }
        public static func insideTrusted(_ name: String, around: String) -> String { "\(name) is inside \(around). Its HTML files get a new address, and nothing they stored in your browser moves with them." }
        public static let trustNewAddress = "Trust with new address"
    }
    public enum Levels {
        public static let trusted = "Trusted"
        public static let served = "Served"
        public static let synced = "Synced"
        public static let warning = "Warning"
        public static let error = "Error"
    }
    public enum Preview {
        public static let dashboardMissing = "Build 1: the dashboard page is missing from this build."
        public static let menuTitle = "Preview"
        public static let pretend = "Pretend I am"
        public static let wouldOpenFile = "Build 1: this would ask you to choose a .hyperclay file."
        public static let wouldInstallApp = "Build 1: this would ask you to choose an HTML file to install."
        public static let showRequest = "Show a request"
        public static func requestKind(_ kind: ProgramRequest.Kind) -> String {
            switch kind {
            case .found: return "A program was found"
            case .noFile: return "No file found"
            case .teamDocument: return "A team HTML file"
            case .riskyFile: return "A risky file"
            case .folderRead: return "Reading outside the folder"
            case .folderReadAgain: return "A page asks to trust its own folder"
            case .builtinProgram: return "A page asks to use a built-in program"
            case .unknownDocument: return "An HTML file nobody vouches for"
            case .claimDocument: return "Confirm an HTML file is yours"
            case .aiTools: return "A page asks your AI agent to read a folder"
            case .installApp: return "A page asks to install as an app"
            case .appPower: return "An app asks for permission"
            case .appCodeChange: return "An app\u{2019}s code changed"
            case .appFullAccess: return "An app asks for full access"
            case .appUnpinned: return "An app\u{2019}s file loads unpinned scripts"
            case .serviceCaller: return "A page asks to use a background service"
            case .runCommand: return "An HTML file asks to run a command"
            }
        }
        public static func wouldOpen(_ name: String) -> String { "Build 1: this would open \(name) in your browser." }
        public static func wouldShowInFinder(_ name: String) -> String { "Build 1: this would show \(name) in Finder." }
        public static func wouldDownload(_ name: String) -> String { "Build 1: this would download \(name) as one HTML file." }
        public static func wouldExport(_ name: String) -> String { "Build 1: this would export \(name) as a zip file." }
        public static func wouldRecover(_ name: String) -> String { "Build 1: this would ask where to save a recovered copy of \(name)." }
        public static func persona(_ persona: Persona) -> String {
            switch persona {
            case .newPerson: return "A new person"
            case .fiveDocuments: return "Five HTML files, one file gone"
            case .trustedFolder: return "A trusted folder and a waiting program"
            case .servedFolder: return "A served folder, not synced"
            case .syncedWithTeams: return "Synced, with teams and two conflicts"
            case .localUser: return "A Hyperclay Local user, first launch"
            }
        }
        public enum Gallery {
            public static let title = "Components"
            public static let path = "~/Clay/Example"
            public static let note = "Build 1: every Kiln control on one page."
            public static let cards = "Cards"
            public static let plainRowTitle = "A plain row"
            public static let plainRowSubtitle = "The subtitle sits under the title, and pills sit between them."
            public static let warnCardTitle = "This folder is not synced"
            public static let warnCardSubtitle = "Changes stay on this Mac until sync finishes."
            public static let errCardTitle = "Five HTML files are waiting"
            public static let errCardSubtitle = "Open the dashboard to see what needs you."
            public static let buttons = "Buttons"
            public static let plainButton = "Plain"
            public static let largeButton = "Large"
            public static let primaryButton = "Primary"
            public static let dangerButton = "Delete folder"
            public static let openDashboard = "Open dashboard"
        public static let appsTitle = "Installed apps"
            public static let withSymbol = "Add folder"
            public static let pills = "Pills"
            public static let squircles = "Squircles"
            public static let statusDots = "Status dots"
            public static let segmented = "Segmented"
            public static let segmentAll = "All"
            public static let segmentNeedsYou = "Needs you"
            public static let segmentSynced = "Synced"
            public static let input = "Search HTML files"
            public static let inputValue = "todo.htmlclay"
            public static let nesting = "Nested frames"
            public static let outerFrame = "Notes"
            public static let midFrame = "Journal"
            public static let innerFrame = "Today"
            public static let links = "Links"
            public static let link = "Open the dashboard"
            public static let dangerLink = "Remove this folder"
            public static let rowTitle = "Journal folder"
            public static let rowSubtitle = "Inside Notes"
            public static let switchTitle = "Serve this folder"
            public static let switchSubtitle = "Reachable at notes.htmlclay.localhost:1212"
            public static let badgeTitle = "Waiting requests"
            public static let back = "Back button"
        }
    }
    public enum Connect {
        public static let title = "Connect Hyperclay"
        public static let introLead = "Hyperclay is a platform that lets you sync your local HTML files to the web, so you can open and collaborate on them from anywhere. "
        public static let signUpLink = "Sign up ↗"
        public static let signUpURL = "https://hyperclay.com"
        public static let wouldOpenSignUp = "Build 1: this would open Hyperclay to sign up."
        // copy: the Connect sheet's first field, the server to connect to, filled in with hyperclay.com, max 12 chars
        public static let server = "Server"
        public static let username = "Username"
        public static let syncKey = "Sync key"
        public static let keyPlaceholder = "hcsk_…"
        public static let paste = "Paste"
        public static let refused = "That sync key wasn't accepted. Get a new one on Hyperclay."
        public static let getKey = "Get a sync key ↗"
        public static let nothingSent = "Nothing is sent to Hyperclay until you press Connect."
        public static let connect = "Connect"
        public static let wouldOpenKeys = "Build 1: this would open the sync key page on Hyperclay."
        public static let keyPageURL = "https://hyperclay.com/dashboard"
        public static let connecting = "Connecting…"
    }
    public enum AccountFolder {
        public static func title(_ username: String) -> String { "Where should @\(username) live on this Mac?" }
        public static let newFolder = "A new folder "
        public static let existing = "A folder I already have…"
        public static func willDownload(documents: Int, size: String) -> String { "\(documents) HTML files, \(size) will download." }
        public static let willStart = "It will be trusted, served at "
        public static let willEnd = ", and kept in step with Hyperclay."
        public static let back = "Back"
        public static let setUpAndSync = "Set up and sync"
        public static let wouldChooseExisting = "Build 1: this would ask you to choose a folder you already have."
        // copy: account set-up sheet, what a first sync into a folder already there will do; differing files wait in Needs you (review 2), max 100 chars
        public static func willSync(_ counts: SyncCounts) -> String {
            if counts.toUpload == 1 { return "1 file to upload, \(counts.toDownload) to download, \(counts.differ) different. You choose in Needs you. Nothing is deleted." }
            return "\(counts.toUpload) files to upload, \(counts.toDownload) to download, \(counts.differ) different. You choose in Needs you. Nothing is deleted."
        }
        // copy: account set-up sheet, the button after the counts show, max 20 chars
        public static let syncThese = "Sync these files"
        // copy: set-up sheets, while the folder is being set up, max 20 chars
        public static let settingUp = "Setting up…"
    }
    public enum TeamSetup {
        // copy: under the folder path on the team set-up sheet, before any refusal: a team's first sync needs an empty folder, max 60 chars
        public static let emptyFolder = "Choose an empty folder or make a new one."
        // copy: the team set-up sheet's button while the first download runs: it hides the sheet, the download goes on (review 2), max 12 chars
        public static let close = "Close"
        // copy: a note after a set-up whose first download could not finish; the folder and its files stay, and Set up works again, max 100 chars
        public static let firstDownloadFailed = "The first download didn't finish, so nothing is syncing yet. Try Set up again."
        // copy: the same note when the Mac lacks room for the team's files, max 100 chars
        public static let firstDownloadDiskFull = "There isn't enough free space on this Mac. Free up space, then try Set up again."
        // copy: the same note when hyperclay.com could not be reached, max 100 chars
        public static let firstDownloadOffline = "Hyperclay Desktop couldn't reach Hyperclay. Check your connection, then try Set up again."
        public static func firstDownloadFailed(_ reason: String?) -> String {
            switch reason {
            case "disk-full": return firstDownloadDiskFull
            case "offline": return firstDownloadOffline
            default: return firstDownloadFailed
            }
        }
        public static func title(_ name: String) -> String { "Set up \(name)" }
        public static let opensAt = "Opens at "
        public static let trustCheck = "Trust the HTML files in this folder. They can change each other."
        public static func downloading(files: Int, total: Int, size: String, totalSize: String) -> String { "Downloading \(files) of \(total) files · \(size) of \(totalSize) MB" }
        public static func downloading(_ download: FirstDownload) -> String {
            downloading(files: download.done, total: download.total, size: megabytes(download.bytesDone), totalSize: megabytes(download.bytesTotal))
        }
        static func megabytes(_ bytes: Int64) -> String { String(format: "%.1f", Double(bytes) / 1_000_000) }
        public static let setUp = "Set up"
        public static let notEmpty = "This folder isn't empty. Choose an empty one."
        public static func inside(_ name: String) -> String { "It's inside \(name)." }
    }
    public enum AddProgram {
        public static let title = "Add a program"
        public static let lead = "No HTML file may run it until you allow one. The first HTML file that asks still gets a request."
        public static let file = "File"
        public static let nameHint = "The name HTML files ask for. Lowercase letters, numbers and hyphens."
        public static let add = "Add"
        public static let relinkTitle = "Find the program file"
        public static let relinkLead = "Hyperclay Desktop will run the file you choose instead. Nothing else about the program changes."
        public static let useFile = "Use this file"
        public static let beforeYouAdd = "Before you add it"
        public static let beforeYouUse = "Before you use it"
    }
    public enum Move {
        public static let title = "Add your Hyperclay Local folders"
        public static func mapping(port: Int, address: String) -> String { "localhost:\(port) → \(address)" }
        public static let beforeYouMove = "Before you add them"
        public static let localRunning = "Hyperclay Local is still running."
        public static let quitLocal = "Quit Hyperclay Local"
        public static func unsaved(_ document: String) -> String { "\(document) has unsaved changes in Hyperclay Local." }
        public static let showIt = "Show it"
        public static let comesAlong = "Comes along"
        public static func comesAlongText(conflicts: Int) -> String { "Versions and \(conflicts) open conflicts come along, still waiting for you. Old bookmarks redirect. Anything a page kept only in browser storage stays at the old address." }
        public static let notNow = "Not now"
        public static let moveFolders = "Add folders"
        // copy: move sheet, what comes along, when the number of conflicts is not known, max 200 chars
        public static let comesAlongLive = "Versions and open conflicts come along. Old bookmarks redirect. Anything a page kept only in browser storage stays at the old address."
        // copy: move sheet, under a folder that stayed with Hyperclay Local after a move, max 90 chars each
        public static func stayed(_ code: String) -> String {
            switch code {
            case "": return ""
            case "not-connected": return "Stayed: your sync key doesn't reach this account. Connect it in Sync, then try again."
            case "local-first-download-unfinished": return "Stayed: Hyperclay Local hasn't finished its first download. Open it and let it finish."
            case "folder-missing": return "Stayed: this folder can't be found where it was. Put it back, then try again."
            case "folder-in-use": return "Stayed: another app is using this folder. Close that app, then try again."
            case "account-already-synced": return "Stayed: this account already syncs to another folder here. Disconnect that one first."
            case "local-running": return "Stayed: Hyperclay Local opened during the move. Quit it, then try again."
            // copy: the four reasons below, from the milestone 5 review (copy pass 5)
            case "folder-trusted-here": return "Hyperclay Desktop already has this folder. Remove it from Folders in Settings and try again."
            case "nested-trusted": return "A folder in Folders is inside or contains this one. Remove that folder and try again."
            case "overlaps-served": return "Hyperclay Desktop serves a folder in or containing this one. Stop serving that one and try again."
            case "account-gone": return "This folder synced with a team your sync key cannot reach. It stays in Hyperclay Local."
            default: return "Stayed with Hyperclay Local. Try adding it again, or check the app log in Settings."
            }
        }
        public static let wouldQuitLocal = "Build 1: this would quit Hyperclay Local after it saves."
        public static func wouldShowUnsaved(_ document: String) -> String { "Build 1: this would show \(document) in Hyperclay Local." }
        public static let movedTitle = "Folders added to Hyperclay Desktop"
        public static let switchesTitle = "Serve and sync switches"
        public static let switchesWhere = "Settings › Folders"
        public static let noticesTitle = "Notices"
        public static let noticesWhere = "Needs you, in the dashboard"
        public static let activityTitle = "Activity"
        public static let activityWhere = "Each folder's history"
        public static let workspaceTitle = "The workspace window"
        public static let workspaceWhere = "Your browser"
        public static func conflictsWaiting(_ count: Int) -> String { count == 1 ? "1 conflict is waiting in Needs you." : "\(count) conflicts are waiting in Needs you." }
    }
    public enum Quit {
        public static let finishingTitle = "Finishing up…"
        public static func uploading(_ files: Int) -> String { "Uploading \(files) files to Hyperclay. Your files are already saved on this Mac." }
        public static let quitNow = "Quit now"
        public static func cantSaveTitle(_ document: String) -> String { "\(document) can't save" }
        public static let cantSaveMessage = "The file is no longer writable. Quitting now loses the last change."
        public static let showDocument = "Show HTML file"
        public static let retry = "Retry"
        public static let quitAnyway = "Quit anyway"
        public static let unsavedTitle = "You have unsaved edits"
        public static func unsavedBody(_ lines: [String]) -> String {
            "Edits in these HTML files aren't saved yet:\n\n\(lines.joined(separator: "\n"))\n\nSave any open page in its browser tab (Ctrl+S or Cmd+S), then check again. Quitting anyway loses unsaved edits."
        }
        public static let cancel = "Cancel"
        public static let noAnswer = "Pages edited live that Hyperclay Desktop could not check"
        public static let checkAndQuit = "Check and quit"
        public static let discardAndQuit = "Discard and quit"
        public static let keepOpen = "Keep open"
        public static func portTitle(_ port: String, process: String) -> String { "Port \(port) is in use by “\(process)”" }
        public static func portTakenTitle(_ port: Int) -> String { "Port \(port) is in use" }
        public static let portTakenMessage = "Another app is using the port Hyperclay Desktop needs. Quit that app, then open Hyperclay Desktop again."
        public static let portMessage = "Hyperclay Desktop can use another port, but every page's saved browser data starts over at the new address."
        public static func quitProcess(_ process: String) -> String { "Quit \(process) and retry" }
        public static func usePort(_ port: Int) -> String { "Use port \(port)" }
        public static let wouldQuit = "Build 1: Hyperclay Desktop would quit now. The preview stays open."
        public static func wouldRetrySave(_ document: String) -> String { "Build 1: this would try saving \(document) again." }
        public static func wouldQuitProcess(_ process: String) -> String { "Build 1: this would quit \(process) and start Hyperclay Desktop on port 1212." }
        public static func wouldUsePort(_ port: Int) -> String { "Build 1: this would move every address to port \(port). Saved browser data starts over." }
    }
    public enum Open {
        public static func cantOpenTitle(_ name: String) -> String { "Can't open \"\(name)\"" }
        public static let cantOpenFallback = "Something went wrong. Try opening it again."
        public static func cantInstallTitle(_ name: String) -> String { "Can't install \"\(name)\"" }
        public static let cantInstallFallback = "Something went wrong. Try installing it again."
        public static let ok = "OK"
    }
    public enum Notify {
        public static func title(_ note: SampleNotification) -> String {
            switch note {
            case .conflict: return "Design Team: index.html changed in both places"
            case .keyStopped: return "Your sync key no longer works"
            case .addedToTeam: return "You were added to Marketing"
            case .wentBack: return "Hyperclay Desktop went back to 2.0"
            case .cantOpen: return "Can't open trip-plan.htmlclay"
            }
        }
        public static func body(_ note: SampleNotification) -> String {
            switch note {
            case .conflict: return "Sync held this file. Choose what to keep in Needs you."
            case .keyStopped: return "Syncing stopped. Your files are safe. Replace your sync key."
            case .addedToTeam: return "Set it up on this Mac in Settings › Folders."
            case .wentBack: return "2.1 didn't start correctly."
            case .cantOpen: return "Hyperclay Desktop only opens files in your home folder."
            }
        }
        public static let fallbackNote = "Shown here because notifications are off for Hyperclay Desktop Preview."
        // copy: live notifications, one title and body per kind; folder is the synced folder's name, max 70 chars
        public static func title(_ notice: HostNotice, folder: String?) -> String {
            switch notice.kind {
            case .conflict: return folder.map { "\($0): \(notice.name) changed in both places" } ?? "\(notice.name) changed in both places"
            case .keyStopped: return "Your sync key no longer works"
            case .addedToTeam: return "You were added to \(notice.name)"
            case .scriptsNotFixed: return "Couldn't update the scripts in \(notice.name)"
            case .newAppFailed: return "Couldn\u{2019}t create app: \u{201C}\(notice.name)\u{201D}"
            case .appFirstCommandAfterEdit:
                let name = RequestControls.cleanText(notice.name)
                let command = RequestControls.cleanText(notice.detail)
                return "\(name.isEmpty ? Apps.unnamedApp : name) started \(command.isEmpty ? "a program" : command)"
            }
        }
        public static func body(_ notice: HostNotice) -> String {
            switch notice.kind {
            case .conflict: return "Sync held this file. Choose what to keep in Needs you."
            case .keyStopped: return "Syncing stopped. Your files are safe. Replace your sync key."
            case .addedToTeam: return "Set it up on this Mac in Settings › Folders."
            case .scriptsNotFixed: return "Its HTML file changed or couldn't be saved, so the file was left untouched. Try again in the app."
            case .newAppFailed: return "Your AI engine stopped or didn\u{2019}t return a usable HTML file, so Hyperclay Desktop saved nothing. Try again from the menu bar, or check AI Editing settings."
            case .appFirstCommandAfterEdit: return "First time after an outside edit to its HTML file. Open Settings › Apps to stop it if you didn't expect this."
            }
        }
        // copy: live notification card button, max 16 chars
        public static func open(_ notice: HostNotice) -> String {
            switch notice.kind {
            case .conflict: return "Review"
            case .keyStopped: return "Replace key"
            case .addedToTeam: return "Set up"
            case .scriptsNotFixed: return "App settings"
            case .newAppFailed: return "Open AI Settings"
            case .appFirstCommandAfterEdit: return "App settings"
            }
        }
        // copy: live notification card, why it shows in the corner instead of Notification Center, max 80 chars
        public static let fallbackNoteLive = "Shown here because notifications are off for Hyperclay Desktop."
    }
}

extension Strings.Preview {
    public static let quitWhileUploading = "Quit while uploading"
    public static let saveCantFinish = "Quit when a save can't finish"
    public static let portTaken = "Port 1212 taken at launch"
    public static let sendNotification = "Send a notification"
}

extension Strings {
    public enum Power {
        public static let files = "picked folders and files"
        public static let filesKeep = "keeping folders and files"
        public static let ai = "Ask AI"
        public static let notifications = "notifications"
        public static let clipboard = "the clipboard"
        public static let clipboardRead = "reading the clipboard"
        public static let shortcuts = "global keyboard shortcuts"
        public static let menuBar = "menu bar and background"
        public static let alwaysOnTop = "staying on top of other windows"
        public static let fullAccess = "full access to commands and files"
        public static let command = "the exact commands you allowed"
        public static let aiHourly = "asking AI more than 60 times an hour"
        public static func name(_ power: String) -> String {
            if power.hasPrefix("service:") { return "\u{201c}\(power.dropFirst("service:".count))\u{201d}" }
            switch power {
            case "files": return files
            case "files-keep": return filesKeep
            case "ai": return ai
            case "notifications": return notifications
            case "clipboard": return clipboard
            case "clipboard-read": return clipboardRead
            case "shortcuts": return shortcuts
            case "menu-bar": return menuBar
            case "always-on-top": return alwaysOnTop
            case "full-access": return fullAccess
            case "command": return command
            case "ai-hourly": return aiHourly
            default: return power
            }
        }
    }
    public static func powerName(_ power: String) -> String { Power.name(power) }
}

extension Strings {
    /// Writes a sentence for the server it is about: "Hyperclay" and "hyperclay.com"
    /// become its address, and the app's own names stay. An empty server is
    /// hyperclay.com, whose sentences are written out. The host (appcore.OnServer) and
    /// the dashboard (onServer in strings.ts) apply the same rule.
    public static func onServer(_ text: String, _ server: String) -> String {
        guard !server.isEmpty else { return text }
        return text.replacingOccurrences(of: "hyperclay\\.com|Hyperclay(?! (Desktop|Local))",
                                         with: NSRegularExpression.escapedTemplate(for: server), options: .regularExpression)
    }
}

extension Strings.Panel {
    public static let keyRefused = "Your sync key no longer works. Syncing stopped."
    public static func offline(_ changes: Int) -> String { "Can't reach Hyperclay. \(changes) changes will sync when you're back online." }
    public static func updateReady(_ version: String) -> String { "Hyperclay Desktop \(version) is ready" }
    public static let restart = "Restart"
    public static let finishing = "Finishing saves and sync…"
    public static let restartsSoon = "Hyperclay Desktop restarts in a moment"
    public static let hostStopped = "Hyperclay Desktop stopped working."
    public static let hostStoppedSub = "Your files are safe. Open HTML files can't save until it restarts."
    public static let notReady = "Hyperclay Desktop is still starting. Try again in a moment."
}
extension Strings.FolderPage {
    public static let pausedAll = "Syncing is paused for all folders"
    public static func offline(_ changes: Int) -> String { "Offline, \(changes) changes waiting" }
    public static func viewerSub(_ team: String) -> String { "You're now a viewer on \(team). Syncing stopped. Your files are still here." }
    public static let askOwner = "Ask a team owner to make you an editor."
    public static let open = "Open ↗"
    public static func missingTitle(_ path: String) -> String { "\(path) isn't there any more" }
    public static let missingSub = "Syncing stopped. Nothing was deleted on Hyperclay."
    public static let setUpAgain = "Set up again…"
    public static func wasTeam(_ team: String) -> String { "Was \(team)" }
    public static let wasTeamSub = "Served on this Mac only. AI editing still asks about one HTML file at a time, as for team folders."
    public static let reconnect = "Reconnect…"
    public static func wouldSetUpAgain(_ name: String) -> String { "Build 1: this would set up \(name) again in a new folder." }
}
extension Strings { public enum History {
    public static func title(_ folder: String) -> String { "Folder history · \(folder)" }
    public static let showSyncLog = "Show sync log"
    public static let today = "Today"
    // copy: folder history rows, one per kind, the file's path after it, max 60 chars
    public static func entry(_ kind: HistoryEntry.Kind, _ path: String) -> String {
        switch kind {
        case .uploaded: return "Uploaded \(path)"
        case .downloaded: return "Downloaded \(path)"
        case .renamed: return "Renamed \(path)"
        case .removed: return "Removed \(path)"
        case .conflict: return "Conflict in \(path)"
        case .settled: return "Settled a conflict in \(path)"
        }
    }
    // copy: folder history, when sync has done nothing in this folder yet, max 60 chars
    public static let empty = "Nothing has synced in this folder yet."
} }
extension Strings.Preview {
    public static let alsoPretend = "Also pretend"
    public static func overlay(_ overlay: PreviewOverlay) -> String {
        switch overlay {
        case .keyRefused: return "Sync key stopped working"
        case .offline: return "Offline"
        case .updateReady: return "Update ready"
        case .hostStopped: return "The host stopped"
        case .teamViewer: return "Design Team: you became a viewer"
        case .teamFolderMissing: return "Design Team: folder missing on disk"
        }
    }
}
extension Strings { public enum SafariWindow {
    public static let copyAddress = "Copy Address"
    public static let unsavedTitle = "Your last changes aren't saved"
    public static let closeLead = "Hyperclay Desktop couldn't save them. Close anyway and lose them?"
    public static let closeAnyway = "Close Anyway"
    public static let keepOpen = "Keep Open"
    public static let reloadLead = "Hyperclay Desktop couldn't save them. Reload anyway and lose them?"
    public static let reloadAnyway = "Reload Anyway"
    public static let quitLead = "Hyperclay Desktop couldn't save them. Quit anyway and lose them?"
    public static let quitAnyway = "Quit Anyway"
    public static let leaveLead = "Hyperclay Desktop couldn't save them. Leave this page anyway and lose them?"
    public static let leaveAnyway = "Leave Page"
    public static func downloadFailed(_ name: String) -> String { "\(name) couldn't be downloaded." }
    public static func crashedTitle(_ title: String) -> String { "\(title) stopped working" }
    public static let crashedLead = "The page stopped twice in a minute. Reload it, or close the window."
    public static let reload = "Reload"
    public static let close = "Close"
    public static let print = "Print…"
    public static let findMenu = "Find"
    public static let findShow = "Find…"
    public static let findNext = "Find Next"
    public static let findPrevious = "Find Previous"
    public static let findUseSelection = "Use Selection for Find"
    public static let findPlaceholder = "Find"
    public static let findDone = "Done"
    public static let findNone = "No matches"
    public static let actualSize = "Actual Size"
    public static let zoomIn = "Zoom In"
    public static let zoomOut = "Zoom Out"
    public static let back = "Back"
    public static let forward = "Forward"
} }
