//go:build darwin || linux

package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/aiedit"
	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/pagename"
	"github.com/panphora/htmlclay/internal/recents"
	"github.com/panphora/htmlclay/internal/tier"
)

// waitInstallQuestion waits for the install question and answers it with choice.
func waitInstallQuestion(t *testing.T, a *app, choice string) appcore.Request {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, p := range a.registry().Pending() {
			if p.Ask.Kind == appcore.RequestInstallApp {
				if err := a.registry().Answer(p.ID, p.Revision, choice, "", ""); err != nil {
					t.Fatalf("answer: %v", err)
				}
				return appcore.Request{Kind: p.Ask.Kind, Detail: p.Ask.Detail, Document: p.Ask.Document}
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("no install question was asked")
	return appcore.Request{}
}

// waitNoNewApp waits for New App's card to empty.
func waitNoNewApp(t *testing.T, a *app, d time.Duration) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if a.newAppFacts() == nil {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("New App's card never emptied")
}

// newAppWorkspace makes the workspace folder New App saves in by default.
func newAppWorkspace(t *testing.T, a *app) string {
	t.Helper()
	dir := filepath.Join(a.appDataDir(), "workspace")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// newAppFiles lists the HTML files in the workspace folder.
func newAppFiles(t *testing.T, a *app) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(a.appDataDir(), "workspace"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if pagename.Is(e.Name()) {
			out = append(out, e.Name())
		}
	}
	return out
}

// TestNewAppWithNoAIToolSaysSo: New app with no AI tool set up refuses in the
// one sentence every no-tool message uses, starts nothing and saves no file.
// Bug that fails it: New app only setting a notice and answering no refusal, so
// the person is told nothing.
func TestNewAppWithNoAIToolSaysSo(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	restore := newAppEngineReady
	newAppEngineReady = func(*app) bool { return false }
	t.Cleanup(func() { newAppEngineReady = restore })
	t.Setenv("MOCK_MODEL", "")
	newAppWorkspace(t, a)

	refusal := a.startNewApp("a focus timer", "")
	if refusal == nil || refusal.Code != appcore.RefuseNoAITool {
		t.Fatalf("New app with no AI tool = %+v, want %q", refusal, appcore.RefuseNoAITool)
	}
	if got := appcore.RefusalMessage(refusal); got != aiedit.NoToolText {
		t.Fatalf("refusal sentence = %q, want %q", got, aiedit.NoToolText)
	}
	if a.newAppFacts() != nil {
		t.Fatal("New app started a run with no AI tool")
	}
	if files := newAppFiles(t, a); len(files) != 0 {
		t.Fatalf("New app saved %v with no AI tool", files)
	}
}

// TestNewAppSavesMyFileAndOffersInstall: New App writes the engine's HTML to a
// free name in ~/htmlclay, saves no fence or sentence, records the file as the
// person's own, and offers Install; declining keeps the file and opens it in a
// tab. Bug that fails it: the fence or the sentence saved into the file, the
// file not recorded as the person's own, or a declined file left unseen.
func TestNewAppSavesMyFileAndOffersInstall(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	opened := make(chan string, 1)
	a.rt.launchBrowser = func(target string) error { opened <- target; return nil }
	answer := "Here it is:\n```html\n<!DOCTYPE html><html lang=\"en\" autosave><head><title>Focus Timer</title></head><body><p>25:00</p></body></html>\n```\nEnjoy."
	release := make(chan struct{})
	fakeAsk(t, func(context.Context, aiedit.AskRequest, aiedit.AskOptions, func(string)) (aiedit.AskResult, error) {
		<-release
		return aiedit.AskResult{Text: answer, Engine: "claude"}, nil
	})
	workspace := newAppWorkspace(t, a)
	if refusal := a.startNewApp("a focus timer", ""); refusal != nil {
		t.Fatalf("startNewApp = %+v, want nil", refusal)
	}
	if a.newAppFacts() == nil {
		t.Fatal("New App's card is empty while the engine writes")
	}
	close(release)
	if q := waitInstallQuestion(t, a, installAnswerDeny); q.Detail != "Focus Timer" {
		t.Fatalf("install question = %+v, want the app's name", q)
	}
	want := "<!DOCTYPE html><html lang=\"en\" autosave opens-in=\"edit\"><head><title>Focus Timer</title></head><body><p>25:00</p></body></html>\n"
	path := filepath.Join(workspace, "focus-timer.hyperclay")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(data) != want {
		t.Fatalf("file holds:\n%s\nwant:\n%s", data, want)
	}
	if v, _ := a.readTier(path); v.Tier != tier.Mine {
		t.Fatalf("the new file is %s %s, want the person's own", v.Tier, v.Reason)
	}
	if rec, ok := a.tierStore().PathTrust(real(t, path)); !ok || rec.How != tier.HowCreated {
		t.Fatalf("the new file's record = %+v (%v), want one Hyperclay Desktop made", rec, ok)
	}
	waitNoNewApp(t, a, 5*time.Second)
	select {
	case <-opened:
	case <-time.After(5 * time.Second):
		t.Fatal("declining Install opened nothing, want the new file in a tab")
	}
	if !slices.ContainsFunc(a.recentEntries(), func(e recents.Entry) bool { return e.Path == real(t, path) }) {
		t.Fatalf("recent = %+v, want the declined new file in Recent HTML files", a.recentEntries())
	}
}

// TestNewAppThatGetsNoHTMLSavesNothingAndSaysSo: an answer with no HTML file
// writes nothing and shows Hyperclay Desktop's notification. Bug that fails it: a
// non-HTML answer written to a file.
func TestNewAppThatGetsNoHTMLSavesNothingAndSaysSo(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	fakeAsk(t, func(context.Context, aiedit.AskRequest, aiedit.AskOptions, func(string)) (aiedit.AskResult, error) {
		return aiedit.AskResult{Text: "Sorry, I can't make that.", Engine: "claude"}, nil
	})
	frames, stop := a.rt.notices.subscribe()
	defer stop()
	newAppWorkspace(t, a)
	if refusal := a.startNewApp("a focus timer", ""); refusal != nil {
		t.Fatalf("startNewApp = %+v, want nil", refusal)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		select {
		case frame := <-frames:
			if frame.Kind == noticeNewAppFailed {
				if files := newAppFiles(t, a); len(files) != 0 {
					t.Fatalf("~/htmlclay holds %v, want no file", files)
				}
				return
			}
		default:
			if time.Now().After(deadline) {
				t.Fatal("no New App failure notice arrived")
			}
			time.Sleep(2 * time.Millisecond)
		}
	}
}

// TestNewAppStopSavesNothingAndStaysQuiet: Stop ends the write, saves nothing,
// and shows no failure notice. Bug that fails it: a Stop reported as a failure.
func TestNewAppStopSavesNothingAndStaysQuiet(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	fakeAsk(t, func(ctx context.Context, _ aiedit.AskRequest, _ aiedit.AskOptions, _ func(string)) (aiedit.AskResult, error) {
		<-ctx.Done()
		return aiedit.AskResult{}, ctx.Err()
	})
	frames, stop := a.rt.notices.subscribe()
	defer stop()
	newAppWorkspace(t, a)
	if refusal := a.startNewApp("a focus timer", ""); refusal != nil {
		t.Fatalf("startNewApp = %+v, want nil", refusal)
	}
	a.stopNewApp()
	waitNoNewApp(t, a, 2*time.Second)
	select {
	case frame := <-frames:
		t.Fatalf("a Stop showed notice %+v", frame)
	case <-time.After(300 * time.Millisecond):
	}
	if files := newAppFiles(t, a); len(files) != 0 {
		t.Fatalf("~/htmlclay holds %v, want no file", files)
	}
}

// TestNewAppSavesInTheChosenFolder: the file goes to the folder the person
// picked. Bug that fails it: New App ignoring the folder and writing to a
// folder the person did not choose.
func TestNewAppSavesInTheChosenFolder(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	a.rt.launchBrowser = func(string) error { return nil }
	chosen := filepath.Join(a.rt.home, "Notes")
	if err := os.MkdirAll(chosen, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeAsk(t, func(context.Context, aiedit.AskRequest, aiedit.AskOptions, func(string)) (aiedit.AskResult, error) {
		return aiedit.AskResult{Text: "<!DOCTYPE html><html><head><title>Focus Timer</title></head><body></body></html>", Engine: "claude"}, nil
	})
	if refusal := a.startNewApp("a focus timer", chosen); refusal != nil {
		t.Fatalf("startNewApp = %+v, want nil", refusal)
	}
	waitInstallQuestion(t, a, installAnswerDeny)
	waitNoNewApp(t, a, 5*time.Second)
	if _, err := os.Stat(filepath.Join(chosen, "focus-timer.hyperclay")); err != nil {
		t.Fatalf("the new file is not in the chosen folder: %v", err)
	}
}

// TestNewAppRefusesAFolderOutsideHome: Hyperclay Desktop writes only where it can open
// the file. Bug that fails it: a folder outside home accepted, leaving a file
// Hyperclay Desktop then refuses to open.
func TestNewAppRefusesAFolderOutsideHome(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	if refusal := a.startNewApp("a focus timer", t.TempDir()); refusal == nil || refusal.Code != appcore.RefuseFileOutsideHome {
		t.Fatalf("startNewApp outside home = %+v, want %s", refusal, appcore.RefuseFileOutsideHome)
	}
}

// TestNewAppTellsTheAITheRealSystem: the engine hears the person's real
// system. Bug that fails it: a Windows or Linux person described as on a Mac.
func TestNewAppTellsTheAITheRealSystem(t *testing.T) {
	for goos, want := range map[string]string{"darwin": "their Mac", "windows": "their Windows PC", "linux": "their Linux computer"} {
		got := newAppSystemFor(goos)
		if !strings.Contains(got, want) {
			t.Fatalf("%s prompt lacks %q", goos, want)
		}
		if goos != "darwin" && strings.Contains(got, "Mac") {
			t.Fatalf("%s prompt still names the Mac", goos)
		}
	}
}

// TestNewAppAsksForAnEditableStart guards that a new app the AI writes opens in
// edit mode and saves itself.
func TestNewAppAsksForAnEditableStart(t *testing.T) {
	for _, goos := range []string{"darwin", "windows", "linux"} {
		got := newAppSystemFor(goos)
		if !strings.Contains(got, `opens-in="edit"`) {
			t.Fatalf("%s prompt lacks opens-in=\"edit\"", goos)
		}
	}
}

// TestNewAppFileOpensInEdit guards that a new app file the engine wrote without
// an opens-in word opens for editing, and that one which says view keeps it.
// Bug that fails it: a file that opens in view mode, where the person has to
// find Edit before they can change the app they just asked for.
func TestNewAppFileOpensInEdit(t *testing.T) {
	for _, c := range []struct{ answer, want, notWant string }{
		{"<!DOCTYPE html><html><head><title>T</title></head><body></body></html>", `<html opens-in="edit">`, ""},
		{"<!DOCTYPE html><HTML lang=\"en\"><head></head><body></body></HTML>", `<HTML lang="en" opens-in="edit">`, ""},
		{"<!DOCTYPE html><html lang=\"en\" opens-in=\"view\"><head></head><body></body></html>", `opens-in="view"`, `opens-in="edit"`},
	} {
		doc, err := newAppHTML(c.answer)
		if err != nil {
			t.Fatalf("newAppHTML(%q): %v", c.answer, err)
		}
		if !strings.Contains(string(doc), c.want) {
			t.Fatalf("newAppHTML(%q) = %q, want %q", c.answer, doc, c.want)
		}
		if c.notWant != "" && strings.Contains(string(doc), c.notWant) {
			t.Fatalf("newAppHTML(%q) = %q, want no %q", c.answer, doc, c.notWant)
		}
	}
}

func TestNewAppSlug(t *testing.T) {
	cases := []struct{ title, want string }{
		{"Focus Timer", "focus-timer"},
		{"  Café — Notes! ", "caf-notes"},
		{"!!!", "new-app"},
		{strings.Repeat("a", 60), strings.Repeat("a", 40)},
	}
	for _, c := range cases {
		if got := newAppSlug(c.title); got != c.want {
			t.Errorf("newAppSlug(%q) = %q, want %q", c.title, got, c.want)
		}
	}
}
