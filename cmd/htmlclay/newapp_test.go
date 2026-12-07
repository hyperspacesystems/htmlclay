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

// newAppFiles lists the HTML files in ~/htmlclay.
func newAppFiles(t *testing.T, a *app) []string {
	t.Helper()
	entries, err := os.ReadDir(a.appDataDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".htmlclay") {
			out = append(out, e.Name())
		}
	}
	return out
}

// TestNewAppSavesMyFileAndOffersInstall: New App writes the engine's HTML to a
// free name in ~/htmlclay, saves no fence or sentence, records the file as the
// person's own, and offers Install; declining keeps the file and opens
// nothing. Bug that fails it: the fence or the sentence saved into the file,
// the file not recorded as the person's own, or a tab opened after Don't
// Install.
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
	if refusal := a.startNewApp("a focus timer"); refusal != nil {
		t.Fatalf("startNewApp = %+v, want nil", refusal)
	}
	if a.newAppFacts() == nil {
		t.Fatal("New App's card is empty while the engine writes")
	}
	close(release)
	if q := waitInstallQuestion(t, a, installAnswerDeny); q.Detail != "Focus Timer" {
		t.Fatalf("install question = %+v, want the app's name", q)
	}
	want := "<!DOCTYPE html><html lang=\"en\" autosave><head><title>Focus Timer</title></head><body><p>25:00</p></body></html>\n"
	path := filepath.Join(a.appDataDir(), "focus-timer.htmlclay")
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
		t.Fatalf("the new file's record = %+v (%v), want one HTML Clay made", rec, ok)
	}
	waitNoNewApp(t, a, 5*time.Second)
	select {
	case target := <-opened:
		t.Fatalf("declining Install opened %s, want the file kept and nothing opened", target)
	case <-time.After(300 * time.Millisecond):
	}
	if !slices.ContainsFunc(a.recentEntries(), func(e recents.Entry) bool { return e.Path == real(t, path) }) {
		t.Fatalf("recent = %+v, want the declined new file in Recent HTML files", a.recentEntries())
	}
}

// TestNewAppThatGetsNoHTMLSavesNothingAndSaysSo: an answer with no HTML file
// writes nothing and shows HTML Clay's notification. Bug that fails it: a
// non-HTML answer written to a file.
func TestNewAppThatGetsNoHTMLSavesNothingAndSaysSo(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	fakeAsk(t, func(context.Context, aiedit.AskRequest, aiedit.AskOptions, func(string)) (aiedit.AskResult, error) {
		return aiedit.AskResult{Text: "Sorry, I can't make that.", Engine: "claude"}, nil
	})
	frames, stop := a.rt.notices.subscribe()
	defer stop()
	if refusal := a.startNewApp("a focus timer"); refusal != nil {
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
	if refusal := a.startNewApp("a focus timer"); refusal != nil {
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
