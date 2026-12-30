//go:build darwin || linux

package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/panphora/htmlclay/internal/config"
	"github.com/panphora/htmlclay/internal/platform"
)

// TestAPageAskingForARetiredProgramShowsTheNotice: someone whose page asks for
// a retired program sees the home notice. Bug that fails it: the notice shown
// only to people who registered a program, not to those who used a built-in one.
func TestAPageAskingForARetiredProgramShowsTheNotice(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	if a.shouldShowProgramsRetiredNotice() {
		t.Fatal("the notice shows before any page asked")
	}
	servedWirePolicy{a}.NoteRetiredHelper()
	if !a.shouldShowProgramsRetiredNotice() {
		t.Fatal("the notice is hidden after a page asked for a retired program")
	}
}

// Someone with a background service installed is told once that services are
// being retired: the notice shows until they dismiss it, stays away after a
// restart, and never shows to a person with no service. Bugs that fail it: the
// notice shown to everyone, or coming back at every start.
func TestAnInstalledServiceShowsTheServicesNoticeOnce(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	cfgBase := t.TempDir()
	cfg, _, err := config.LoadFrom(cfgBase, platform.DirIdentity)
	if err != nil {
		t.Fatal(err)
	}
	a.rt.cfg = cfg
	if a.facts().ServicesRetiredNotice {
		t.Fatal("the notice shows with no service installed")
	}
	doc := filepath.Join(a.rt.home, "local-search.htmlclay")
	if err := os.WriteFile(doc, []byte(serviceDoc(searchDeclaration, searchCode)), 0o644); err != nil {
		t.Fatal(err)
	}
	installServiceAsBefore(t, a, doc)
	if !a.facts().ServicesRetiredNotice {
		t.Fatal("the notice is hidden with a service installed")
	}
	if _, refusal := a.do(context.Background(), coreAction(t, "dismiss", "prefs.set", map[string]any{"key": "servicesRetiredNotice", "value": true}), ChannelShell); refusal != nil {
		t.Fatalf("dismissing the notice = %+v", refusal)
	}
	if a.facts().ServicesRetiredNotice {
		t.Fatal("the notice came back after it was dismissed")
	}
	saved, _, err := config.LoadFrom(cfgBase, platform.DirIdentity)
	if err != nil {
		t.Fatal(err)
	}
	if !saved.ServicesRetiredNoticeDismissed() {
		t.Fatal("dismissing the notice was not saved, so it shows again at the next start")
	}
}
