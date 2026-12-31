package main

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/panphora/htmlclay/internal/appcore"
)

// A folder served inside a trusted folder: its files have one address that saves
// them, the served one, and the folder around it keeps everything else.
func TestServeInsideTrusted(t *testing.T) {
	f := newInsideFixture(t)
	a := f.a
	a.served = a.newServedHost()
	t.Cleanup(a.served.Close)
	a.service.startControl()

	token := nestedEditable(t, a, f.aroundHost, f.rel)
	nestedEditable(t, a, f.aroundHost, f.address(f.pdoc))

	// A page with edits it has not saved stops it, and nothing has changed.
	a.noteUnsavedReport(f.cdoc, "tab-1", 1, true, false, false)
	if _, refusal, err := a.serveFolderNamed(f.child, ""); err != nil || refusal == nil || refusal.Code != appcore.RefuseUnsavedEdits || len(refusal.Documents) == 0 {
		t.Fatalf("serving under unsaved edits = %+v, %v, want %s", refusal, err, appcore.RefuseUnsavedEdits)
	}
	oneSiteMaySave(t, a, f.cdoc, f.parent)
	a.noteUnsavedReport(f.cdoc, "tab-1", 2, false, false, false)
	inner, refusal, err := a.serveFolderNamed(f.child, "")
	if err != nil || refusal != nil {
		t.Fatalf("serving inside a trusted folder: %+v, %v", refusal, err)
	}
	if n := registrations(t, a, f.cdoc); n != 0 {
		t.Fatalf("%d sites still hold a served file", n)
	}
	stale := servedRequest(t, a, http.MethodPost, f.aroundHost, "/_/save/"+token, "<html><body>from the old address</body></html>", map[string]string{
		"Content-Type": "text/html", "Origin": "http://" + f.aroundHost, "Sec-Fetch-Site": "same-origin",
	})
	if stale.Code == http.StatusOK {
		t.Fatal("the outer address still saves a served file")
	}
	if data, err := os.ReadFile(f.cdoc); err != nil || string(data) != "<html><body>c</body></html>" {
		t.Fatalf("the file after a save at the outer address = %q, %v", data, err)
	}
	nestedRedirect(t, a, f.aroundHost, f.rel, a.servedAddress(inner)+"/c.htmlclay")
	saveAt(t, a, f.aroundHost, f.address(f.pdoc), f.pdoc, "<html><body>the outer folder still saves</body></html>")
	if owner, err := a.ResolveDocument(f.cdoc); err != nil || owner.Kind != OwnerServed || owner.FolderID != inner.ID {
		t.Fatalf("the inner file belongs to %+v, %v", owner, err)
	}
	if owner, err := a.ResolveDocument(f.pdoc); err != nil || owner.Kind != OwnerTrusted {
		t.Fatalf("the outer file belongs to %+v, %v", owner, err)
	}
	// What a person allows on a page of the inner folder is for that folder alone.
	if err := a.trustFolderOnlyForTest(f.child); err != nil {
		t.Fatal(err)
	}
	if anchor, ok := a.trustedAnchor(f.cdoc); !ok || anchor != f.child {
		t.Fatalf("the inner file shares the address of %q, want %q", anchor, f.child)
	}
	if anchor, ok := a.trustedAnchor(f.pdoc); !ok || anchor != f.parent {
		t.Fatalf("the outer file shares the address of %q, want %q", anchor, f.parent)
	}
	if _, listed := a.trustedEntry(f.parent); !listed {
		t.Fatal("the outer folder is no longer trusted")
	}

	// A restart finds the outer folder with a trusted folder inside it, so it stays
	// trusted only, and the inner one comes back served.
	a.shutdown()
	again := f.launch(t)
	again.startServed()
	if owner, err := again.ResolveDocument(f.cdoc); err != nil || owner.Kind != OwnerServed {
		t.Fatalf("after a restart the inner file belongs to %+v, %v", owner, err)
	}
	if owner, err := again.ResolveDocument(f.pdoc); err != nil || owner.Kind != OwnerTrusted {
		t.Fatalf("after a restart the outer file belongs to %+v, %v", owner, err)
	}
	nestedRedirect(t, again, f.aroundHost, f.rel, again.servedAddress(inner)+"/c.htmlclay")
}

// Nobody asked to serve the inner folder, so an update leaves its address alone.
func TestALaunchDoesNotServeAFolderInsideATrustedOne(t *testing.T) {
	f := newNestedFixture(t)
	f.config(t, f.bothAddresses())
	a := f.launch(t)
	a.startServed()
	for _, path := range []string{f.parent, f.child} {
		if entry, ok := a.rt.cfg.ServedFolderForPath(path); ok && entry.Serving {
			t.Fatalf("a launch served %s", path)
		}
	}
	nestedEditable(t, a, nestedHost("htmlclay2"), f.address(f.cdoc))
}

// A served folder that was moved into a trusted folder is found again there. Its open
// pages leave the outer address, so no file has two addresses that save it.
func TestFindAServedFolderInsideATrustedOne(t *testing.T) {
	f := newNestedFixture(t)
	a := f.launch(t)
	old := filepath.Join(f.home, "pages")
	writeTestFile(t, filepath.Join(old, "c.htmlclay"), "<html><body>c</body></html>")
	for _, dir := range []string{old, f.parent} {
		if err := a.trustFolderOnlyForTest(dir); err != nil {
			t.Fatal(err)
		}
	}
	a.served = a.newServedHost()
	t.Cleanup(a.served.Close)
	a.service.startControl()
	inner, refusal, err := a.serveFolderNamed(old, "")
	if err != nil || refusal != nil {
		t.Fatalf("serve: %+v, %v", refusal, err)
	}
	if err := os.RemoveAll(f.child); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(old, f.child); err != nil {
		t.Fatal(err)
	}
	nestedEditable(t, a, nestedHost(a.rt.cfg.SiteSlug(f.parent)), f.address(f.cdoc))
	entry, _ := a.trustedEntry(old)
	if refusal := a.relinkFolder(appcore.Effect{Type: "folder.relink", FolderID: entry.ID, Path: f.child}); refusal != nil {
		t.Fatalf("relink: %+v", refusal)
	}
	if n := registrations(t, a, f.cdoc); n != 0 {
		t.Fatalf("%d sites still hold a served file", n)
	}
	if owner, err := a.ResolveDocument(f.cdoc); err != nil || owner.Kind != OwnerServed || owner.FolderID != inner.ID {
		t.Fatalf("the file belongs to %+v, %v", owner, err)
	}
}
