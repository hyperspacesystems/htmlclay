package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/panphora/htmlclay/internal/aiedit"
	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/shellapi"
)

// On Windows and Linux the dashboard is the settings window, so a page there
// may ask for something that gives access: trust a folder, serve one, connect
// sync. The page never decides it. The host shows a dialog the system draws
// only where the person must choose or type what gives the access (a folder, a
// file, the sync key) or confirm a command that will run; a plain click in the
// dashboard runs the rest at once (directGrantFields). Words come from copy.go
// and facts the host holds, and what gives the access is chosen or typed in
// that dialog and never sent by the page. The page's request is answered "pending" at once; when the
// person says yes the action runs as a tray action and the change reaches the
// page on the snapshot stream. One such dialog is open at a time.
//
// Under the Mac app, or with no tray, none of this runs: the dashboard stays
// refused (needs-confirmation).

// grantArgs is the part of a grant action's arguments the host reads.
type grantArgs struct {
	ID       string `json:"id"`
	Existing bool   `json:"existing"`
	Command  string `json:"command"`
	On       *bool  `json:"on"`
}

// grantFields is every grant a dashboard page may ask for where the host
// confirms with its own dialogs, with the exact argument names each one takes.
// A page that sends any other name is refused, in any spelling: Plan matches
// JSON names without regard to case, so a second spelling of a name could
// carry a value the dialog never showed. What is granted (a path, the sync key,
// a warning already seen) is never among them: the person chooses or answers
// it in the host's own dialog. The other grant actions stay refused here: a
// document's request is answered by the dialog the document already raises.
var grantFields = map[string][]string{
	"aiEdit.setCustom": {"command"},
	"file.open":        {},
	"app.install":      {},
	"folder.relink":    {"id"},
	"folder.serve":     {"id"},
	"folder.setUpTeam": {"id", "existing"},
	"folder.trust":     {},
	"app.locate":       {"id"},
	"sync.connect":     {},
	"apps.setDanger":   {"on"},
}

// directGrantFields is every grant a dashboard page on Windows and Linux runs
// at once, with the exact argument names each takes. The dashboard API admits
// only the dashboard's own page (the entry page's token, its session and a
// same-origin request), so the person's click there is the answer and no
// second dialog asks again (David, 2026-12-02). Each one's arguments say all
// it does; a grant that needs something a page must never send (a path, the
// sync key, a command to run) stays in grantFields with the host's dialog.
// folder.serve runs here only with an id; without one it opens the picker.
var directGrantFields = map[string][]string{
	"app.claimFile":           {"id"},
	"request.answer":          {"id", "revision", "answer", "text"},
	"app.new":                 {"prompt", "folder"},
	"app.allowAsking":         {"id", "power"},
	"app.setAskAI":            {"id", "on"},
	"app.setShared":           {"id", "on"},
	"folder.serve":            {"id"},
	"folder.setShared":        {"id", "on"},
	"folder.setSynced":        {"id", "on"},
	"folder.merge":            {"id"},
	"folder.setRemoteSend":    {"id", "rel", "on"},
	"folder.setRemotePasskey": {"id", "key", "on", "confirmed"},
	"program.askAgain":        {"programID", "documentID"},
	"move.start":              {"folderIDs"},
}

// appGrant is a grant only a host that installs HTML file apps offers.
func appGrant(typ string) bool {
	return strings.HasPrefix(typ, "app.") || typ == "request.answer"
}

// dashboardGrant answers a grant action that came from a dashboard page. It
// never runs the action itself: it either refuses, or starts the dialog and
// answers pending.
func (a *app) dashboardGrant(action appcore.Action) *appcore.Refusal {
	if a.shell && !a.nativeGrants && action.Type == "app.install" {
		return a.chooseAppInShell(action)
	}
	fields, offered := grantFields[action.Type]
	if !a.nativeGrants || !offered {
		return &appcore.Refusal{Code: appcore.RefuseNeedsConfirmation}
	}
	var args grantArgs
	raw := map[string]any{}
	if len(action.Args) > 0 {
		if json.Unmarshal(action.Args, &args) != nil || json.Unmarshal(action.Args, &raw) != nil {
			return &appcore.Refusal{Code: appcore.RefuseBadArguments}
		}
	}
	if raw == nil {
		raw = map[string]any{}
	}
	for name := range raw {
		if !slices.Contains(fields, name) {
			return &appcore.Refusal{Code: appcore.RefuseBadArguments, Field: name}
		}
	}
	if action.Type == "aiEdit.setCustom" {
		if _, refusal := customCommand(args.Command); refusal != nil {
			return refusal
		}
	}
	// A folder Open example would refuse is refused before its question, so
	// the person is never asked to approve what cannot happen.
	flow := a.grantFlow(action.Type, args, raw)
	if flow == nil {
		return &appcore.Refusal{Code: appcore.RefuseBadArguments}
	}
	if a.dialogAdvice != "" {
		return &appcore.Refusal{Code: appcore.RefuseNoDialogs}
	}
	if !a.grantOpen.CompareAndSwap(false, true) {
		return &appcore.Refusal{Code: appcore.RefuseDialogOpen}
	}
	go func() {
		defer a.grantOpen.Store(false)
		flow()
		// A new revision whatever the answer was, so the page that shows "answer
		// the dialog" sees that the dialog is closed.
		a.bumpRev()
		a.changed()
	}()
	return &appcore.Refusal{Code: appcore.RefusePending}
}

// chooseAppInShell answers Install an app… on the Mac's dashboard: the Mac app
// shows its own chooser and sends the install itself, so the page never names
// the file. A page that sends a path is refused.
func (a *app) chooseAppInShell(action appcore.Action) *appcore.Refusal {
	raw := map[string]any{}
	if len(action.Args) > 0 && (json.Unmarshal(action.Args, &raw) != nil || len(raw) > 0) {
		return &appcore.Refusal{Code: appcore.RefuseBadArguments}
	}
	if a.htmlFileApps == nil || !htmlfileapps.Available() {
		return &appcore.Refusal{Code: appcore.RefuseNotOnThisSystem}
	}
	if !a.rt.cfg.HTMLFileAppsEnabled() {
		return &appcore.Refusal{Code: appcore.RefuseAppsOff}
	}
	if !a.rt.notices.deliver(shellapi.Notice{Type: shellapi.FrameChooseAppToInstall}) {
		return &appcore.Refusal{Code: appcore.RefuseFailed}
	}
	return nil
}

// dashboardDirectGrant runs, on Windows and Linux, the grants a click in the
// dashboard answers by itself (directGrantFields), and New app on the Mac too,
// where the sentence and the folder are all it takes. Everything the person
// grants is named in the arguments or chosen in the question the action
// raises, never a path the page sends.
func (a *app) dashboardDirectGrant(action appcore.Action) (bool, *appcore.Refusal) {
	allowed, ok := directGrantFields[action.Type]
	macNewApp := a.shell && action.Type == "app.new"
	if (!macNewApp && (a.shell || !a.nativeGrants)) || !ok || (appGrant(action.Type) && !htmlfileapps.Available()) {
		return false, nil
	}
	raw := map[string]any{}
	if len(action.Args) > 0 {
		if json.Unmarshal(action.Args, &raw) != nil {
			return true, &appcore.Refusal{Code: appcore.RefuseBadArguments}
		}
	}
	if id, _ := raw["id"].(string); action.Type == "folder.serve" && id == "" {
		return false, nil
	}
	for name := range raw {
		if !slices.Contains(allowed, name) {
			return true, &appcore.Refusal{Code: appcore.RefuseBadArguments, Field: name}
		}
	}
	return true, nil
}

// grantFlow is the dialog and the action behind one grant, or nil when the
// arguments name nothing to ask about.
func (a *app) grantFlow(typ string, args grantArgs, raw map[string]any) func() {
	snap := a.snapshot()
	installedApp := func() (appcore.InstalledApp, bool) {
		for _, app := range snap.InstalledApps {
			if app.ID == args.ID && args.ID != "" {
				return app, true
			}
		}
		return appcore.InstalledApp{}, false
	}
	folder := func() (appcore.Folder, bool) {
		for _, f := range snap.Folders {
			if f.ID == args.ID && args.ID != "" {
				return f, true
			}
		}
		return appcore.Folder{}, false
	}
	switch typ {
	case "folder.trust":
		return func() { a.pickAndTrustFolder() }
	case "file.open":
		return func() {
			path, ok, err := a.selectFileToOpen()
			if err != nil {
				a.grantDialogFailed(typ, err)
				return
			}
			if ok {
				a.openFile(path)
			}
		}
	case "folder.serve":
		if args.ID == "" {
			return func() { a.pickAndServeFolder() }
		}
		return nil
	case "folder.relink":
		f, ok := folder()
		if !ok {
			return nil
		}
		return func() { a.grantRelink(f.ID) }
	case "folder.setUpTeam":
		f, ok := folder()
		if !ok {
			return nil
		}
		return func() { a.grantTeamFolder(f.ID, args.Existing) }
	case "app.install":
		if !snap.Host.AppsAvailable {
			return nil
		}
		return func() {
			path, ok, err := a.selectFileInFolder(a.workspacePickFolder(), appcore.TextInstallAppPicker)
			if err != nil {
				a.grantDialogFailed(typ, err)
				return
			}
			if ok {
				a.runGrant("app.install", map[string]any{"path": path})
			}
		}
	case "app.locate":
		app, ok := installedApp()
		if !snap.Host.AppsAvailable || !ok {
			return nil
		}
		return func() {
			path, ok, err := a.selectFileToOpen()
			if err != nil {
				a.grantDialogFailed(typ, err)
				return
			}
			if ok {
				a.runGrant("app.locate", map[string]any{"id": app.ID, "path": path})
			}
		}
	case "aiEdit.setCustom":
		return a.confirmedGrant(typ, raw, fmt.Sprintf(appcore.TextGrantCustomCommand, strings.TrimSpace(args.Command)), appcore.TextGrantCustomCommandYes)
	case "apps.setDanger":
		if args.On == nil || !*args.On {
			return nil
		}
		return a.confirmedGrant(typ, raw, appcore.TextGrantDangerOn, appcore.TextGrantDangerOnYes)
	case "sync.connect":
		return a.grantConnect
	}
	return nil
}

// confirmedGrant asks one yes or no question and runs the action on yes.
func (a *app) confirmedGrant(typ string, raw map[string]any, message, affirmative string) func() {
	return func() {
		ok, err := a.confirmTrayChange(appcore.TextGrantTitle, message, affirmative)
		if err != nil {
			a.grantDialogFailed(typ, err)
			return
		}
		if ok {
			a.runGrant(typ, raw)
		}
	}
}

// grantRelink is folder.relink: the person picks where the folder is now. A
// folder that only moved needs nothing more. Anything the host would warn about
// (a different folder, one of the person's main folders) is shown in the host's
// words, and only a yes there acknowledges it.
func (a *app) grantRelink(folderID string) {
	const typ = "folder.relink"
	path, ok, err := a.selectFolder(appcore.TextGrantRelinkPick)
	if err != nil {
		a.grantDialogFailed(typ, err)
		return
	}
	if !ok {
		return
	}
	preview, refusal := a.folderRelinkPreview(folderID, path)
	if refusal != nil {
		a.grantRefused(typ, refusal)
		return
	}
	codes := []string{}
	if len(preview.Warnings) > 0 {
		texts := make([]string, 0, len(preview.Warnings))
		for _, warning := range preview.Warnings {
			codes = append(codes, warning.Code)
			texts = append(texts, warning.Text)
		}
		yes, err := a.confirmTrayChange(appcore.TextGrantTitle, fmt.Sprintf(appcore.TextGrantRelinkWarn, preview.Path, strings.Join(texts, "\n\n")), appcore.TextGrantRelinkYes)
		if err != nil {
			a.grantDialogFailed(typ, err)
			return
		}
		if !yes {
			return
		}
	}
	a.runGrant(typ, map[string]any{"id": folderID, "path": path, "acknowledged": codes})
}

// grantTeamFolder is folder.setUpTeam: the person picks the folder on this
// computer. Syncing into a folder that already has files is answered with what
// it would do, and only a yes to that confirms it.
func (a *app) grantTeamFolder(folderID string, existing bool) {
	const typ = "folder.setUpTeam"
	path, ok, err := a.selectFolder(appcore.ForSystem(appcore.TextGrantTeamPick, runtime.GOOS))
	if err != nil {
		a.grantDialogFailed(typ, err)
		return
	}
	if !ok {
		return
	}
	args := map[string]any{"id": folderID, "path": path, "existing": existing}
	refusal := a.trayDo(typ, args)
	if refusal != nil && refusal.Code == appcore.RefuseConfirmNeeded && refusal.Counts != nil {
		counts := refusal.Counts
		yes, err := a.confirmTrayChange(appcore.TextGrantTitle, fmt.Sprintf(appcore.TextGrantSyncExisting, path, counts.ToUpload, counts.ToDownload, counts.Differ), appcore.TextGrantSyncYes)
		if err != nil {
			a.grantDialogFailed(typ, err)
			return
		}
		if !yes {
			return
		}
		args["confirmed"] = true
		refusal = a.trayDo(typ, args)
	}
	a.grantRefused(typ, refusal)
}

// grantConnect is sync.connect: the person says which server and then types its
// key, both in the host's own dialogs, so no page ever decides where a key goes.
func (a *app) grantConnect() {
	const typ = "sync.connect"
	current := strings.TrimPrefix(a.connectedSyncServer(), "https://")
	if current == "" {
		current = hyperclayServerName
	}
	typed, ok, err := a.promptText(appcore.TextGrantConnectTitle, appcore.TextGrantConnectServer, current)
	if err != nil {
		a.grantDialogFailed(typ, err)
		return
	}
	if !ok {
		return
	}
	server, refusal := parseSyncServer(typed)
	if refusal != nil {
		a.grantRefused(typ, refusal)
		return
	}
	message := appcore.TextGrantConnectMessage
	if server != "" {
		message = fmt.Sprintf(appcore.TextGrantConnectMessageServer, syncServerName(server))
	}
	key, ok, err := a.promptSecret(appcore.TextGrantConnectTitle, message)
	if err != nil {
		a.grantDialogFailed(typ, err)
		return
	}
	if key = strings.TrimSpace(key); ok && key != "" {
		a.runGrant(typ, map[string]any{"key": key, "server": server})
	}
}

// customCommand splits a custom AI command and finds its program. A page's
// request is checked with it before its question, and the effect checks again
// when it runs.
func customCommand(command string) ([]string, *appcore.Refusal) {
	argv, err := aiedit.SplitCommand(command)
	if err != nil || len(argv) == 0 {
		return nil, &appcore.Refusal{Code: appcore.RefuseCommandInvalid, Field: "command"}
	}
	if err := aiedit.Find(argv[0]); err != nil {
		return nil, &appcore.Refusal{Code: appcore.RefuseCommandNotFound, Field: "command", OtherName: argv[0]}
	}
	return argv, nil
}

// runGrant runs a grant the person has just approved, as a tray action.
func (a *app) runGrant(typ string, args map[string]any) {
	a.grantRefused(typ, a.trayDo(typ, args))
}

// grantRefused tells the person when an approved grant was refused: the page
// that asked hears nothing more than the snapshot.
func (a *app) grantRefused(typ string, refusal *appcore.Refusal) {
	if refusal == nil {
		return
	}
	a.rt.logger.Printf("Grant %s from the dashboard was refused: %s", typ, refusal.Code)
	_ = a.notifyUser(appcore.TextGrantTitle, appcore.RefusalMessage(refusal))
}

func (a *app) grantDialogFailed(typ string, err error) {
	a.rt.logger.Printf("Could not show the dialog for %s: %v", typ, err)
}

// selectFileToOpen shows the file picker through the runtime seam.
func (a *app) selectFileToOpen() (string, bool, error) {
	return a.selectFileWith(appcore.TextGrantOpenPick)
}

// selectFileWith shows the file picker with prompt through the runtime seam.
func (a *app) selectFileWith(prompt string) (string, bool, error) {
	if a.rt.selectFile != nil {
		return a.rt.selectFile(prompt)
	}
	return platform.ChooseFile(prompt, "")
}

// selectFileInFolder picks a file, starting in folder when it is not empty.
func (a *app) selectFileInFolder(folder, prompt string) (string, bool, error) {
	if a.rt.selectFile != nil {
		return a.rt.selectFile(prompt)
	}
	return platform.ChooseFile(prompt, folder)
}

// workspacePickFolder is the starter workspace folder while it is there.
func (a *app) workspacePickFolder() string {
	dir := filepath.Join(a.appDataDir(), "workspace")
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return ""
	}
	return dir
}

// promptText asks for a value the person sees as they type, through the runtime seam.
func (a *app) promptText(title, message, initial string) (string, bool, error) {
	if a.rt.promptText != nil {
		return a.rt.promptText(title, message, initial)
	}
	return a.dialogs().promptText(title, message, initial)
}

// promptSecret asks for a value the screen must not show, through the runtime seam.
func (a *app) promptSecret(title, message string) (string, bool, error) {
	if a.rt.promptSecret != nil {
		return a.rt.promptSecret(title, message)
	}
	return a.dialogs().promptSecret(title, message)
}

// nativeDashboardSnapshot is the snapshot a dashboard page reads on a host
// that confirms grants with its own dialogs: only the grants with no dialog
// read false.
func nativeDashboardSnapshot(s appcore.Snapshot) appcore.Snapshot {
	can := make(map[string]bool, len(s.Host.Can))
	for typ, ok := range s.Host.Can {
		can[typ] = ok && (appcore.ActionClasses[typ] != appcore.ClassGrant || grantOffered(typ) || dashboardDirectOffered(typ, s))
	}
	s.Host.Can = can
	return s
}

func dashboardDirectOffered(typ string, s appcore.Snapshot) bool {
	if _, ok := directGrantFields[typ]; !ok {
		return false
	}
	return !appGrant(typ) || s.Host.AppsAvailable
}

func grantOffered(typ string) bool {
	_, ok := grantFields[typ]
	return ok
}
