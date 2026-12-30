package main

import (
	"context"
	"path/filepath"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/pagegate"
	"github.com/panphora/htmlclay/internal/session"
	"github.com/panphora/htmlclay/internal/tier"
)

type appPageGateHost struct{ a *app }

func (h appPageGateHost) CanonicalPath(path string) string { return canonicalPath(path) }

func (h appPageGateHost) InstalledAppOwner(path string) (htmlfileapps.Owner, bool) {
	rec, ok := h.a.installedAppAtPath(path)
	if !ok {
		return "", false
	}
	return rec.Owner, true
}

func (h appPageGateHost) SharedOn(path string) bool { return h.a.sharedOn(path) }

func (h appPageGateHost) DecideOwner(path string) (htmlfileapps.Owner, string, error) {
	return decideDocumentOwner(h.a.tierStore(), path)
}

// decideDocumentOwner decides ownership for browser-tab capabilities and
// session bindings: a downloaded file becomes OwnerYours once the person
// explicitly claimed it via This File Is Mine (PathTrust with Marked == true),
// while keeping its current platform mark digest so a later download replacing
// the file still invalidates stored links.
func decideDocumentOwner(store *tier.Store, path string) (htmlfileapps.Owner, string, error) {
	closed := closedPath(path)
	var seen tier.SeenRecord
	var claimed bool
	if store != nil {
		seen, _ = store.Seen(closed)
		if rec, ok := store.PathTrust(closed); ok && rec.Marked {
			claimed = true
		}
	}
	owner, mark, err := htmlfileapps.DecideOwner(path, seen)
	if err != nil {
		return "", "", err
	}
	if owner == htmlfileapps.OwnerElsewhere && claimed {
		return htmlfileapps.OwnerYours, mark, nil
	}
	return owner, mark, nil
}

func (h appPageGateHost) DownloadedPages(root string) ([]string, bool) {
	return h.a.downloadedPages(root)
}

func (h appPageGateHost) ClaimAskable(path string) bool { return h.a.claimAskable(path) }

func (h appPageGateHost) AskClaimFor(ctx context.Context, path, why string) bool {
	return h.a.askClaimFor(ctx, path, why)
}

func (h appPageGateHost) PageUnpinned(ctx context.Context, path, documentURL string, fetch bool) ([]string, bool) {
	return h.a.pageUnpinned(ctx, path, documentURL, fetch)
}

// pageGate is the shared caller and served-folder security gate used by P2
// tab commands, live agent session actions, and headless service calls.
func (a *app) pageGate() *pagegate.Gate {
	a.gateOnce.Do(func() {
		g := pagegate.New(appPageGateHost{a: a})
		g.QuietFor = pageAskQuietFor
		a.gate = g
	})
	return a.gate
}

// answerFolder names the folder that one answer about a page may cover, for a
// background service or for one command: the served folder it is in (root), a
// trusted folder above it, or else the folder holding it when that is a real
// choice. tree marks a folder whose subfolders the answer covers too. It is
// empty when there is no folder to offer.
func (a *app) answerFolder(root, path string) (folder string, tree bool) {
	home := canonicalPath(a.rt.home)
	if root != "" {
		return canonicalPath(root), true
	}
	if anchor, ok := a.trustedAnchor(path); ok {
		if folder := canonicalPath(anchor); folder != home && !a.isMainFolder(folder) {
			return folder, true
		}
	}
	dir := canonicalPath(filepath.Dir(path))
	if dir == "" || dir == home || dir == filepath.Dir(dir) {
		return "", false
	}
	if _, ok := session.ContainWithinHome(a.rt.home, dir); !ok {
		return "", false
	}
	// The folder is the page's own, so the pinned-folder rule applies: a folder
	// inside Documents is fine, Documents itself or an ancestor of it is not.
	if a.isMainFolder(dir) || a.rt.policy.RefuseOwnFolder(dir) {
		return "", false
	}
	return dir, false
}

// relayBlockedDocument reports extra documents beyond installed HTML file apps
// whose live-sync snapshot relay must stay off: a file bound to an agent
// session, one that may call a background service, and one that may run a
// command. A snapshot is another tab's unsaved page, and here its code would
// run with that power. Installed apps are checked by wire.Core via AppInstalled
// so the app list is never walked twice.
func (a *app) relayBlockedDocument(path string) bool {
	return a.isSessionBound(path) || a.isServiceCallerActive(path) || a.runsCommandsAlone(canonicalPath(path))
}

// runsCommandsAlone reports a page with an Allow for commands that a tab without
// one could reach through a snapshot. In a trusted folder that is not served,
// every page at the folder's address already shares its answers and nobody else's
// page is there, so a snapshot gives a page nothing new. A served folder can hold
// a download at the same address.
func (a *app) runsCommandsAlone(path string) bool {
	if !a.pageCommands().grants.MayRun(path, true) {
		return false
	}
	owner, err := a.ResolveDocument(path)
	return err != nil || owner.Kind == OwnerServed || !a.onSharedTrustedAddress(path)
}
