package main

import (
	"net/http"
	"os"
	"testing"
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
	if _, listed := a.trustedEntry(f.parent); !listed {
		t.Fatal("the outer folder is no longer trusted")
	}

	// A restart finds the outer folder with a trusted folder inside it, so it stays
	// trusted only, and the inner one comes back served.
	if err := a.trustFolderOnlyForTest(f.child); err != nil {
		t.Fatal(err)
	}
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
