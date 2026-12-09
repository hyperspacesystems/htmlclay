package main

import (
	"context"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/pagegate"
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

// relayBlockedDocument reports extra documents beyond installed HTML file apps
// whose live-sync snapshot relay must stay off (agent-bound files in M1 and
// active headless service callers in M5). Installed apps are checked by
// wire.Core via AppInstalled so the app list is never walked twice.
func (a *app) relayBlockedDocument(path string) bool {
	return a.isSessionBound(path) || a.isServiceCallerActive(path)
}
