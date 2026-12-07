//go:build darwin

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/docapps"
	"github.com/panphora/htmlclay/internal/server"
)

// docAppsTestApp is a host the Mac app runs, with a launcher template, whose
// launches and Launch Services registrations are recorded instead of made, and
// whose apps folder is inside the test's own home.
func docAppsTestApp(t *testing.T) (*app, string, *[]string) {
	t.Helper()
	template := filepath.Join(t.TempDir(), "template")
	data, err := os.ReadFile("/usr/bin/true")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(template, data, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(docAppTemplateEnv, template)
	home, _ := filepath.EvalSymlinks(t.TempDir())
	a := newShellTestApp(t, home)
	a.startDocApps()
	if a.docApps == nil {
		t.Fatal("startDocApps left docApps nil")
	}
	t.Cleanup(func() { a.docApps.listener.Close() })
	a.docApps.appsFolder = filepath.Join(home, "Applications", docapps.AppsFolderName)
	var opened []string
	saved, savedRegister := openLauncher, registerLauncher
	openLauncher = func(path string) error { opened = append(opened, path); return nil }
	registerLauncher = func(path string) error { opened = append(opened, "registered:"+path); return nil }
	t.Cleanup(func() { openLauncher, registerLauncher = saved, savedRegister })
	doc := filepath.Join(home, "timer.htmlclay")
	if err := os.WriteFile(doc, []byte("<!DOCTYPE html><html><head><title>Focus &amp; Timer</title></head><body>0</body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	return a, doc, &opened
}

// answerInstall answers the first install question with choice once it appears.
func answerInstall(t *testing.T, a *app, choice string) {
	t.Helper()
	answerQuestion(t, a, appcore.RequestInstallApp, choice)
}

// answerQuestion answers the first question of kind with choice once it appears.
func answerQuestion(t *testing.T, a *app, kind, choice string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, p := range a.registry().Pending() {
			if p.Ask.Kind == kind {
				if err := a.registry().Answer(p.ID, p.Revision, choice, ""); err != nil {
					t.Errorf("answer: %v", err)
				}
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("no %s question was asked", kind)
}

// Install asks once in HTML Clay's window, then builds the launcher in
// ~/Applications/HTML Clay Apps, registers it and opens it. Bugs that fail it:
// building anywhere else, or opening before the launcher is registered.
func TestInstallDocumentAppAsksThenBuildsAndOpens(t *testing.T) {
	a, doc, opened := docAppsTestApp(t)
	if got := a.documentAppOffer(doc, false); got != server.AppOfferInstall {
		t.Fatalf("offer before install = %v, want install", got)
	}
	if got := a.documentAppOffer(doc, true); got != server.AppOfferNone {
		t.Fatalf("offer inside the app window = %v, want none", got)
	}
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installDocumentApp(doc); err != nil {
		t.Fatalf("install: %v", err)
	}
	launcher := filepath.Join(a.rt.home, "Applications", "HTML Clay Apps", "Focus & Timer.app")
	if len(*opened) != 2 || (*opened)[0] != "registered:"+launcher || (*opened)[1] != launcher {
		t.Fatalf("opened %v, want %s registered, then opened", *opened, launcher)
	}
	record, ok := a.docApps.store.ForDocument(doc)
	if !ok || record.LauncherPath != launcher || len(record.CDHash) != 40 {
		t.Fatalf("record = %+v, %v", record, ok)
	}
	if got := a.documentAppOffer(doc, false); got != server.AppOfferOpen {
		t.Fatalf("offer after install = %v, want open", got)
	}
	a.rt.cfg.SetDocumentAppsEnabled(false)
	if got := a.documentAppOffer(doc, false); got != server.AppOfferNone {
		t.Fatalf("offer with the item hidden = %v, want none", got)
	}
	other := filepath.Join(a.rt.home, "other.htmlclay")
	if err := os.WriteFile(other, []byte("<title>Other</title>"), 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- a.installDocumentApp(other) }()
	select {
	case err := <-done:
		var refusal server.ActionRefusal
		if !errors.As(err, &refusal) || refusal.Message != textInstallHidden {
			t.Fatalf("install with the item hidden = %v, want %q", err, textInstallHidden)
		}
	case <-time.After(2 * time.Second):
		answerInstall(t, a, installAnswerDeny)
		<-done
		t.Fatal("install with the item hidden asked the person instead of refusing")
	}
}

// Don't install leaves nothing behind and tells the page why. Bugs that fail it:
// treating any answer but deny as install, or building before the answer, which
// leaves a launcher behind after the person said no.
func TestInstallDocumentAppDeclined(t *testing.T) {
	a, doc, opened := docAppsTestApp(t)
	go answerInstall(t, a, installAnswerDeny)
	err := a.installDocumentApp(doc)
	var refusal server.ActionRefusal
	if !errors.As(err, &refusal) || refusal.Message != textInstallDeclined {
		t.Fatalf("declined install = %v", err)
	}
	if entries, _ := os.ReadDir(a.docApps.appsFolder); len(entries) != 0 {
		t.Fatalf("a declined install left %v", entries)
	}
	if len(*opened) != 0 {
		t.Fatalf("opened %v", *opened)
	}
}

// After Don't install, the document's install posts are refused for a while
// without a question, so a page cannot raise the install question in a loop; once
// that time is over the next install asks again. Bug that fails it: not recording
// the Don't install answer.
func TestADeclinedInstallStaysQuiet(t *testing.T) {
	a, doc, _ := docAppsTestApp(t)
	go answerInstall(t, a, installAnswerDeny)
	var refusal server.ActionRefusal
	if err := a.installDocumentApp(doc); !errors.As(err, &refusal) || refusal.Message != textInstallDeclined {
		t.Fatalf("declined install = %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- a.installDocumentApp(doc) }()
	select {
	case err := <-done:
		if !errors.As(err, &refusal) || refusal.Message != textInstallDeclined {
			t.Fatalf("install right after Don't install = %v, want %q", err, textInstallDeclined)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("an install right after Don't install asked the question again")
	}
	if n := len(a.registry().Pending()); n != 0 {
		t.Fatalf("%d questions pending after Don't install", n)
	}
	a.docApps.quiet.Lock()
	a.docApps.declinedAt[doc] = time.Now().Add(-installQuietFor)
	a.docApps.quiet.Unlock()
	go answerInstall(t, a, installAnswerDeny)
	if err := a.installDocumentApp(doc); !errors.As(err, &refusal) || refusal.Message != textInstallDeclined {
		t.Fatalf("install after the quiet time = %v, want a fresh question and %q", err, textInstallDeclined)
	}
}

// Two quick clicks on Install as app share one question, and one answer makes one
// app that both clicks open. Bug that fails it: building after the answer without
// looking again, which left "Focus & Timer.app" and "Focus & Timer 2.app".
func TestInstallDocumentAppTwiceAtOnceMakesOneApp(t *testing.T) {
	a, doc, opened := docAppsTestApp(t)
	errs := make(chan error, 2)
	for range 2 {
		go func() { errs <- a.installDocumentApp(doc) }()
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(a.registry().Pending()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	if n := len(a.registry().Pending()); n != 1 {
		t.Fatalf("two clicks raised %d questions, want 1 shared", n)
	}
	answerInstall(t, a, installAnswerInstall)
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatalf("install: %v", err)
		}
	}
	apps, _ := filepath.Glob(filepath.Join(a.docApps.appsFolder, "*.app"))
	if len(apps) != 1 {
		t.Fatalf("two clicks made %d launchers: %v", len(apps), apps)
	}
	var launches []string
	for _, p := range *opened {
		if !strings.HasPrefix(p, "registered:") {
			launches = append(launches, p)
		}
	}
	if len(launches) != 2 || launches[0] != launches[1] {
		t.Fatalf("opened %v, want the one launcher twice", *opened)
	}
}

// A launcher is told where its document serves now, and a moved document is a
// refusal that names the path, never a URL. Bug that fails it: a stale URL kept in
// the record, or serving a path that no longer exists.
func TestResolveLaunch(t *testing.T) {
	a, doc, _ := docAppsTestApp(t)
	record := docapps.Record{ID: docapps.NewID(), Name: "Focus Timer", DocumentPath: doc}
	launch := a.resolveLaunch(record)
	if launch.Type != "launch" || !strings.HasPrefix(launch.URL, launch.Origin+"/") || !strings.HasSuffix(launch.URL, "/timer.htmlclay") {
		t.Fatalf("launch = %+v", launch)
	}
	if err := os.Remove(doc); err != nil {
		t.Fatal(err)
	}
	launch = a.resolveLaunch(record)
	if launch.Type != "refuse" || launch.Code != docapps.RefuseMissing || launch.URL != "" || launch.Path != doc {
		t.Fatalf("missing document: %+v", launch)
	}
}

// The app's name is the document's first <title>. Bugs that fail it: a greedy
// pattern that runs from the head's title to an SVG's closing </title>, or not
// decoding entities.
func TestDocumentTitle(t *testing.T) {
	cases := map[string]string{
		"<html><head><title>First</title></head><body><svg><title>Icon</title></svg></body></html>": "First",
		"<html><head><title> Focus &amp; Timer </title></head></html>":                              "Focus & Timer",
		"<TITLE>Caps</TITLE>":                "Caps",
		"<html><body>no title</body></html>": "",
	}
	for in, want := range cases {
		if got := documentTitle([]byte(in)); got != want {
			t.Errorf("documentTitle(%q) = %q, want %q", in, got, want)
		}
	}
}
