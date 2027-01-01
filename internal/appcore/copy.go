package appcore

import (
	"fmt"
	"runtime"
	"strings"
)

// Text people read. Every value is working text until the copywriter replaces it;
// each copy: note says where it shows and how long it may be.

// TextAgentRemoteMessage is the message Hyperclay Desktop relays into an agent session
// for a Send that came through hyperclay.com: %[1]s is the HTML file's path,
// %[2]s the stored command that reads the answers.
const TextAgentRemoteMessage = "Send to Agent was pressed on %[1]s at hyperclay.com. Read the answers with: %[2]s\n(Delivered by Hyperclay Desktop through Hyperclay sync. hyperclay.com confirmed a passkey on your account, and Hyperclay Desktop checked that this HTML file is yours, is linked to this session, sits in a folder switched on for Send from hyperclay.com, and matches the sent version.)" // copy: agent session message for a Send from hyperclay.com, at most 70 words around the path and the command; must name hyperclay.com and never claim someone was at this computer

// TextRefuseRestartStopsWorkApps is the port-change refusal where apps replaced
// programs: what a restart cuts is the apps' work.
const TextRefuseRestartStopsWorkApps = "Changing the port restarts Hyperclay Desktop and stops any running AI edit, Ask AI request, command or sync. Wait a moment or choose Restart anyway." // copy: Carbon, milestone 6, copy-carbon-2.md line 2

// The question an update restart asks on Windows and Linux when sync has not
// finished after the wait.
const (
	TextUpdateSyncBusyTitle   = "Sync is still sending your changes"
	TextUpdateSyncBusyBody    = "Hyperclay Desktop waited for sync to finish before updating to Hyperclay Desktop %s, and it is still working.\n\nRestarting now could bring back a file you just deleted or lose a change that is still uploading."
	TextUpdateSyncBusyRestart = "Restart anyway"
)

const (
	TextQuitUnsavedTitle   = "You have unsaved edits"                                                                                                                                               // copy: quit dialog title, max 40 chars
	TextQuitUnsavedBody    = "Edits in these HTML files aren't saved yet:\n\n%s\n\nSave any open page in its browser tab (Ctrl+S or Cmd+S), then check again. Quitting anyway loses unsaved edits." // copy: quit dialog body, %s is the documents one per line, max 200 chars without the list
	TextQuitRetry          = "Check and quit"                                                                                                                                                       // copy: quit dialog button that tries to save again, max 16 chars
	TextQuitAnyway         = "Discard and quit"                                                                                                                                                     // copy: quit dialog button that quits and loses the edits, max 16 chars
	TextQuitCancel         = "Keep open"                                                                                                                                                            // copy: quit dialog button that keeps the app open, max 16 chars
	TextQuitNotQuitting    = "Hyperclay Desktop is still open because edits aren't saved yet: %s. Save any open browser tabs (Ctrl+S), then try quitting again."
	TextQuitNoAnswer       = "Pages edited live that Hyperclay Desktop could not check"           // copy: quit dialog list line when the service could not be asked, max 60 chars
	TextServeAFolder       = "Add a folder…"                                                      // copy: tray row that opens the folder picker, max 24 chars
	TextServedFolders      = "Served folders"                                                     // copy: tray submenu title, max 24 chars
	TextNoServedFolders    = "No served folders yet"                                              // copy: tray, disabled row when the list is empty, max 32 chars
	TextOpenServed         = "Open workspace"                                                     // copy: tray, per folder, max 24 chars
	TextCopyAddress        = "Copy address"                                                       // copy: tray, per folder, max 24 chars
	TextStopServing        = "Stop serving"                                                       // copy: tray, per folder, and the confirm button, max 24 chars
	TextFolderMissing      = "(missing)"                                                          // copy: tray, after a served folder's name when its folder is gone, max 16 chars
	TextPickServeFolder    = "Choose a folder to serve at its own address."                       // copy: folder picker prompt, max 120 chars
	TextStopServingTitle   = "Stop serving this folder?"                                          // copy: confirm dialog title, max 40 chars
	TextStopServingMessage = "%s will stop working. The files in the folder stay where they are." // copy: confirm dialog body, %s is the address, max 160 chars
	TextNowServed          = "%s is served at %s"                                                 // copy: notification and CLI success line, %s name then address, max 120 chars
	TextNotServed          = "No served folder is named %s."                                      // copy: CLI, stop-serving with an unknown name, max 80 chars
	TextStopped            = "Stopped serving %s."                                                // copy: CLI success line, max 80 chars
	TextCannotServe        = "Hyperclay Desktop can't serve this folder"                          // copy: notification title for a refusal, max 48 chars
	// The hyperclay sync command line (08-sync.md step 8.12).
	TextSyncKeyPrompt     = "Sync key: "                                                             // copy: CLI prompt on a terminal, max 20 chars
	TextSyncKeyPromptOn   = "Sync key for %s: "                                                      // copy: the same prompt when the key is for a person's own server, %s its address, max 40 chars plus the address
	TextSyncKeyNoArgument = "A sync key can't go in the command. Type it when asked, or pipe it in." // copy: CLI, key given as an argument, max 120 chars
	TextSyncConnectedAs   = "Connected as %s"                                                        // copy: CLI success, %s username, max 80 chars
	TextSyncDisconnected  = "Disconnected. Your synced folders stay on this computer."               // copy: CLI success, max 120 chars
	TextSyncPausedLine    = "Syncing is paused"                                                      // copy: CLI success and status line, max 80 chars
	TextSyncResumedLine   = "Syncing is on"                                                          // copy: CLI success and status line, max 80 chars
	TextSyncNotConnected  = "Not connected to hyperclay.com"                                         // copy: CLI status line, max 80 chars
	// The hyperclay sync setup lines (08-sync.md step 8.25).
	TextSyncSetupDownload    = "%d files (%s) will download into %s."
	TextSyncSetupExistingOne = "1 file to upload, %d to download, %d different. You choose in Needs you. Nothing is deleted."
	TextSyncSetupExisting    = "%d files to upload, %d to download, %d different. You choose in Needs you. Nothing is deleted." // copy: corrected claim (review 2), differing files wait in Needs you
	TextSyncSetupAsk         = "Set up sync? [y/N] "
	TextSyncSetupStarted     = "Sync is set up. Hyperclay Desktop is syncing this folder now."
	TextSyncSetupNoAccount   = "No account or team is named %s. Run hyperclay sync status to see yours."
	// The hyperclay move lines (Remote Send to Agent M3): status prints what a move
	// would change before anything changes; start prints it again and asks.
	TextMoveNothing         = "Hyperclay Local has no folders to move."                                                                                                                                                                                      // copy: CLI status line, max 80 chars
	TextMoveOldSettings     = "Open Hyperclay Local once and quit it, then run hyperclay move status again."                                                                                                                                                 // copy: placeholder for Carbon. CLI status line when Local's settings are from before its version 2, must say to open Hyperclay Local once first, max 90 chars
	TextMoveHeader          = "Hyperclay Local folders:"                                                                                                                                                                                                     // copy: CLI status header, max 60 chars
	TextMoveSynced          = ", synced with hyperclay.com"                                                                                                                                                                                                  // copy: CLI status fragment after a folder's port, max 30 chars
	TextMoveWillMove        = "will move to Hyperclay Desktop"                                                                                                                                                                                               // copy: CLI status state, max 30 chars
	TextMoveMoved           = "already moved"                                                                                                                                                                                                                // copy: CLI status state, max 30 chars
	TextMoveStayed          = "stayed in Hyperclay Local last time (%s)"                                                                                                                                                                                     // copy: CLI status state with the receipt's skip code, max 60 chars plus the code
	TextMoveNothingLeft     = "All folders have already moved to Hyperclay Desktop. Nothing will change."                                                                                                                                                    // copy: CLI status line, max 80 chars
	TextMoveLocalOpen       = "Hyperclay Local is still open. Quit it first with: hyperclay move quit-local"                                                                                                                                                 // copy: CLI status line naming the command, max 90 chars
	TextMoveNeedsKey        = "Connect your sync key first for synced folders: hyperclay sync connect <username>"                                                                                                                                            // copy: CLI status line naming the command, max 90 chars
	TextMoveWhatChanges     = "What changes: Hyperclay Desktop serves each moved folder, redirects its old bookmarks, and keeps syncing without downloading again. Hyperclay Local stops using moved folders. Your files stay right where they are on disk." // copy: CLI status paragraph, at most 45 words, must say files stay in place
	TextMoveAsk             = "Move folders now? [y/N] "                                                                                                                                                                                                     // copy: CLI question, max 30 chars
	TextMoveNoSuchFolder    = "Hyperclay Local has no folder at %s. Run hyperclay move status to list its folders."                                                                                                                                          // copy: CLI usage error with the path, max 100 chars plus the path
	TextMoveStarted         = "Finished moving folders. Run hyperclay move status to check each folder."                                                                                                                                                     // copy: CLI success, max 100 chars
	TextMoveLocalQuit       = "Hyperclay Local has quit."                                                                                                                                                                                                    // copy: CLI success, max 60 chars
	TextWarnPersonalFolder  = "This is one of your main folders. Hyperclay Desktop will be able to save every HTML file in it."
	TextWarnContainsTrusted = "Hyperclay Desktop already trusts these folders inside it, so they will become part of this folder: %s."
	// TextWarnInsideTrusted is the Trust sheet's warning for a folder inside one
	// already trusted, the one trust warning a person has to acknowledge.
	TextWarnInsideTrusted = "This folder is inside %s. Its HTML files get a new address, and what they stored in your browser stays at the old address."
	// TextWarnDifferentFolder is the Find it sheet's warning when the folder at the
	// new path is not the one that moved.
	TextWarnDifferentFolder = "This is a different folder from the one that moved. Hyperclay Desktop would trust this folder in place of the old one."
)

// Why texts: the footnote or tooltip beside a control that is off.
const (
	TextWhyServeMissing          = "This folder can't be found where it was."                                    // copy: why Serve is off, max 90 chars
	TextWhyServeIdentityChanged  = "A different folder now sits where this one was."                             // copy: why Serve is off, max 90 chars
	TextWhyServeServedByLocal    = "Hyperclay Local is serving this folder now."                                 // copy: why Serve is off, max 90 chars
	TextWhyServeOverlaps         = "This folder is inside or around %s, which Hyperclay Desktop already serves." // copy: why Serve is off, max 90 chars
	TextWhyServeBoundToLocalSync = "This folder syncs with Hyperclay Local."                                     // copy: why Serve is off, max 90 chars
	TextWhyNotOnComputer         = "This team folder isn't on this computer yet."                                // copy: why Serve or Sync is off, max 90 chars
	TextWhySyncNotFromAccount    = "Only folders from your Hyperclay account can sync."                          // copy: why Sync is off, max 90 chars
	TextWhySyncConnectFirst      = "Connect your Hyperclay account first."                                       // copy: why Sync is off, max 90 chars
	TextWhySyncServeFirst        = "Serve this folder first."                                                    // copy: why Sync is off, max 90 chars
	TextWhySyncViewer            = "You can view this team folder but not change it."                            // copy: why Sync is off, max 90 chars
	TextWhySyncMissing           = "This folder can't be found where it was."                                    // copy: why Sync is off, max 90 chars
	TextWhyStopTrustingServed    = "Stop serving this folder first."                                             // copy: why Stop Trusting is off, max 90 chars
	TextWhyMergeNotOwnAddress    = "This folder already uses the address of the folder around it."               // copy: why Merge is off, max 90 chars
	TextWhyMergeNotLocal         = "You can only merge folders on this computer that don't belong to a team."    // copy: why Merge is off, max 90 chars
)

// Waiting items: the title, and where a %s appears the subject's name.
const (
	TextWaitingProgramRequest      = "%s wants “%s”"                                       // copy: waiting item title, document then program, max 70 chars
	TextWaitingAIEditRequest       = "Allow AI editing for %s?"                            // copy: waiting item title for AI editing, the document's name, max 70 chars
	TextWaitingFolderRead          = "%s wants to read %s"                                 // copy: waiting item title, document then folder, max 70 chars
	TextWaitingFolderReadAgain     = "%s wants you to trust %s"                            // copy: waiting item title, document then folder, max 70 chars
	TextWaitingAITools             = "%s wants your AI agent to read a folder"             // copy: waiting item title for the ai-tools folder question, document, max 70 chars
	TextWaitingProgramFolder       = "%s wants its program %s to read a folder"            // copy: waiting item title for a carried program's folder question, document then program, max 70 chars
	TextWaitingAIToolsChange       = "%s wants your AI agent to read and change a folder"  // copy: waiting item title for the ai-tools change folder question, document, max 70 chars
	TextWaitingProgramFolderChange = "%s wants its program %s to read and change a folder" // copy: waiting item title for a carried program's change folder question, document then program, max 70 chars
	TextWaitingUnknownDocument     = "%s wants to use files in %s"                         // copy: waiting item title for the unknown document warning, document then folder, max 70 chars
	TextWaitingInstallApp          = "Install %s as an app?"
	TextWaitingInstallService      = "Install %s as a background service?"                                  // copy: COPY placeholder, waiting item title for the install question, the app's name (the document's when unnamed), max 70 chars
	TextWaitingAppKeep             = "Let %s keep using %s?"                                                // copy: Carbon, milestone 3 keep question title: the app's name and the folder or file name
	TextWaitingAppNotifications    = "Let %s show notifications?"                                           // copy: Carbon, milestone 5 question title: the app's name
	TextWaitingAppClipboardWrite   = "Let %s copy to the clipboard?"                                        // copy: Carbon, milestone 5 question title: the app's name
	TextWaitingAppClipboardRead    = "Let %s read the clipboard?"                                           // copy: Carbon, milestone 5 question title: the app's name
	TextWaitingAppShortcut         = "Let %s use the shortcut %s?"                                          // copy: Carbon, milestone 5 question title: the app's name and the key combination
	TextWaitingAppMenuBar          = "Let %s add an item to the menu bar?"                                  // copy: Carbon, milestone 5 question title: the app's name
	TextWaitingAppAlwaysOnTop      = "Let %s stay on top of other windows?"                                 // copy: Carbon, milestone 5 question title: the app's name
	TextWaitingAppAI               = "Let %s use Ask AI?"                                                   // copy: COPY placeholder, waiting item title for Ask AI question: the app's name
	TextWaitingAppAIHourly         = "%s has asked AI 60 times in the last hour. Let it keep asking today?" // copy: Carbon, milestone 7b hourly Ask AI question title: the app's name
	TextWaitingClaimDocument       = "Treat %s as an HTML file you made?"                                   // copy: Carbon, milestone 7b This File Is Mine question title: the HTML file's name
	TextWaitingAppCodeChange       = "The code in %s changed since you last allowed it. Keep its access?"   // copy: Carbon, milestone 3 code-change question title: the app's name
	TextWaitingServiceCaller       = "Let %s use “%s”?"                                                     // copy: waiting item title for the service caller question, the caller's name then the service's, max 70 chars
	TextWaitingRunCommand          = "Let %s run %s?"                                                       // copy: COPY placeholder, waiting item title for the one-command question: the HTML file's name, then the program's
	TextWaitingAppFullAccess       = "%s is asking for full access"                                         // copy: Carbon, milestone 4, extra line: the app's name
	TextWaitingAppUnpinned         = "%s needs pinned scripts for full access"                              // copy: Carbon, milestone 4, extra line: the app's name
	TextWaitingProgramMissing      = "%s can't be found"                                                    // copy: waiting item title, the program's name, max 70 chars
	TextWaitingFolderMissing       = "%s can't be found"                                                    // copy: waiting item title, the folder's name, max 70 chars
	TextWaitingServiceFailed       = "Hyperclay Desktop's live features stopped"                            // copy: waiting item title when the service failed, max 70 chars
	TextWaitingConflict            = "%s changed in both places"                                            // copy: waiting item title, the file's path in the folder, max 70 chars
	TextWaitingSyncKeyRefused      = "Your sync key was refused"                                            // copy: waiting item title, max 70 chars
	TextWaitingSyncKeyUnreadable   = "Hyperclay Desktop can't read your sync key. Enter it again to sync."  // copy: waiting item title when the saved key cannot be read, max 70 chars
	TextWaitingFileTooBig          = "%s is too big to sync"                                                // copy: waiting item title, the file's name, max 70 chars
	TextWaitingTeamToSetUp         = "%s is ready to set up"                                                // copy: waiting item title, the team folder's name, max 70 chars
	TextWaitingRemovalHeld         = "%s attachments were removed from %s at once"
	TextWaitingDiskRemovalHeld     = "%s files are missing from %s"                                  // copy: waiting item title after a disk came back without some files, a count then where the disk is in the folder, max 70 chars
	TextWaitingDiskRemovalHeldOne  = "1 file is missing from %s"                                     // copy: the same for one file, max 70 chars
	TextWaitingFileNotText         = "%s pages in %s aren't saved as UTF-8"                          // copy: waiting item title, a count then the folder's name, max 70 chars; detail: they stay on this computer until saved as UTF-8
	TextWaitingNameClash           = "%s files in %s differ only in capital letters"                 // copy: waiting item title, a count then the folder's name, max 70 chars; detail: this computer keeps one; rename the other on hyperclay.com
	TextDownloadTitle              = "Download as one HTML file"                                     // copy: heading of the page that builds the file, max 30 chars
	TextDownloadWorking            = "Adding photos, fonts, and scripts to one HTML file…"           // copy: under the heading while the file is built, max 60 chars
	TextDownloadFailed             = "Could not build the HTML file. Reload this page to try again." // copy: the same place when it failed, max 70 chars
	TextDownloadBack               = "Back to your page"                                             // copy: the link under it, max 20 chars
	TextNoticeConflictBody         = "Sync held this file. Open Needs you in Hyperclay Desktop to choose."
	TextNoticeKeyStoppedBody       = "Syncing stopped. Your files are safe. Add a new sync key in Hyperclay Desktop."
	TextNoticeAddedToTeam          = "You were added to %s"
	TextNoticeAddedToTeamBody      = "Set up its folder in Hyperclay Desktop."
	TextNoticeAddedToTeamBodyCLI   = "Run hyperclay sync setup to set up its folder." // copy: Linux system notification body, names the command, max 120 chars
	// COPY: placeholder until Carbon's copy pass
	TextNoticeFirstCommandBody         = "Started %s after an outside edit. Open Hyperclay Desktop to stop it."
	TextNoticeOutsideScriptChangedBody = "%s changed on its site. Hyperclay Desktop kept using the saved copy."
	TextTrayPauseSyncing               = "Pause syncing"  // copy: tray item, Windows and Linux, max 30 chars
	TextTrayResumeSyncing              = "Resume syncing" // copy: tray item, Windows and Linux, max 30 chars
	TextTrayOneConflict                = "1 conflict…"    // copy: tray item opening Needs you, max 30 chars
	TextTrayConflicts                  = "%d conflicts…"  // copy: tray item opening Needs you, the count, max 30 chars

	TextMenuVersion              = "Hyperclay Desktop %s"                                                                                                                 // copy: one menu, status row, %s is the version, max 32 chars
	TextMenuChecking             = "Checking for updates…"                                                                                                                // copy: one menu, status row while checking
	TextMenuRestartToUpdate      = "Restart to update to %s"                                                                                                              // copy: one menu, status row with an update ready, %s is the version
	TextMenuDownloading          = "Downloading Hyperclay Desktop %s…"                                                                                                    // copy: one menu, status row while a found update downloads (Windows and Linux; the Mac reads Sparkle), %s is the version, max 40 chars
	TextMenuDownloadUpdate       = "Update available: %s"                                                                                                                 // copy: one menu, Linux and Windows builds that cannot install the update themselves
	TextMenuSyncUpToDate         = "Up to date · @%s"                                                                                                                     // copy: one menu, sync line, %s is the username
	TextMenuSyncingOne           = "Syncing 1 file… · @%s"                                                                                                                // copy: one menu, sync line
	TextMenuSyncingMany          = "Syncing %d files… · @%s"                                                                                                              // copy: one menu, sync line
	TextMenuSyncPaused           = "Syncing paused"                                                                                                                       // copy: one menu, sync line
	TextMenuNeedsYou             = "Needs you (%d)"                                                                                                                       // copy: one menu, submenu title
	TextMenuRunningNow           = "Running now"                                                                                                                          // copy: one menu, submenu title
	TextTrayRunningService       = "%s · Background service"                                                                                                              // copy: tray item, the service app's name, max 40 chars
	TextTrayStopService          = "Stop"                                                                                                                                 // copy: tray item
	TextMenuOpenDashboard        = "Open dashboard"                                                                                                                       // copy: one menu
	TextMenuOpenFile             = "Open a file…"                                                                                                                         // copy: one menu
	TextMenuInstallApp           = "Install an app…"                                                                                                                      // copy: one menu
	TextMenuRecent               = "Recent HTML files"                                                                                                                    // copy: one menu, submenu title
	TextMenuNoRecent             = "No recent HTML files"                                                                                                                 // copy: one menu, the disabled row inside an empty Recent HTML files
	TextMenuRecovered            = "Recovered changes…"                                                                                                                   // copy: one menu, shown only when there is at least one
	TextMenuSettings             = "Settings…"                                                                                                                            // copy: one menu
	TextMenuCheckForUpdates      = "Check for updates…"                                                                                                                   // copy: one menu
	TextMenuQuitMac              = "Quit Hyperclay Desktop"                                                                                                               // copy: one menu, macOS
	TextMenuQuitWindows          = "Exit"                                                                                                                                 // copy: one menu, Windows
	TextMenuQuitLinux            = "Quit"                                                                                                                                 // copy: one menu, Linux
	TextSaveRefusedUpdateRestart = "Hyperclay Desktop is restarting to finish an update, so nothing was saved. Try again in a few seconds."                               // copy: a save that arrived during an update restart; ClayJS sends it again, max 140 chars
	TextSaveRefusedPortRestart   = "Hyperclay Desktop is restarting on its new port, so nothing was saved. Try again in a few seconds."                                   // copy: a save that arrived while Hyperclay Desktop restarts on its new port; ClayJS sends it again, max 140 chars
	TextUpdateLatestTitle        = "Hyperclay Desktop is up to date"                                                                                                      // copy: notification title after the tray's Check for updates found nothing newer, max 40 chars
	TextUpdateLatestBody         = "Hyperclay Desktop %s is the newest version."                                                                                          // copy: notification body, %s is this version, max 120 chars
	TextUpdateFoundTitle         = "Hyperclay Desktop update available"                                                                                                   // copy: notification title after the tray's Check for updates found a newer version, max 40 chars
	TextUpdateDownloadingBody    = "Hyperclay Desktop %s is downloading now. Choose Restart to update in the tray menu when it is ready."                                 // copy: notification body, %s is the new version, max 120 chars
	TextUpdateReadyBody          = "Hyperclay Desktop %s is ready to install. Choose Restart to update in the tray menu."                                                 // copy: notification body when the update was already downloaded, %s is the new version, max 120 chars
	TextUpdateAvailableBody      = "Hyperclay Desktop %s is available. Choose Update available in the tray menu to download it."                                          // copy: notification body for a build that cannot install updates itself, %s is the new version, max 120 chars
	TextUpdateFailedTitle        = "Couldn't check for updates"                                                                                                           // copy: notification title when the tray's Check for updates could not check, max 40 chars
	TextUpdateFailedBody         = "The update server could not be reached, or the download stopped. Check your connection and try again in a moment."                    // copy: notification body, max 120 chars
	TextPortRestartFailed        = "Hyperclay Desktop saved the new port, though it could not restart on its own. Quit and reopen Hyperclay Desktop to use the new port." // copy: notification when the app could not restart on the new port; the new port takes effect at the next start, max 160 chars
)

// TextPortMoved is the old port's answer to a save or other non-page request, %s
// is the new address, max 160 chars. It is a variable so it still builds with
// Sprintf.
var TextPortMoved = "Hyperclay Desktop moved to %s. Copy any new edits, then reload this page to open it at the new address."

// RefusalText is the one-line "what happened, and what to do" for each refusal code.
// %s, where present, is the other folder (OtherPath, or OtherName when set).
var RefusalText = map[string]string{
	RefuseNotAFolder:         "That is not a folder. Pick a folder instead.",                                                                                    // copy: refusal, max 140 chars
	RefuseOutsideHome:        "Only folders inside your home folder can be served. Pick a folder inside it.",                                                    // copy: refusal, max 140 chars
	RefuseIsHome:             "Your whole home folder can't be served. Pick a folder inside it.",                                                                // copy: refusal, max 140 chars
	RefuseProtectedFolder:    "Hyperclay Desktop keeps its own files in this folder, so it can't be served. Pick another folder.",                               // copy: refusal, max 140 chars
	RefuseOverlapsServed:     "This folder overlaps %s, which is already served. Stop serving that one first.",                                                  // copy: refusal, max 140 chars
	RefuseServedByLocal:      "Hyperclay Local is serving this folder now. Stop it there first.",                                                                // copy: refusal, max 140 chars
	RefuseBoundToLocalSync:   "This folder syncs with Hyperclay Local. Disconnect it there first.",                                                              // copy: refusal, max 140 chars
	RefuseNestedTrusted:      "This folder overlaps the trusted folder %s. Stop trusting one of them first.",                                                    // copy: refusal, max 140 chars
	RefuseNameInvalid:        "That name can't be used. Use lowercase letters, numbers and hyphens.",                                                            // copy: refusal, max 140 chars
	RefuseNameTaken:          "Another served folder already uses that name. Pick another.",                                                                     // copy: refusal, max 140 chars
	RefuseNameRetired:        "That name was used before and can't be used again. Pick another.",                                                                // copy: refusal, max 140 chars
	RefuseUnknownAction:      "Hyperclay Desktop doesn't know that action. Update Hyperclay Desktop and try again.",                                             // copy: refusal, max 140 chars
	RefuseBadArguments:       "Something was missing from that request. Try again.",                                                                             // copy: refusal, max 140 chars
	RefuseNoSuchFolder:       "That folder is no longer listed. Add it again if you still want to use it.",                                                      // copy: refusal, max 140 chars
	RefuseNoSuchProgram:      "That program is no longer listed. Look at the list again.",                                                                       // copy: refusal, max 140 chars
	RefuseNoSuchDocument:     "That HTML file is no longer listed. Open it again if you still need it.",                                                         // copy: refusal, max 140 chars
	RefuseFileMissing:        "That file isn't there anymore. It may have moved, or you may have deleted it.",                                                   // copy: refusal, max 140 chars
	RefuseFileOutsideHome:    "Hyperclay Desktop only opens files inside your home folder. Move the file there and open it again.",                              // copy: refusal, max 140 chars
	RefuseDestinationExists:  "A file with that name is already there. Choose another name.",                                                                    // copy: refusal, max 140 chars
	RefuseNoSuchRequest:      "That request has ended. Try again if you still need it.",                                                                         // copy: refusal, max 140 chars
	RefuseRequestChanged:     "That request changed while you were answering. Look at it again.",                                                                // copy: refusal, max 140 chars
	RefuseAnswerNotOffered:   "That answer isn't one this request offers. Choose one of the options shown.",                                                     // copy: refusal, max 140 chars
	RefuseNotAllowedNow:      "That isn't possible for this folder right now. Check the folder in Hyperclay Desktop and try again.",                             // copy: refusal, max 140 chars
	RefuseUnknownPreference:  "Hyperclay Desktop doesn't have that setting. Check the setting name or update Hyperclay Desktop.",                                // copy: refusal, max 140 chars
	RefuseNothingMoved:       "No folders were added to Hyperclay Desktop. Hyperclay Local keeps serving and syncing them. Check each folder below to see why.", // copy: refusal, max 140 chars
	RefuseNothingToMove:      "There are no Hyperclay Local folders to add. Choose a folder to trust and serve instead.",                                        // copy: refusal, max 140 chars
	RefuseNotConnected:       "Your Hyperclay account isn't connected. Connect it in Hyperclay Desktop first.",                                                  // copy: refusal, max 140 chars
	RefuseLocalRunning:       "Hyperclay Local is still open. Quit it, then add your folders.",
	RefuseSyncKeyShape:       "That isn't a complete sync key. Paste the full key starting with hcsk_.",
	RefuseSyncKeyRefused:     "Hyperclay didn't accept that sync key. Get a new one on hyperclay.com.",
	RefuseSyncWrongAccount:   "That sync key is for another account. Check the username or paste another key.",
	RefuseSyncOffline:        "Hyperclay Desktop couldn't reach hyperclay.com. Check your connection and try again.",
	RefuseSyncServerUpdate:   "Hyperclay needs an update before Hyperclay Desktop can sync with it. Try again later.",
	RefuseServiceNeeded:      "Hyperclay Desktop isn't ready to sync yet. Try again in a moment.",
	RefuseSyncFolderNotEmpty: "This folder isn't empty. Choose an empty folder or make a new one.",
	// copy: set-up refusal for a folder already in Hyperclay Desktop (it keeps its own identity), max 120 chars
	RefuseSyncFolderInUse: "This folder is already in Hyperclay Desktop. Choose another folder or make a new one.",
	RefuseSyncPaused:      "This folder isn't syncing. Turn syncing back on in Hyperclay Desktop, then try again.",
	// copy: refusal when settling a conflict while the sync key needs replacing, max 120 chars
	RefuseSyncKeyStopped:        "Your choice did not save. The item stays in Needs you. Enter your sync key again in Sync, then choose again.",
	RefuseConflictGone:          "That file isn't in conflict anymore. Nothing was changed.",
	RefuseConflictChanged:       "That file changed since you looked. Review it again, then choose.",
	RefuseNotText:               "This page isn't UTF-8 text, so it can't upload. Save it as UTF-8 and try again.",
	RefuseSyncDownloading:       "This folder's first sync is still running. Try Find it again once it finishes.",
	RefuseRemovalGone:           "Those files aren't waiting for you anymore. Nothing was changed.",
	RefuseConfirmNeeded:         "This folder already has files. Check what will sync, then confirm.",
	RefuseConfirmSyncStop:       "Syncing with Hyperclay and local serving will stop. Your HTML files stay on this computer.",
	RefuseConfirmPasskeyChanged: "This passkey's public key changed, so switching it on requires confirmation.",
	RefuseNothingReady:          "No update is ready yet. Try again later.",                                                               // copy: refusal, max 140 chars
	RefuseNeedsConfirmation:     "This action needs your approval. Approve it in Hyperclay Desktop first.",                                // copy: refusal, max 140 chars
	RefusePending:               "Answer the Hyperclay Desktop dialog to finish.",                                                         // copy: COPY:refusal.pending, shown on a dashboard button while the system dialog is open, max 140 chars
	RefuseDialogOpen:            "Another Hyperclay Desktop dialog is already open. Answer it first.",                                     // copy: COPY:refusal.dialogOpen, max 140 chars
	RefuseNoDialogs:             "Hyperclay Desktop cannot show dialogs on this computer yet. Install zenity or kdialog, then try again.", // copy: COPY:refusal.noDialogs, Linux only, max 140 chars
	RefuseFailed:                "Hyperclay Desktop couldn't do that just now. Try again.",
	RefuseAppNameTaken:          "Another installed app already has this name.",
	RefuseAppNameEmpty:          "Enter a name for this app.",
	RefuseAppNotHTML:            "Hyperclay Desktop can't open that file. Choose an HTML file.",
	RefuseAppStillOpen:          "This app is still open. Close it and try again.",
	RefuseAppFailed:             "Something went wrong. Try again.",                                                                                                      // copy: refusal, max 140 chars
	RefuseCannotTrust:           "Hyperclay Desktop can't trust this folder. Pick a folder inside your home folder that isn't hidden.",                                   // copy: refusal, max 140 chars
	RefuseStillRunning:          "Something is still running in Hyperclay Desktop. Wait a moment, then try again.",                                                       // copy: refusal, max 140 chars
	RefuseNotYet:                "Hyperclay Desktop can't do that yet. Update Hyperclay Desktop and try again.",                                                          // copy: refusal, max 140 chars
	RefuseRestartStopsWork:      "Changing the port restarts Hyperclay Desktop and stops any running AI edit, program or sync. Wait a moment, or choose Restart anyway.", // copy: refusal, a port change would stop an AI edit, a program or sync, max 140 chars
	RefuseFinishInSettings:      "Windows still opens .hyperclay files with another app. Choose Hyperclay Desktop in the Windows Settings page that just opened.",        // copy: refusal, Settings Files, after Make default opened Windows Settings because another app still holds one of the app's endings, max 140 chars
	// copy: refusal when an installed app cannot open because HTML file apps are turned off (Settings, the tray panel, a page's Open in app), max 140 chars
	RefuseAppsOff:         "HTML file apps are turned off. Turn Allow HTML file apps back on in Settings, Apps first.",
	RefuseServicesRetired: `Background services can no longer be installed. An HTML file can run programs itself now, with clay.use("full-access").`, // copy: COPY placeholder, refusal, max 140 chars
	// COPY:C19.newApp, the same sentence as aiedit.NoToolText (a test holds them equal)
	RefuseNoAITool: "No AI tool is set up yet. Install Claude Code, Codex or Antigravity CLI, then try again.",
	// A folder rule's reason, when an action runs into it.
	WhyIdentityChanged:    TextWhyServeIdentityChanged,
	WhyNotOnComputer:      TextWhyNotOnComputer,
	WhyNotFromAccount:     TextWhySyncNotFromAccount,
	WhyConnectFirst:       TextWhySyncConnectFirst,
	WhyServeFirst:         TextWhySyncServeFirst,
	WhyViewer:             TextWhySyncViewer,
	WhyStopServingFirst:   TextWhyStopTrustingServed,
	WhyNotOwnAddress:      TextWhyMergeNotOwnAddress,
	WhyNotLocal:           TextWhyMergeNotLocal,
	RefuseServedElsewhere: "Another copy of Hyperclay Desktop is serving this folder. Stop it there first.", // copy: refusal, max 140 chars
	RefuseUnsavedEdits:    "Some edits in this folder haven't been saved yet. Try again in a moment.",       // copy: refusal, max 140 chars
	RefuseQuitUnsaved:     "Some edits haven't been saved yet. Try again, or quit anyway and lose them.",    // copy: refusal, max 140 chars
	RefusePortInvalid:     "Enter a port number between 1024 and 65535.",
	RefusePortSame:        "Hyperclay Desktop is already using that port. Enter a different port number.",
	RefusePortTaken:       "Port %s is already being used by another app on this Mac. Try another number.",
	RefusePortUnsaved:     "Save your open HTML files before changing the port, then try again.",
	RefuseNoSuchTool:      "That AI tool was not found on this Mac. Choose an installed tool instead.",
	RefuseCommandInvalid:  "Enter a command to run, and make sure every quotation mark is closed.",
	RefuseCommandNotFound: "Could not find “%s” on this Mac. Enter a full file path or a command installed on your system.",
	RefuseNotOnThisSystem: "Change this setting in the Hyperclay Desktop app window instead.",

	// copy: refusal when the server typed in Connect is not a usable address, max 140 chars
	RefuseSyncServerAddress: "That server address wasn't accepted. Enter an https address such as acme.com or https://acme.com.",

	// copy: refusal when another kind of site answers at the server typed in Connect, %s its address, max 140 chars
	RefuseSyncServerUnknown: "%s does not answer as a Hyperclay server. Check the address and try again.",
}

// ForSystem swaps the Mac's words in text for goos's: "this Mac" becomes "this
// PC" or "this computer", "Finder" becomes "File Explorer" or "your file manager".
func ForSystem(text, goos string) string {
	switch goos {
	case "windows":
		return strings.NewReplacer("this Mac", "this PC", "your Mac", "your PC", "in Finder", "in File Explorer").Replace(text)
	case "linux":
		return strings.NewReplacer("another app on this Mac", "another program on this computer", "this Mac", "this computer", "your Mac", "your computer", "in Finder", "in your file manager").Replace(text)
	}
	return text
}

// The sentences of a connection to a server other than hyperclay.com.
const (
	// copy: CLI success on another server, %s username, %s server address, max 80 chars
	TextSyncConnectedAsOn = "Connected as %s on %s"
	// copy: dialog asking which server to connect to, filled in with hyperclay.com, Windows and Linux
	TextGrantConnectServer = "Which server do you want to connect to?\n\nKeep hyperclay.com unless you run Hyperclay on your own server."
	// copy: the key dialog for another server, %s its address
	TextGrantConnectMessageServer = "Paste your sync key (starts with hcsk_) from %s/sync-keys.\n\nNothing syncs until you pick a folder."
)

// OnServer writes text for the server it is about: "Hyperclay" and "hyperclay.com"
// become server, and the app's own names stay. An empty server is hyperclay.com,
// whose sentences are written out. The Mac app (Strings.onServer) and the
// dashboard (onServer in strings.ts) apply the same rule.
func OnServer(text, server string) string {
	if server == "" {
		return text
	}
	return strings.NewReplacer(
		"Hyperclay Desktop", "Hyperclay Desktop",
		"Hyperclay Local", "Hyperclay Local",
		"hyperclay.com", server,
		"Hyperclay", server,
	).Replace(text)
}

// RefusalMessage fills in RefusalText for r.
func RefusalMessage(r *Refusal) string {
	if r == nil {
		return ""
	}
	if r.Text != "" {
		return r.Text
	}
	text, ok := RefusalText[r.Code]
	if !ok {
		return r.Code
	}
	if !strings.Contains(text, "%s") {
		return ForSystem(OnServer(text, r.Server), runtime.GOOS)
	}
	other := r.OtherName
	if other == "" {
		other = r.OtherPath
	}
	return ForSystem(fmt.Sprintf(text, other), runtime.GOOS)
}

// The dialogs that confirm what a dashboard page asked for (Windows and Linux).
// Every %s is a fact the host holds, a folder's path or a program's name, or
// the custom command the person typed, shown back to them before it is saved.
const (
	TextGrantTitle             = "Hyperclay Desktop"
	TextGrantServe             = "Serve this folder at its own local web address?\n\n%s\n\nRegular .html files inside it will save too."
	TextGrantServeYes          = "Serve"
	TextGrantSync              = "Sync this folder with hyperclay.com?\n\n%s\n\nIts files will stay in step with your hyperclay.com account."
	TextGrantSyncYes           = "Sync"
	TextGrantSharedOff         = "Stop asking before new code runs in this folder?\n\n%s\n\nApps here will run code that arrives through %s without asking you first."
	TextGrantSharedOffYes      = "Stop asking"
	TextGrantMerge             = "Merge this folder into the trusted folder around it?\n\n%s\n\nIts HTML files move to the outer folder's address, and anything they saved in your browser stays at the old address. Your files on disk do not move."
	TextGrantMergeYes          = "Merge"
	TextGrantAllTrusted        = "Let all HTML files in your trusted folders use %s? Team folders still ask one HTML file at a time."
	TextGrantAllTrustedYes     = "Allow"
	TextGrantAskAgain          = "Let this HTML file ask to use %s again?\n\n%s"
	TextGrantAskDocumentAgain  = "Let this HTML file ask for permission again?\n\n%s"
	TextGrantAskAgainYes       = "Allow again"
	TextGrantMove              = "Add your Hyperclay Local folders to Hyperclay Desktop?"
	TextGrantMoveYes           = "Add folders"
	TextGrantRelinkWarn        = "Use this folder in place of the one that moved?\n\n%s\n\n%s"
	TextGrantRelinkYes         = "Use this folder"
	TextGrantSyncExisting      = "Sync into this folder? It already has files.\n\n%s\n\n%d to upload, %d to download, %d different. You choose in Needs you. Nothing is deleted."
	TextGrantRelinkPick        = "Choose where this folder moved."
	TextGrantTeamPick          = "Choose where this team folder goes on your Mac."
	TextGrantOpenPick          = "Choose a file to open in Hyperclay Desktop"
	TextGrantConnectTitle      = "Connect Hyperclay"
	TextGrantConnectMessage    = "Paste your sync key (starts with hcsk_) from hyperclay.com/dashboard.\n\nNothing syncs until you pick a folder."
	TextGrantProgramPick       = "Choose the program file that HTML files may run."
	TextGrantAddProgram        = "Add this program as \u201c%s\u201d?\n\n%s\n\nNo HTML file can run it until you allow one. When allowed, it runs as you and can read or change your files."
	TextGrantAddProgramRisk    = "Be careful with this file: it came from the internet, sits in a download or temporary folder, changed just now, or is not marked to run yet."
	TextGrantAddProgramYes     = "Add program"
	TextGrantBuiltinOn         = "Turn on %s? HTML files you made or trusted can use it right away, and other HTML files ask first."
	TextGrantBuiltinOnYes      = "Turn on"
	TextGrantExample           = "Open the %s example? Hyperclay Desktop saves it in an examples folder inside htmlclay in your home folder, trusts that folder, and lets the example run."
	TextGrantExampleYes        = "Open example"
	TextGrantCustomCommand     = "Run this command when you rewrite selected text?\n\n%s\n\nHyperclay Desktop sends your selected text and request to it."
	TextGrantCustomCommandYes  = "Save command"
	TextGrantAppAllowAsking    = "Let %s ask for %s again?"
	TextGrantAppAllowAskingYes = "Allow Asking"
	TextGrantAppSetAskAI       = "Let %s ask your AI tool?"
	TextGrantAppSetAskAIYes    = "Turn On Ask AI"
	TextGrantAppNew            = "Ask your AI tool to build a new HTML file app?\n\n%s"
	TextGrantAppNewYes         = "Build App"
	TextGrantDangerOn          = "Treat every HTML file app from somewhere else as your own?\n\nA downloaded app could quietly read what you copy (passwords, bank details, messages), use your AI account, change its own code without asking, reach any web address, and after one click on Full access run programs that read, change, delete or send away any file. A page still reaches only its own file unless you added its folder, Full access still asks once per app, and turning this off puts every check back."
	TextGrantDangerOnYes       = "Turn On"
)

// COPY:C27.picker
const TextInstallAppPicker = "Choose an HTML file (.hyperclay, .htmlclay or .html) to install as its own app"
