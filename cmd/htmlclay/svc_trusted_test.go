//go:build darwin || linux

package main

import (
	"path/filepath"
	"testing"

	"github.com/panphora/htmlclay/internal/platform"
)

// TestTrustedFolderPageCallsAServiceWithoutAsking installs a service and calls it
// from a page in a trusted folder that shares the folder's address. The page is
// the person's own, so installing the service was the consent: the call runs and
// nothing is asked. Bug that fails it: the caller question still popping for
// every page in a trusted folder, or the call refused.
func TestTrustedFolderPageCallsAServiceWithoutAsking(t *testing.T) {
	useRealServiceRunner(t)
	a, _, _ := htmlFileAppsTestApp(t)
	installBridgeService(t, a, "bridge-search", bridgeServiceDeclaration, bridgeServiceCode)
	folder := filepath.Join(a.rt.home, "project")
	page := filepath.Join(folder, "pages", "tuesday.htmlclay")
	writeCaller(t, page)
	a.rt.cfg.AddTrustedFolder(folder, platform.DirIdentity(folder))
	a.rt.cfg.SetTrustedOwnAddress(folder, true)
	if !a.onSharedTrustedAddress(page) {
		t.Fatal("precondition: the page does not share the trusted folder's address")
	}

	asks, stop := answerServiceCallers(t, a)
	reply := invokeService(t, a, pageRef(page, ""), "0123456789abcdef", "local-search", "find", map[string]any{"q": "x"})
	stop()
	if asked := asks.list(); len(asked) != 0 {
		t.Fatalf("%d caller questions, want none: %+v", len(asked), asked)
	}
	if reply["ok"] != true {
		t.Fatalf("the call = %v, want ok", reply)
	}
	waitServiceCalls(t, a, page)

	markDownloaded(t, page)
	if reply := rawServiceCall(a, pageRef(page, ""), map[string]any{"type": "invoke", "id": "0123456789abcdee", "service": "local-search", "op": "find", "args": map[string]any{}}); reply["ok"] != false {
		t.Fatalf("a downloaded page's call = %v, want it refused", reply)
	}
}

// TestTrustedFolderSiteOffersServices builds the site a trusted folder's pages
// share and checks its server answers service calls. Bug that fails it: service
// hooks wired only for a file at its own address, so every page in a trusted
// folder gets clay.use("service:...") === null.
func TestTrustedFolderSiteOffersServices(t *testing.T) {
	home, _ := resolveSymlinks(t.TempDir())
	proj := filepath.Join(home, "proj")
	writeTestFile(t, filepath.Join(proj, "index.htmlclay"), "<html><body>x</body></html>")
	a := newTestApp(t, home)
	if err := a.trustFolderOnlyForTest(proj); err != nil {
		t.Fatal(err)
	}
	s := liveSite(t, a, proj)
	if s.ownSite() {
		t.Fatal("precondition: the trusted folder's site is keyed by one file")
	}
	if !s.srv.OffersServices() {
		t.Fatal("the trusted folder's shared site offers no background services")
	}
}
