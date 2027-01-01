package main

import (
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/htmlutil"
)

// installServiceAsBefore records the HTML file at absPath as a background
// service, as a Hyperclay Desktop that still installed new ones did, and starts it
// when its declaration keeps it running.
func installServiceAsBefore(t *testing.T, a *app, absPath string) htmlfileapps.Record {
	t.Helper()
	d := a.htmlFileApps
	facts, err := a.readInstallFacts(absPath)
	if err != nil {
		t.Fatal(err)
	}
	declaration, ok := htmlfileapps.ParseDeclaration(facts.data)
	if !ok || !declaration.IsService() {
		t.Fatalf("%s declares no background service", absPath)
	}
	provides := declaration.Provides
	docPath := canonicalPath(absPath)
	address, adopted := a.prepareAppInstallAddress(docPath)
	record := htmlfileapps.Record{
		ID:           htmlfileapps.NewID(),
		Name:         facts.name,
		DocumentPath: docPath,
		DocumentID:   htmlutil.ReadHTMLClayID(facts.data),
		InstalledAt:  time.Now().UTC(),
		Address:      address,
		Owner:        htmlfileapps.OwnerYours,
		Mark:         facts.mark,
		Claimed:      facts.claimed,
		Windowless:   true,
		ServiceName:  provides.Name,
		Provides:     provides,
	}
	record.Code.Accept(facts.code)
	record.Bookmark, record.FolderBookmark = a.bookmarksFor(record.DocumentPath)
	if err := d.store.Put(record); err != nil {
		t.Fatal(err)
	}
	a.finishAppInstallAddress(record, adopted)
	d.recordOwnWrite(record.DocumentPath, facts.data)
	d.syncAppWatch(a, record)
	if facts.code != "" {
		if snap, err := htmlfileapps.TakeSnapshot(facts.data, facts.code, facts.powers); err == nil {
			a.saveSnapshot(record.ID, snap)
		}
	}
	a.logApp(record.ID, htmlfileapps.Activity{Kind: "install"})
	a.changed()
	if provides.KeepRunning {
		a.ensureServiceRunning(record)
	}
	return record
}
