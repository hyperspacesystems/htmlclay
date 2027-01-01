package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/server"
	"github.com/panphora/htmlclay/internal/session"
	"github.com/panphora/htmlclay/internal/tier"
)

// newDocumentAllowFirst is the page's answer while its document waits for
// the person's answer to the warning.
const newDocumentAllowFirst = "Allow this page first. Hyperclay Desktop is asking you about it now."

// newDocumentForPage is the page menu's "New blank document". The page builds
// the blank copy; this writes it beside its source as <name>-new, then
// <name>-new-2 and on, never replacing a file, and returns the address the new
// file serves at, which the page opens. Only a document that may reach its
// folder makes one: any other gets its warning instead, so a stranger's script
// cannot fill a folder. The copy takes the source's download mark, first sight
// and provenance, so a stranger's blank copy is a stranger too. It is recorded
// as the person's own only when the source is and the page changed none of its
// code: the page's script wrote these bytes.
func (a *app) newDocumentForPage(source string, via session.Provenance, html []byte) (string, error) {
	source = closedPath(source)
	owner, err := a.ResolveDocument(source)
	served := err == nil && owner.Kind == OwnerServed
	reachesFolder := served || a.trustedLive(source) || a.madeByHTMLClay(source)
	if rec, ok := a.installedAppAtPath(source); ok {
		if rec.Owner != htmlfileapps.OwnerYours || !reachesFolder {
			return "", server.ActionRefusal{Message: newDocumentAllowFirst}
		}
	} else if !reachesFolder && !a.looseFolderSite(source) {
		return "", server.ActionRefusal{Message: newDocumentAllowFirst}
	}
	if v := a.tierOf(source); v.Warn() || v.Denied {
		a.askDocument(source, servedOpenProgram)
		return "", server.ActionRefusal{Message: newDocumentAllowFirst}
	}
	ext := filepath.Ext(source)
	base := strings.TrimSuffix(filepath.Base(source), ext) + "-new"
	path, err := createFreeDocument(filepath.Dir(source), numberedName(base, "-", ext), html)
	if err != nil {
		return "", err
	}
	a.rt.logger.Printf("Created %s, a new blank document from %s", path, source)
	if err := platform.KeepDownloadMark(source, path); err != nil {
		a.rt.logger.Printf("Could not copy the download mark of %s to %s: %v", source, path, err)
	}
	if store := a.tierStore(); store != nil {
		if err := store.NoteCopy(source, path); err != nil {
			a.rt.logger.Printf("Could not record %s as a copy of %s: %v", path, source, err)
		}
	}
	if reachesFolder && a.tierOf(source).Tier == tier.Mine && a.sameCode(source, path) {
		if err := a.recordMadeDocument(path, tier.HowNewDocument); err != nil {
			a.rt.logger.Printf("Could not record %s as yours: %v", path, err)
		}
	}
	if served {
		url, refusal := a.documentURL(path)
		if refusal != nil {
			return "", fmt.Errorf("could not serve %s: %v", path, refusal.Code)
		}
		return url, nil
	}
	url, ok := a.serveFile(path, via)
	if !ok {
		return "", fmt.Errorf("could not serve %s", path)
	}
	return url, nil
}

// servedNewDocument is newDocumentForPage for a page in a served folder.
func (a *app) servedNewDocument(source string, html []byte) (href, refusal string, err error) {
	href, err = a.newDocumentForPage(source, session.ViaOsOpen, html)
	var refused server.ActionRefusal
	if errors.As(err, &refused) {
		return "", refused.Message, nil
	}
	return href, "", err
}

// sameCode reports whether the documents at x and y run the same code.
func (a *app) sameCode(x, y string) bool {
	sx, ok := a.codeSetOf(x)
	if !ok {
		return false
	}
	sy, ok := a.codeSetOf(y)
	return ok && sx.Hash == sy.Hash
}
