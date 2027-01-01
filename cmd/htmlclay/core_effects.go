package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/browser"
	"github.com/panphora/htmlclay/internal/config"
	"github.com/panphora/htmlclay/internal/downloadpage"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/pagename"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/recents"
	"github.com/panphora/htmlclay/internal/session"
	"github.com/panphora/htmlclay/internal/shellapi"
	"github.com/panphora/htmlclay/internal/tray"
	"github.com/panphora/htmlclay/internal/versions"
)

// implementedActions is every action type runEffect has a case for. The snapshot
// reports it as host.can; TestImplementedActionsMatchRunEffect keeps the two equal.
var implementedActions = []string{
	"aiEdit.setCustom",
	"aiEdit.setEffort",
	"aiEdit.setModel",
	"agent.unlink",
	"agent.unlinkAll",
	"app.allowAsking",
	"app.clearActivity",
	"app.locate",
	"app.new",
	"app.newStop",
	"app.open",
	"app.openRecoveredChanges",
	"app.openSettings",
	"app.rename",
	"app.removeFolder",
	"app.removeCommand",
	"app.reveal",
	"app.revealFile",
	"app.revokeAll",
	"app.revokePower",
	"app.unfollow",
	"app.claimFile",
	"app.install",
	"app.setAskAI",
	"app.setShared",
	"apps.setDanger",
	"app.stop",
	"app.stopService",
	"app.restartService",
	"serviceGrant.remove",
	"app.uninstall",
	"app.revealLog",
	"dashboard.open",
	"document.download",
	"document.export",
	"document.forget",
	"document.open",
	"document.recover",
	"document.reveal",
	"document.versions",
	"fileTypes.makeDefault",
	"fileTypes.setHTMLOpenWith",
	"fileTypes.stopOpening",
	"file.open",
	"folder.copyAddress",
	"folder.merge",
	"folder.relink",
	"folder.reveal",
	"folder.serve",
	"folder.setRemoteSend",
	"folder.setRemotePasskey",
	"folder.setShared",
	"folder.setSynced",
	"folder.setUpTeam",
	"folder.stopServing",
	"folder.stopTrusting",
	"folder.trust",
	"host.quit",
	"host.setPort",
	"offline.clear",
	"page.revoke",
	"prefs.set",
	"program.askAgain",
	"program.removeAccess",
	"program.removeAllAccess",
	"readAccess.remove",
	"request.answer",
	"request.show",
	"service.restart",
	"sync.connect",
	"sync.disconnect",
	"sync.setPaused",
	"sync.revealLog",
	"update.check",
	"update.start",
	"update.prepared",
	"conflict.resolve",
	"folder.resolveRemoval",
	"move.quitLocal",
	"move.start",
	"waiting.markSeen",
}

// implemented lists the actions this host runs now: request.answer is answered
// by the Mac app's window, so only a host the Mac app started offers it.
func (a *app) implemented() []string {
	out := make([]string, 0, len(implementedActions))
	for _, typ := range implementedActions {
		if htmlfileapps.Available() && strings.HasPrefix(typ, "program.") && !appcore.KeptProgramActions[typ] {
			continue
		}
		if typ == "request.answer" && !a.shell && !(a.nativeGrants && htmlfileapps.Available()) {
			continue
		}
		if typ == "document.download" && !downloadpage.Offered() {
			continue
		}
		if typ == "document.recover" && !a.shell {
			continue
		}
		if typ == "app.openSettings" && !a.shell {
			continue
		}
		if (typ == "app.open" || typ == "app.reveal" || typ == "app.revealFile" || typ == "app.rename" || typ == "app.uninstall" || typ == "app.locate" ||
			typ == "app.removeFolder" || typ == "app.removeCommand" || typ == "app.revokeAll" || typ == "app.allowAsking" || typ == "app.setAskAI" || typ == "app.setShared" || typ == "app.clearActivity" ||
			typ == "app.new" || typ == "app.newStop" ||
			typ == "app.revokePower" || typ == "app.unfollow" || typ == "app.claimFile" || typ == "app.install" ||
			typ == "app.stopService" || typ == "app.restartService") && a.htmlFileApps == nil {
			continue
		}
		// The Mac app checks for updates through Sparkle; only it reports what
		// Sparkle downloaded, and the host passes Update on to it.
		if (typ == "update.check" && a.shell) || (typ == "update.prepared" && !a.shell) {
			continue
		}
		// The Mac app reads and sets its own file types.
		if (typ == "fileTypes.makeDefault" || typ == "fileTypes.stopOpening" || typ == "fileTypes.setHTMLOpenWith") && !a.managesFileTypes() {
			continue
		}
		out = append(out, typ)
	}
	return out
}

// revealPath shows a folder in the file manager through the runtime seam, so a
// test reads what would be revealed instead of opening a Finder window.
func (a *app) revealPath(path string) error {
	if a.rt.reveal != nil {
		return a.rt.reveal(path)
	}
	return browser.Reveal(path)
}

// runEffect runs one effect with the code the app already has for that change.
// An effect whose code is not here yet answers not-yet.
func (a *app) runEffect(ctx context.Context, e appcore.Effect) *appcore.Refusal {
	switch e.Type {
	case "folder.trust":
		refusal := a.trustFromAction(e)
		if refusal == nil && e.Shared {
			a.turnOnShared(e.Path)
		}
		return refusal
	case "folder.relink":
		return a.relinkFolder(e)
	case "folder.merge":
		return a.mergeFolder(e)
	case "folder.stopTrusting":
		return a.stopTrustingFolder(e)
	case "folder.serve":
		_, refusal, err := a.serveFolderNamed(e.Path, e.Name)
		if refusal != nil {
			return refusal
		}
		if err != nil {
			a.rt.logger.Printf("Could not serve folder %s: %v", e.Path, err)
			return &appcore.Refusal{Code: appcore.RefuseFailed}
		}
		if e.Shared {
			a.turnOnShared(e.Path)
		}
		return nil
	case "folder.setShared":
		return a.setFolderShared(e)
	case "folder.setRemoteSend":
		return a.setFolderRemoteSend(e)
	case "folder.setRemotePasskey":
		return a.setRemotePasskey(e)
	case "folder.setUpTeam":
		return a.setUpSyncFolder(e)
	case "folder.setSynced":
		return a.setFolderSynced(e.FolderID, e.On)
	case "folder.stopServing":
		if err := a.stopServing(e.FolderID); err != nil {
			var unsaved errUnsavedEdits
			if errors.As(err, &unsaved) {
				return &appcore.Refusal{Code: appcore.RefuseUnsavedEdits, SubjectID: e.FolderID, Documents: unsaved.Names}
			}
			a.rt.logger.Printf("Could not stop serving folder %s: %v", e.FolderID, err)
			return &appcore.Refusal{Code: appcore.RefuseFailed}
		}
		return nil
	case "service.restart":
		a.service.restart()
		return nil
	case "app.stopService":
		if err := a.stopHeadlessService(e.DocumentID); err != nil {
			a.rt.logger.Printf("Could not stop service %s: %v", e.DocumentID, err)
			return &appcore.Refusal{Code: appcore.RefuseAppFailed, SubjectID: e.DocumentID}
		}
		a.changed()
		return nil
	case "app.restartService":
		if err := a.restartHeadlessService(e.DocumentID); err != nil {
			a.rt.logger.Printf("Could not restart service %s: %v", e.DocumentID, err)
			refusal := appRefusal(err)
			refusal.SubjectID = e.DocumentID
			return refusal
		}
		a.changed()
		return nil
	case "serviceGrant.remove":
		return a.removeServiceGrant(e.DocumentID)
	case "sync.connect":
		return a.connectSync(ctx, e)
	case "move.start":
		return a.startMove(e)
	case "move.quitLocal":
		return a.quitLocal()
	case "sync.disconnect":
		return a.disconnectSync()
	case "sync.setPaused":
		return a.setSyncPaused(e.On)
	case "offline.clear":
		return a.clearOfflineCopies()
	case "app.revealLog":
		path := a.appLogPath()
		if _, err := os.Stat(path); err != nil {
			path = a.rt.configDir
		}
		if err := a.revealPath(path); err != nil {
			a.rt.logger.Printf("Could not show the app log: %v", err)
			return &appcore.Refusal{Code: appcore.RefuseFailed}
		}
		return nil
	case "sync.revealLog":
		// The service's sync engine writes its logs here (service/sync.cjs logsDir,
		// the engine's logger adds sync/); made first so Finder has a folder to show.
		dir := a.syncLogDir()
		if err := os.MkdirAll(dir, 0o700); err != nil {
			a.rt.logger.Printf("Could not make the sync log folder: %v", err)
			return &appcore.Refusal{Code: appcore.RefuseFailed}
		}
		if err := a.revealPath(dir); err != nil {
			a.rt.logger.Printf("Could not show the sync log folder: %v", err)
			return &appcore.Refusal{Code: appcore.RefuseFailed}
		}
		return nil
	case "fileTypes.makeDefault", "fileTypes.stopOpening", "fileTypes.setHTMLOpenWith":
		return a.runFileTypeEffect(e)
	case "host.setPort":
		return a.setPort(ctx, e.Port, e.Confirmed)
	case "app.new":
		return a.startNewApp(e.Prompt, e.Path)
	case "app.install":
		return a.installAppEffect(e.Path)
	case "app.newStop":
		a.stopNewApp()
		return nil
	case "update.check":
		return a.checkForUpdates()
	case "update.start":
		return a.startUpdate()
	case "update.prepared":
		a.setSparklePrepared(e.Version)
		return nil
	case "conflict.resolve":
		return a.resolveConflict(e)
	case "folder.resolveRemoval":
		return a.resolveRemoval(e)
	case "host.quit":
		if !e.Force {
			// The same lines the tray's own Exit asks with, including the one
			// for a service that did not answer.
			if lines, saved := a.unsavedBeforeQuit(); !saved {
				return &appcore.Refusal{Code: appcore.RefuseQuitUnsaved, Documents: lines}
			}
		}
		if !a.noTray {
			// As the tray's Exit does: the tray takes its icon away, then runs
			// the shutdown, so no dead icon stays in the notification area.
			tray.Quit()
			return nil
		}
		go func() {
			a.shutdown()
			os.Exit(0)
		}()
		return nil
	case "folder.reveal":
		path := a.folderPath(e.FolderID)
		if path == "" {
			return &appcore.Refusal{Code: appcore.RefuseNoSuchFolder, SubjectID: e.FolderID}
		}
		if err := a.revealPath(path); err != nil {
			a.rt.logger.Printf("Could not show folder %s: %v", path, err)
			return &appcore.Refusal{Code: appcore.RefuseFailed}
		}
		return nil
	case "folder.copyAddress":
		if err := a.copyServedAddressText(e.FolderID); err != nil {
			a.rt.logger.Printf("Could not copy the address of folder %s: %v", e.FolderID, err)
			return &appcore.Refusal{Code: appcore.RefuseFailed}
		}
		return nil
	case "prefs.set":
		return a.setPreference(e)
	case "apps.setDanger":
		return a.setDangerApps(e.On)
	case "waiting.markSeen":
		a.core.mu.Lock()
		if a.core.seen == nil {
			a.core.seen = map[string]bool{}
		}
		for _, id := range e.IDs {
			a.core.seen[id] = true
		}
		a.core.mu.Unlock()
		return nil
	case "app.openRecoveredChanges":
		a.openKeptPage()
		return nil
	case "app.openSettings":
		if !a.shell {
			return &appcore.Refusal{Code: appcore.RefuseNotOnThisSystem}
		}
		if !a.rt.notices.deliver(shellapi.Notice{Type: shellapi.FrameOpenSettings, Detail: e.Pane}) {
			return &appcore.Refusal{Code: appcore.RefuseFailed}
		}
		return nil
	case "aiEdit.setModel":
		return a.setAIEditModel(e)
	case "aiEdit.setEffort":
		return a.setAIEditEffort(e)
	case "aiEdit.setCustom":
		return a.setAIEditCustom(e)
	case "dashboard.open":
		if a.dashboard == nil {
			return &appcore.Refusal{Code: appcore.RefuseNotYet}
		}
		entry, err := a.dashboard.EntryURL(e.Route)
		if err != nil {
			return &appcore.Refusal{Code: appcore.RefuseBadArguments}
		}
		a.launchBrowser(entry)
		return nil
	case "app.open", "app.reveal", "app.revealFile", "app.rename", "app.uninstall", "app.locate",
		"app.removeFolder", "app.removeCommand", "app.revokeAll", "app.stop", "app.allowAsking", "app.setAskAI", "app.setShared", "app.clearActivity",
		"app.revokePower", "app.unfollow", "app.claimFile":
		return a.runAppEffect(e)
	case "page.revoke":
		if err := a.pageCommands().revoke(e.DocumentID); err != nil {
			a.rt.logger.Printf("Could not remove a page's command answer: %v", err)
			return &appcore.Refusal{Code: appcore.RefuseAppFailed}
		}
		return nil
	case "agent.unlink":
		if _, err := a.sessionBindings().Delete(e.DocumentID); err != nil {
			a.rt.logger.Printf("Could not clear an agent session link: %v", err)
			return &appcore.Refusal{Code: appcore.RefuseAppFailed}
		}
		a.changed()
		return nil
	case "agent.unlinkAll":
		for _, row := range a.sessionBindings().List() {
			if _, err := a.sessionBindings().Delete(row.ID); err != nil {
				a.rt.logger.Printf("Could not clear an agent session link: %v", err)
				return &appcore.Refusal{Code: appcore.RefuseAppFailed}
			}
		}
		a.changed()
		return nil
	case "document.open":
		for _, doc := range a.facts().Documents {
			if doc.ID != e.DocumentID {
				continue
			}
			// An installed app's file opens as the app, the way a double-click
			// in the file manager opens it. A missing file keeps its own answer.
			if r, ok := a.windowedAppFor(doc.Path); ok && !doc.FileMissing {
				if err := a.openApp(r); err != nil {
					a.rt.logger.Printf("Could not open %s: %v", r.LauncherPath, err)
					refusal := appRefusal(err)
					refusal.SubjectID = doc.ID
					return refusal
				}
				a.noteOpen(doc.Path, recents.HowFile, true)
				return nil
			}
			if !doc.OpenNow {
				// A row that is not open resolves its path from the record and
				// nowhere else, then runs what file.open runs, with its refusals.
				return a.openPath(doc.Path)
			}
			if doc.URL == "" {
				return &appcore.Refusal{Code: appcore.RefuseNotYet, SubjectID: doc.ID}
			}
			a.noteOpen(doc.Path, recents.HowFile, true)
			a.launchBrowser(doc.URL)
			return nil
		}
		return &appcore.Refusal{Code: appcore.RefuseNoSuchDocument, SubjectID: e.DocumentID}
	case "document.recover":
		return a.recoverDocument(e)
	case "document.forget":
		return a.forgetRecent(e.DocumentID)
	case "document.download":
		for _, doc := range a.facts().Documents {
			if doc.ID != e.DocumentID {
				continue
			}
			target, refusal := a.documentURL(doc.Path)
			if refusal != nil {
				return refusal
			}
			address, err := downloadpage.Address(target)
			if err != nil {
				return &appcore.Refusal{Code: appcore.RefuseFailed}
			}
			a.launchBrowser(address)
			return nil
		}
		return &appcore.Refusal{Code: appcore.RefuseNoSuchDocument, SubjectID: e.DocumentID}
	case "document.export":
		for _, doc := range a.facts().Documents {
			if doc.ID != e.DocumentID {
				continue
			}
			if err := a.exportForPage(doc.Path); err != nil {
				a.rt.logger.Printf("Could not export %s: %v", doc.Path, err)
				return &appcore.Refusal{Code: appcore.RefuseFailed}
			}
			return nil
		}
		return &appcore.Refusal{Code: appcore.RefuseNoSuchDocument, SubjectID: e.DocumentID}
	case "document.versions":
		for _, doc := range a.facts().Documents {
			if doc.ID != e.DocumentID {
				continue
			}
			route, refusal := a.versionsRoute(doc)
			if refusal != nil {
				return refusal
			}
			if a.dashboard == nil {
				return &appcore.Refusal{Code: appcore.RefuseNotYet}
			}
			entry, err := a.dashboard.EntryURL(route)
			if err != nil {
				return &appcore.Refusal{Code: appcore.RefuseBadArguments}
			}
			a.launchBrowser(entry)
			return nil
		}
		return &appcore.Refusal{Code: appcore.RefuseNoSuchDocument, SubjectID: e.DocumentID}
	case "document.reveal":
		for _, doc := range a.facts().Documents {
			if doc.ID != e.DocumentID {
				continue
			}
			if err := a.revealPath(doc.Path); err != nil {
				a.rt.logger.Printf("Could not show document %s: %v", doc.Path, err)
				return &appcore.Refusal{Code: appcore.RefuseFailed}
			}
			return nil
		}
		return &appcore.Refusal{Code: appcore.RefuseNoSuchDocument, SubjectID: e.DocumentID}
	case "file.open":
		if a.openInstalledApp(e.Path) {
			return nil
		}
		return a.openPath(e.Path)
	case "request.answer":
		return a.answerRequest(e)
	case "request.show":
		return a.showRequest(e)
	case "program.askAgain":
		return a.askProgramAgain(e)
	case "readAccess.remove":
		return a.removeReadAccess(e)
	case "program.removeAccess", "program.removeAllAccess":
		return a.removeProgramAccess(e)
	}
	return &appcore.Refusal{Code: appcore.RefuseNotYet}
}

// recoverDocument runs document.recover: the newest kept version of a loose
// document whose file is gone is written to a new file, never over an existing
// one, and the document's history and record follow it there.
func (a *app) recoverDocument(e appcore.Effect) *appcore.Refusal {
	store := a.recentsStore()
	if store == nil {
		return &appcore.Refusal{Code: appcore.RefuseNoSuchDocument, SubjectID: e.DocumentID}
	}
	entry, ok := store.Find(e.DocumentID)
	if !ok {
		return &appcore.Refusal{Code: appcore.RefuseNoSuchDocument, SubjectID: e.DocumentID}
	}
	if info, err := os.Stat(entry.Path); err == nil {
		if info.Mode().IsRegular() {
			return &appcore.Refusal{Code: appcore.RefuseNotAllowedNow, SubjectID: e.DocumentID}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		a.rt.logger.Printf("Could not check the recovered document %s: %v", entry.Path, err)
		return &appcore.Refusal{Code: appcore.RefuseFailed}
	}
	if _, _, served := servedFolderAbove(entry.Path, a.folderFacts()); served {
		return &appcore.Refusal{Code: appcore.RefuseNotAllowedNow, SubjectID: e.DocumentID}
	}

	destination := e.Path
	if !filepath.IsAbs(destination) {
		return &appcore.Refusal{Code: appcore.RefuseBadArguments, Field: "destination"}
	}
	destination = filepath.Clean(destination)
	if !pagename.Is(destination) {
		return &appcore.Refusal{Code: appcore.RefuseBadArguments, Field: "destination"}
	}
	dir, err := resolveSymlinks(filepath.Dir(destination))
	if err != nil {
		a.rt.logger.Printf("Could not resolve the folder for %s: %v", destination, err)
		return &appcore.Refusal{Code: appcore.RefuseFailed}
	}
	destination, ok = session.ContainWithinHome(a.rt.home, filepath.Join(dir, filepath.Base(destination)))
	if !ok {
		return &appcore.Refusal{Code: appcore.RefuseFileOutsideHome, Field: "destination"}
	}

	key, _, data, err := a.rt.versions.Newest(entry.Path)
	if err != nil {
		if errors.Is(err, versions.ErrNoHistory) || errors.Is(err, fs.ErrNotExist) {
			return &appcore.Refusal{Code: appcore.RefuseNotAllowedNow, SubjectID: e.DocumentID}
		}
		a.rt.logger.Printf("Could not read the newest version of %s: %v", entry.Path, err)
		return &appcore.Refusal{Code: appcore.RefuseFailed}
	}

	file, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return &appcore.Refusal{Code: appcore.RefuseDestinationExists, Field: "destination"}
		}
		a.rt.logger.Printf("Could not create the recovered file %s: %v", destination, err)
		return &appcore.Refusal{Code: appcore.RefuseFailed}
	}
	_, writeErr := file.Write(data)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if closeErr := file.Close(); writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		os.Remove(destination)
		a.rt.logger.Printf("Could not write the recovered file %s: %v", destination, writeErr)
		return &appcore.Refusal{Code: appcore.RefuseFailed}
	}

	if err := a.rt.versions.RebindTo(key, data, destination); err != nil {
		os.Remove(destination)
		a.rt.logger.Printf("Could not move the history of %s to %s: %v", entry.Path, destination, err)
		return &appcore.Refusal{Code: appcore.RefuseFailed}
	}
	if err := store.Rebind(entry.Path, destination); err != nil {
		if moved := versions.Key(destination, data); moved != key {
			if backErr := a.rt.versions.RebindTo(moved, data, entry.Path); backErr != nil {
				a.rt.logger.Printf("Could not move the history of %s back: %v", destination, backErr)
			}
		}
		os.Remove(destination)
		a.rt.logger.Printf("Could not record the recovered document at %s: %v", destination, err)
		return &appcore.Refusal{Code: appcore.RefuseFailed}
	}

	return a.openPath(destination)
}

// askProgramAgain runs program.askAgain for the unknown HTML file warning: the
// person asks a file they refused to ask again the next time they use it. The
// action grants nothing by itself; the answer does.
func (a *app) askProgramAgain(e appcore.Effect) *appcore.Refusal {
	if e.ProgramID != appcore.DocumentTrustProgram {
		return &appcore.Refusal{Code: appcore.RefuseNoSuchProgram, SubjectID: e.ProgramID}
	}
	return a.askDocumentAgainEffect(e)
}

// removeProgramAccess runs program.removeAccess for one HTML file and
// program.removeAllAccess for every HTML file that has AI editing.
func (a *app) removeProgramAccess(e appcore.Effect) *appcore.Refusal {
	if e.Type != "program.removeAllAccess" && e.DocumentID == "" {
		return &appcore.Refusal{Code: appcore.RefuseBadArguments, Field: "documentID"}
	}
	if e.ProgramID == aiEditProgramID {
		return a.removeAIEditAccess(e)
	}
	return &appcore.Refusal{Code: appcore.RefuseNoSuchProgram, SubjectID: e.ProgramID}
}

// folderPath answers the path the facts give a folder id, or "".
func (a *app) folderPath(id string) string {
	if ff, ok := a.folderFactByID(id); ok {
		return ff.Path
	}
	return ""
}

// folderFactByID returns the current FolderFact for id, if present.
func (a *app) folderFactByID(id string) (appcore.FolderFact, bool) {
	for _, ff := range a.facts().Folders {
		if ff.ID == id {
			return ff, true
		}
	}
	return appcore.FolderFact{}, false
}

// stopTrustingFolder cascades trust removal across synced, served, and trusted
// state: synced folders require Confirmed; served folders check open-tab and
// live-room unsaved edits before mutating anything unless Force is set; and the
// served config entry is removed (not merely set Serving=false) so LoadFrom's
// sanitizeServedFolders cannot silently re-trust it on the next launch.
func (a *app) stopTrustingFolder(e appcore.Effect) *appcore.Refusal {
	ff, ok := a.folderFactByID(e.FolderID)
	if !ok || ff.Path == "" {
		return &appcore.Refusal{Code: appcore.RefuseNoSuchFolder, SubjectID: e.FolderID}
	}
	if ff.Synced && !e.Confirmed {
		return &appcore.Refusal{Code: appcore.RefuseConfirmSyncStop, SubjectID: e.FolderID, Server: syncServerName(a.connectedSyncServer())}
	}
	sf, hasServed := a.rt.cfg.ServedFolderByID(e.FolderID)
	syncStopped := false
	if hasServed && sf.Serving {
		if !e.Force {
			if names := a.unsavedTabsUnder(sf.Path); len(names) > 0 {
				return &appcore.Refusal{Code: appcore.RefuseUnsavedEdits, SubjectID: e.FolderID, Documents: names}
			}
			kept, err := a.service.removeRoot(e.FolderID)
			if err != nil {
				a.rt.logger.Printf("The live-room service did not answer while stopping %s: %v", sf.Name, err)
			}
			if len(kept) > 0 {
				names := make([]string, 0, len(kept))
				for _, doc := range kept {
					names = append(names, doc.Name)
				}
				return &appcore.Refusal{Code: appcore.RefuseUnsavedEdits, SubjectID: e.FolderID, Documents: names}
			}
			if ff.Synced {
				if refusal := a.setFolderSynced(e.FolderID, false); refusal != nil && refusal.Code == appcore.RefuseFailed {
					return refusal
				}
				syncStopped = true
			}
			a.teardownServedMount(e.FolderID, sf.Name)
			a.rt.cfg.RemoveServedFolder(e.FolderID)
			a.saveConfig("remove served folder " + sf.Name)
			a.service.want()
		} else {
			if ff.Synced {
				if refusal := a.setFolderSynced(e.FolderID, false); refusal != nil && refusal.Code == appcore.RefuseFailed {
					return refusal
				}
				syncStopped = true
			}
			a.teardownServedMount(e.FolderID, sf.Name)
			a.unsaved.forgetUnder(sf.Path)
			a.rt.cfg.RemoveServedFolder(e.FolderID)
			a.saveConfig("remove served folder " + sf.Name)
			kept, err := a.service.removeRoot(e.FolderID)
			if err != nil {
				a.rt.logger.Printf("The live-room service did not answer while force-stopping %s: %v", sf.Name, err)
			}
			if len(kept) > 0 {
				a.service.restart()
			} else {
				a.service.want()
			}
		}
	}
	if ff.Synced && !syncStopped {
		if refusal := a.setFolderSynced(e.FolderID, false); refusal != nil && refusal.Code == appcore.RefuseFailed {
			return refusal
		}
	}
	if _, stillServed := a.rt.cfg.ServedFolderByID(e.FolderID); stillServed {
		a.rt.cfg.RemoveServedFolder(e.FolderID)
		a.saveConfig("remove served folder " + sf.Name)
	}
	if err := a.untrustFolder(ff.Path); err != nil {
		a.rt.logger.Printf("Could not stop trusting folder %s: %v", ff.Path, err)
		return &appcore.Refusal{Code: appcore.RefuseFailed}
	}
	a.keepSyncOff(e.FolderID)
	return nil
}

// setPreference applies a prefs.set effect.
func (a *app) setPreference(e appcore.Effect) *appcore.Refusal {
	switch e.Key {
	case "aiEditing":
		var on bool
		if json.Unmarshal(e.Value, &on) != nil {
			return &appcore.Refusal{Code: appcore.RefuseBadArguments, Field: "value"}
		}
		a.rt.cfg.SetAIEditEnabled(on)
		a.saveConfig("preference aiEditing")
		if !on {
			a.cancelAIEdits()
		}
		return nil
	case "htmlFileApps":
		var on bool
		if json.Unmarshal(e.Value, &on) != nil {
			return &appcore.Refusal{Code: appcore.RefuseBadArguments, Field: "value"}
		}
		a.rt.cfg.SetHTMLFileAppsEnabled(on)
		a.saveConfig("preference htmlFileApps")
		if on {
			a.resumeHTMLFileApps()
		} else {
			go a.pauseHTMLFileApps()
		}
		return nil
	case "aiReadApps":
		var on bool
		if json.Unmarshal(e.Value, &on) != nil {
			return &appcore.Refusal{Code: appcore.RefuseBadArguments, Field: "value"}
		}
		a.rt.cfg.SetAIReadAppsEnabled(on)
		a.saveConfig("preference aiReadApps")
		if !on {
			a.registry().StopAdvice()
			a.changed()
		}
		return nil
	case "agentSessions":
		var on bool
		if json.Unmarshal(e.Value, &on) != nil {
			return &appcore.Refusal{Code: appcore.RefuseBadArguments, Field: "value"}
		}
		a.rt.cfg.SetAgentSessionsEnabled(on)
		a.saveConfig("preference agentSessions")
		a.changed()
		go a.sendSyncWanted()
		return nil
	case "programsRetiredNotice":
		var dismissed bool
		if json.Unmarshal(e.Value, &dismissed) != nil {
			return &appcore.Refusal{Code: appcore.RefuseBadArguments, Field: "value"}
		}
		a.rt.cfg.SetProgramsRetiredNotice(dismissed)
		a.saveConfig("preference programsRetiredNotice")
		return nil
	case "servicesRetiredNotice":
		var dismissed bool
		if json.Unmarshal(e.Value, &dismissed) != nil {
			return &appcore.Refusal{Code: appcore.RefuseBadArguments, Field: "value"}
		}
		a.rt.cfg.SetServicesRetiredNotice(dismissed)
		a.saveConfig("preference servicesRetiredNotice")
		return nil
	case "appearance":
		var v string
		if json.Unmarshal(e.Value, &v) != nil {
			return &appcore.Refusal{Code: appcore.RefuseBadArguments, Field: "value"}
		}
		a.rt.cfg.SetAppearance(v)
		a.saveConfig("preference appearance")
		return nil
	case "openAtLogin":
		var on bool
		if json.Unmarshal(e.Value, &on) != nil {
			return &appcore.Refusal{Code: appcore.RefuseBadArguments, Field: "value"}
		}
		// The Mac app owns the login item (CR-5): a host it started, or any host inside
		// its bundle, records the choice and the app's reconciler applies it.
		if _, mac := bundledMacHost(); a.shell || mac {
			a.rt.cfg.SetStartOnLogin(on)
			a.saveConfig("preference openAtLogin")
			return nil
		}
		if err := a.setLoginItem(on); err != nil {
			a.rt.logger.Printf("Could not set Start on Login: %v", err)
			return &appcore.Refusal{Code: appcore.RefuseFailed}
		}
		return nil
	case "autoUpdate":
		var on bool
		if json.Unmarshal(e.Value, &on) != nil {
			return &appcore.Refusal{Code: appcore.RefuseBadArguments, Field: "value"}
		}
		return a.setAutoUpdate(on)
	case "offlineCopies":
		var on bool
		if json.Unmarshal(e.Value, &on) != nil {
			return &appcore.Refusal{Code: appcore.RefuseBadArguments, Field: "value"}
		}
		a.rt.cfg.SetOfflineCopies(on)
		a.saveConfig("preference offlineCopies")
		// Switching off deletes the copies: that is what a person turning off a
		// feature that keeps third-party files on their computer expects.
		if !on {
			return a.clearOfflineCopies()
		}
		if a.warmer != nil {
			a.warmer.Reset()
		}
		return nil
	case "offlinePolicy":
		var v appcore.OfflinePolicy
		if json.Unmarshal(e.Value, &v) != nil {
			return &appcore.Refusal{Code: appcore.RefuseBadArguments, Field: "value"}
		}
		if v.Mode != appcore.OfflineModeDefault && v.Mode != appcore.OfflineModeFull {
			return &appcore.Refusal{Code: appcore.RefuseBadArguments, Field: "value"}
		}
		if v.Space != appcore.OfflineSpace500 && v.Space != appcore.OfflineSpace2 && v.Space != appcore.OfflineSpace10 {
			return &appcore.Refusal{Code: appcore.RefuseBadArguments, Field: "value"}
		}
		if v.LimitMB != 0 && (v.LimitMB < 50 || v.LimitMB > 1<<24) {
			return &appcore.Refusal{Code: appcore.RefuseBadArguments, Field: "value"}
		}
		settings := config.OfflineSettings{
			Mode:    v.Mode,
			Space:   v.Space,
			Limited: v.Limited,
			Images:  v.Images,
			Video:   v.Video,
			Audio:   v.Audio,
			LimitMB: v.LimitMB,
		}
		a.rt.cfg.SetOfflineSettings(settings)
		a.saveConfig("preference offlinePolicy")
		if a.rt.mirror != nil {
			a.rt.mirror.Store.SetPolicy(offlinePolicy(settings))
		}
		if a.warmer != nil {
			a.warmer.Reset()
		}
		return nil
	case "useName", "yourName":
		profile := a.rt.cfg.ProfileState()
		switch e.Key {
		case "useName":
			if json.Unmarshal(e.Value, &profile.Enabled) != nil {
				return &appcore.Refusal{Code: appcore.RefuseBadArguments, Field: "value"}
			}
			// The tray mints the id when sharing is first turned on; the Mac app's
			// switch needs the same, or turning it on is refused for a missing id.
			if profile.Enabled && !config.ValidProfileID(profile.ID) {
				id, err := config.NewProfileID()
				if err != nil {
					return &appcore.Refusal{Code: appcore.RefuseFailed}
				}
				profile.ID = id
			}
		case "yourName":
			if json.Unmarshal(e.Value, &profile.Name) != nil {
				return &appcore.Refusal{Code: appcore.RefuseBadArguments, Field: "value"}
			}
		}
		if err := a.rt.cfg.UpdateProfile(profile); err != nil {
			return &appcore.Refusal{Code: appcore.RefuseBadArguments, Field: "value"}
		}
		return nil
	case "aiEditTool":
		return a.setAIEditToolPreference(e.Value)
	}
	return &appcore.Refusal{Code: appcore.RefuseNotYet}
}

// setLoginItem records the Start on Login preference the way the tray's toggle
// does: the system login item first, then the config, and both back if the save
// fails.
func (a *app) setLoginItem(on bool) error {
	execPath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("cannot determine executable path: %w", err)
	}
	if execPath == "" {
		return fmt.Errorf("the executable path is empty")
	}
	if err := platform.SetLoginItem(on, execPath); err != nil {
		return err
	}
	previous := a.rt.cfg.StartOnLoginEnabled()
	a.rt.cfg.SetStartOnLogin(on)
	if err := a.rt.cfg.Save(); err != nil {
		a.rt.cfg.SetStartOnLogin(previous)
		if backErr := platform.SetLoginItem(previous, execPath); backErr != nil {
			a.rt.logger.Printf("Could not put the login item back: %v", backErr)
		}
		return err
	}
	return nil
}

// runAppEffect runs one of Settings' app actions against the install store.
func (a *app) runAppEffect(e appcore.Effect) *appcore.Refusal {
	if e.Type == "app.stop" && e.DocumentID == "agent-turn" {
		a.stopAgentTurn(e.Key)
		return nil
	}
	if e.Type == "app.stop" && strings.HasPrefix(e.DocumentID, "page-") {
		a.pageCommands().stop(e.DocumentID, e.Key)
		return nil
	}
	d := a.htmlFileApps
	if d == nil {
		return &appcore.Refusal{Code: appcore.RefuseAppFailed}
	}
	r, ok := d.store.Get(e.DocumentID)
	if !ok {
		return &appcore.Refusal{Code: appcore.RefuseAppFailed, SubjectID: e.DocumentID}
	}
	switch e.Type {
	case "app.open":
		if r.Windowless {
			if !fileExists(r.DocumentPath) {
				return &appcore.Refusal{Code: appcore.RefuseFileMissing, SubjectID: e.DocumentID}
			}
			return a.openPath(r.DocumentPath)
		}
		if err := a.openApp(r); err != nil {
			a.rt.logger.Printf("Could not open %s: %v", r.LauncherPath, err)
			refusal := appRefusal(err)
			refusal.SubjectID = e.DocumentID
			return refusal
		}
		return nil
	case "app.reveal":
		if healed, ok := a.healLauncher(r); ok {
			r = healed
		}
		reveal := r.LauncherPath
		if r.Windowless {
			reveal = r.DocumentPath
		}
		if err := a.revealPath(reveal); err != nil {
			a.rt.logger.Printf("Could not show %s: %v", reveal, err)
			return &appcore.Refusal{Code: appcore.RefuseAppFailed}
		}
		return nil
	case "app.revealFile":
		if err := a.revealPath(r.DocumentPath); err != nil {
			a.rt.logger.Printf("Could not show %s: %v", r.DocumentPath, err)
			return &appcore.Refusal{Code: appcore.RefuseAppFailed}
		}
		return nil
	case "app.rename":
		return appRefusal(a.renameHTMLFileApp(r.ID, e.Name))
	case "app.uninstall":
		return appRefusal(a.uninstallHTMLFileAppByID(r.ID))
	case "app.locate":
		return appRefusal(a.locateHTMLFileAppAt(r.ID, e.Path))
	case "app.removeFolder":
		return appRefusal(a.revokeGrants(r.ID, func(g htmlfileapps.Grant) bool {
			return g.Power == "files" && g.Scope == e.Root
		}, false))
	case "app.removeCommand":
		return appRefusal(a.removeAppCommand(r.ID, e.Key))
	case "app.revokeAll":
		return appRefusal(a.revokeGrants(r.ID, func(g htmlfileapps.Grant) bool {
			return g.Answer == htmlfileapps.AnswerAllow
		}, true))
	case "app.revokePower":
		return appRefusal(a.revokeGrants(r.ID, func(g htmlfileapps.Grant) bool {
			return g.Answer == htmlfileapps.AnswerAllow && g.Power == e.Key
		}, false, e.Key))
	case "app.unfollow":
		return appRefusal(a.unfollowApp(r.ID))
	case "app.claimFile":
		return appRefusal(a.claimApp(r.ID))
	case "app.setAskAI":
		return appRefusal(a.setAppAskAI(r.ID, e.On))
	case "app.setShared":
		return a.setFolderShared(appcore.Effect{Path: filepath.Dir(r.DocumentPath), Name: e.Name, On: e.On})
	case "app.allowAsking":
		return appRefusal(a.allowAppAsking(r.ID, e.Key))
	case "app.clearActivity":
		if err := htmlfileapps.ClearActivity(a.rt.configDir, r.ID); err != nil {
			a.rt.logger.Printf("Could not clear %s's activity log: %v", r.Name, err)
			return &appcore.Refusal{Code: appcore.RefuseAppFailed}
		}
		a.changed()
		return nil
	case "app.stop":
		if !a.stopRun(r.ID, e.Key) {
			return nil
		}
		return nil
	}
	return &appcore.Refusal{Code: appcore.RefuseAppFailed}
}
