package appwindow

import (
	"fmt"
	"strings"
	"unicode"
)

var words = struct {
	defaultName, ok, fileMenu, editMenu, viewMenu                                    string
	openInBrowser, showInFolder, print, close, reload                                string
	undo, redo, cut, copy, paste, selectAll                                          string
	findShow, findNext, findPrevious, findUseSelection                               string
	actualSize, zoomIn, zoomOut, actionsMenu                                         string
	unsavedTitle, unsavedLead, closeAnyway, keepOpen, reloadLead, reloadAnyway       string
	crashedLead                                                                      string
	hostGoneBar, openHTMLClay, hostStartFailed                                       string
	uninstallLead, uninstallConfirm, uninstallCancel, locateFile, uninstallApp, quit string
	locateNotHTML, locateFailed, uninstallFailed, chooseAgain, cancel                string
	shortcutTaken, shortcutsWayland, notificationsOff                                string
	askOpenTitle, askOpenConfirm                                                     string
}{
	defaultName: "This app", ok: "OK", fileMenu: "File", editMenu: "Edit", viewMenu: "View",
	openInBrowser: "Open in Browser", showInFolder: "Show in Folder", print: "Print…", close: "Close", reload: "Reload",
	undo: "Undo", redo: "Redo", cut: "Cut", copy: "Copy", paste: "Paste", selectAll: "Select All",
	findShow: "Find…", findNext: "Find Next", findPrevious: "Find Previous", findUseSelection: "Use Selection for Find",
	actualSize: "Actual Size", zoomIn: "Zoom In", zoomOut: "Zoom Out", actionsMenu: "Actions",
	unsavedTitle:     "Your last changes aren't saved",
	unsavedLead:      "Hyperclay Desktop couldn't save them. Close anyway and lose them?",
	closeAnyway:      "Close Anyway",
	keepOpen:         "Keep Open",
	reloadLead:       "Hyperclay Desktop couldn't save them. Reload anyway and lose them?",
	reloadAnyway:     "Reload Anyway",
	crashedLead:      "The page stopped twice in a minute. Reload it, or close the window.",
	hostGoneBar:      "Hyperclay Desktop stopped, so this app cannot save or use its powers until Hyperclay Desktop is open again. It will reconnect on its own.",
	openHTMLClay:     "Open Hyperclay Desktop",
	hostStartFailed:  "Hyperclay Desktop could not be started. Open Hyperclay Desktop from the Start menu or your applications menu.",
	uninstallLead:    "This removes the app and its permissions, and deletes data it stored in its own window outside the HTML file. The HTML file and its versions stay where they are.",
	uninstallConfirm: "Uninstall", uninstallCancel: "Cancel",
	locateFile: "Locate File…", uninstallApp: "Uninstall App", quit: "Quit",
	locateNotHTML:   "Hyperclay Desktop can't open that file. Choose an HTML file.",
	locateFailed:    "Hyperclay Desktop couldn't use that file for this app. Try again.",
	uninstallFailed: "Hyperclay Desktop couldn't uninstall this app. Try again.",
	chooseAgain:     "Choose Again…", cancel: "Cancel",
	shortcutTaken:    "Another app already uses this shortcut, so choose a different key combination.",
	shortcutsWayland: "Global shortcuts need an X11 session on Linux, so this desktop can't set one.",
	notificationsOff: "Notifications aren't available on this desktop right now, so show the message in the app instead.",
	askOpenTitle:     "Open this address in your browser?",
	askOpenConfirm:   "Open in Browser",
}

func askOpenLead(name, raw string) string {
	var clean strings.Builder
	count := 0
	for _, r := range raw {
		if unicode.IsControl(r) || (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) {
			continue
		}
		if count >= 200 {
			clean.WriteRune('…')
			break
		}
		clean.WriteRune(r)
		count++
	}
	return fmt.Sprintf("%s wants to open %s in your default browser.", name, clean.String())
}

func refusal(code, name, path string) (title, lead string) {
	switch code {
	case "missing":
		return name + " can't find its HTML file", fmt.Sprintf("It was at %s. Choose Locate File… if it moved, or uninstall the app if the file is gone for good.", path)
	case "unknown", "untrusted":
		return name + " isn't an app Hyperclay Desktop installed", "Install it again from the HTML file's menu."
	case "appsOff":
		return name + " cannot open: HTML file apps are off", "Turn on Allow HTML file apps in Hyperclay Desktop Settings, Apps to open this app."
	}
	return name + " can't open", "Hyperclay Desktop couldn't open the HTML file. Try again, or open it from Hyperclay Desktop."
}

func uninstallMenu(name string) string  { return "Uninstall " + name + "…" }
func uninstallTitle(name string) string { return "Uninstall " + name + "?" }
func quitApp(name string) string        { return "Quit " + name }
func crashedTitle(name string) string   { return name + " stopped working" }
func statusOpen(name string) string     { return "Open " + name }
func statusQuit(name string) string     { return "Quit " + name }

func keepMessage(name string, folder bool) string {
	what := "file"
	if folder {
		what = "folder"
	}
	return name + " keeps access to this " + what + " until you remove it in Settings."
}
