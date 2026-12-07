//go:build darwin || linux

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/builtin"
	"github.com/panphora/htmlclay/internal/config"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

func TestRetiredNoticeShowsOnceForPeopleWhoHadPrograms(t *testing.T) {
	t.Cleanup(htmlfileapps.SetAvailableForTest(true))

	home := t.TempDir()
	cfgBase := t.TempDir()
	a := buildTestApp(t, home, cfgBase)
	if a.shouldShowProgramsRetiredNotice() {
		t.Fatal("a fresh install is due the banner")
	}
	if _, err := os.Stat(filepath.Join(a.rt.configDir, "aitools")); !os.IsNotExist(err) {
		t.Fatalf("a fresh install opened the AI tools store: %v", err)
	}

	withProgram := buildTestApp(t, t.TempDir(), cfgBase)
	if _, err := withProgram.rt.cfg.AddHelperProgram("search", writeTestProgram(t, t.TempDir(), "search", 0755)); err != nil {
		t.Fatal(err)
	}
	if !withProgram.shouldShowProgramsRetiredNotice() {
		t.Fatal("a person with a registered program is not due the banner")
	}

	withTools := buildTestApp(t, t.TempDir(), t.TempDir())
	folder := filepath.Join(withTools.rt.configDir, "aitools", "folders")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "f1.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !withTools.shouldShowProgramsRetiredNotice() {
		t.Fatal("a person who let a page use AI tools in a folder is not due the banner")
	}

	withProgram.rt.cfg.SetProgramsRetiredNotice(true)
	if err := withProgram.rt.cfg.Save(); err != nil {
		t.Fatal(err)
	}
	if withProgram.shouldShowProgramsRetiredNotice() {
		t.Fatal("a dismissed banner is still due")
	}
	reloaded := buildTestApp(t, t.TempDir(), cfgBase)
	if _, err := reloaded.rt.cfg.AddHelperProgram("ocr", writeTestProgram(t, t.TempDir(), "ocr", 0755)); err != nil {
		t.Fatal(err)
	}
	if reloaded.shouldShowProgramsRetiredNotice() {
		t.Fatal("the dismissal did not survive a reload")
	}
}

func TestNoPageRunsAProgramWhereAppsReplacedThem(t *testing.T) {
	t.Cleanup(htmlfileapps.SetAvailableForTest(true))

	home := t.TempDir()
	a := newTestApp(t, home)
	document, err := resolveSymlinks(writeHelperPage(t, home, "search"))
	if err != nil {
		t.Fatal(err)
	}
	program, err := a.rt.cfg.AddHelperProgram("search", writeTestProgram(t, t.TempDir(), "search", 0755))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.rt.cfg.DecideHelper(config.HelperDecision{
		Document: document, Name: "search", Program: program.ID, Allowed: true,
	}); err != nil {
		t.Fatal(err)
	}

	if a.helperGranted(document, "search", program.ID) {
		t.Fatal("a helper was granted on a Mac with apps")
	}
	if host := a.programsHost(); host != nil {
		t.Fatalf("programsHost = %+v, want nil", host)
	}
	if host := a.aiToolsHost(); host != nil {
		t.Fatalf("aiToolsHost = %+v, want nil", host)
	}
	if access := a.builtinFor(document, builtin.FileSearch); access.State != builtin.Retired {
		t.Fatalf("builtinFor = %q, want retired", access.State)
	}

	htmlfileapps.SetAvailableForTest(false)
	if !a.helperGranted(document, "search", program.ID) {
		t.Fatal("without apps the same helper is not granted")
	}
	htmlfileapps.SetAvailableForTest(true)
}

func TestTheMacSnapshotHasNoPrograms(t *testing.T) {
	t.Cleanup(htmlfileapps.SetAvailableForTest(true))

	home := t.TempDir()
	a := newTestApp(t, home)
	if _, err := a.rt.cfg.AddHelperProgram("search", writeTestProgram(t, t.TempDir(), "search", 0755)); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(home, "stranger.html"), tierTestPage)
	doc := real(t, filepath.Join(home, "stranger.html"))
	if err := a.tierStore().Deny(doc); err != nil {
		t.Fatal(err)
	}

	team := filepath.Join(home, "team", "roadmap.html")
	if _, _, err := a.rt.cfg.AllowAIEditDocument(team, config.Scope{Kind: "team", Key: "t1"}); err != nil {
		t.Fatal(err)
	}

	f := a.facts()
	if !f.Host.AppsAvailable {
		t.Fatal("the Mac snapshot does not say apps are available")
	}
	if len(f.Programs) != 1 || f.Programs[0].ID != aiEditProgramID || !slices.Equal(f.Programs[0].AllowedDocuments, []string{team}) {
		t.Fatalf("the Mac snapshot programs = %+v, want only AI editing with %s", f.Programs, team)
	}
	for _, typ := range f.Host.Implemented {
		if strings.HasPrefix(typ, "program.") && !appcore.KeptProgramActions[typ] {
			t.Errorf("the Mac still runs %s", typ)
		}
	}
	if !slices.Contains(f.Host.Implemented, "program.removeAccess") {
		t.Error("the Mac cannot take AI editing back from a team HTML file")
	}
	if len(f.DeniedDocuments) != 1 || f.DeniedDocuments[0] != doc {
		t.Fatalf("DeniedDocuments = %v, want %s", f.DeniedDocuments, doc)
	}
}

func TestARunningAppCountsAsWorkARestartStops(t *testing.T) {
	t.Cleanup(htmlfileapps.SetAvailableForTest(true))

	r := newBridgeRig(t, smallPowersHTML)
	r.a.htmlFileApps.startRun(r.rec, nil, "command", "", "reading")
	if got := r.a.runningWork(); got != 1 {
		t.Fatalf("runningWork = %d, want 1", got)
	}
	if !slices.Contains(r.a.workARestartStops(), "work") {
		t.Fatalf("workARestartStops = %v, want work", r.a.workARestartStops())
	}

	menu := newBridgeRig(t, smallPowersHTML)
	menu.a.htmlFileApps.startRun(menu.rec, nil, "menu-bar", "", "timer")
	if got := menu.a.runningWork(); got != 0 {
		t.Fatalf("a kept menu bar item counts as work: runningWork = %d", got)
	}
	if slices.Contains(menu.a.workARestartStops(), "work") {
		t.Fatalf("workARestartStops = %v, want no work", menu.a.workARestartStops())
	}
}

func TestProgramsRedirectsToSettingsWithoutATicket(t *testing.T) {
	t.Cleanup(htmlfileapps.SetAvailableForTest(true))

	a := newProgramsApp(t)
	origin := "http://127.0.0.1:" + strconv.Itoa(a.rt.port)
	for _, site := range []string{"", "none"} {
		req := httptest.NewRequest("GET", origin+"/programs", nil)
		if site != "" {
			req.Header.Set("Sec-Fetch-Site", site)
		}
		rec := httptest.NewRecorder()
		a.serveHost(rec, req)
		if rec.Code != http.StatusFound {
			t.Fatalf("GET /programs = %d, want 302", rec.Code)
		}
		location := rec.Header().Get("Location")
		if !strings.HasSuffix(location, "/settings") {
			t.Fatalf("Location = %q, want a Settings page", location)
		}
		if strings.Contains(location, "ticket=") {
			t.Fatalf("Location = %q mints a ticket", location)
		}
	}

	req := httptest.NewRequest("POST", origin+"/programs/action", strings.NewReader(""))
	rec := httptest.NewRecorder()
	a.serveHost(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /programs/action = %d, want 405", rec.Code)
	}
}

func TestTheFileWarningStaysForAStrangerReadOnTheMac(t *testing.T) {
	t.Cleanup(htmlfileapps.SetAvailableForTest(true))

	a := newShellTestApp(t, t.TempDir())
	t.Cleanup(a.stopRequests)
	folder := real(t, t.TempDir())
	a.rt.cfg.AddTrustedFolder(folder, "")
	writeTestFile(t, filepath.Join(folder, "stranger.html"), tierTestPage)
	doc := real(t, filepath.Join(folder, "stranger.html"))
	downloadedHere(t, a, doc)

	if !a.strangerRead(doc) {
		t.Fatal("the stranger read was not refused")
	}
	found := 0
	waitFor(t, "the unknown document warning", func() bool {
		found = 0
		for _, p := range a.registry().Pending() {
			if p.Ask.Kind == appcore.RequestUnknownDocument && p.Ask.Document == doc {
				found++
			}
		}
		return found == 1
	})
	if found != 1 {
		t.Fatalf("%d unknown document questions, want 1", found)
	}
}

func TestPortChangeNamesWhatStopsOnTheMac(t *testing.T) {
	t.Cleanup(htmlfileapps.SetAvailableForTest(true))

	r := newBridgeRig(t, smallPowersHTML)
	r.a.htmlFileApps.startRun(r.rec, nil, "command", "", "reading")
	refusal := r.a.runEffect(context.Background(), appcore.Effect{Type: "host.setPort", Port: freeLoopbackPort(t)})
	if refusal == nil || refusal.Code != appcore.RefuseRestartStopsWork {
		t.Fatalf("host.setPort = %+v, want %s", refusal, appcore.RefuseRestartStopsWork)
	}
	if refusal.Text != appcore.TextRefuseRestartStopsWorkApps {
		t.Fatalf("refusal = %q, want the apps text", refusal.Text)
	}
}
