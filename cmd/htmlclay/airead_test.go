//go:build darwin || linux

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/aiedit"
	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/config"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/platform"
)

// stubAIRead makes every AI read in the test return findings at once, and
// counts the reads.
func stubAIRead(t *testing.T, findings []aiedit.Finding) *atomic.Int32 {
	t.Helper()
	var reads atomic.Int32
	saved := aiReadWith
	aiReadWith = func(context.Context, []byte, aiedit.ReadOptions) (aiedit.ReadResult, error) {
		reads.Add(1)
		return aiedit.ReadResult{Findings: findings, Engine: "Claude Code"}, nil
	}
	t.Cleanup(func() { aiReadWith = saved })
	return &reads
}

// aiReadTestFolder serves nothing and holds the test's HTML files, like the
// one-file site folder of the C7 tests.
func aiReadTestFolder(t *testing.T, a *app) string {
	t.Helper()
	dir := filepath.Join(a.rt.home, "keep")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	a.startServed()
	t.Cleanup(func() { a.served.Close() })
	return dir
}

// installQuestion waits for the open install question that satisfies ok.
func installQuestion(t *testing.T, a *app, ok func(confirm.Pending) bool) confirm.Pending {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, p := range a.registry().Pending() {
			if p.Ask.Kind == appcore.RequestInstallApp && ok(p) {
				return p
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no install question reached the wanted state")
	return confirm.Pending{}
}

// awaitInstalled waits for one installHTMLFileApp started in a goroutine.
func awaitInstalled(t *testing.T, installed <-chan error) {
	t.Helper()
	select {
	case err := <-installed:
		if err != nil {
			t.Fatalf("install: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("install never finished")
	}
}

// TestAIReadAdviceChangesNoGrant guards A4: with the read on, installing an
// app from elsewhere shows the read's findings on the install question and
// raises its revision once, so an Install click on the sheet as it was is
// refused, and the app installs exactly as it would with the read off: from
// elsewhere, unclaimed, with the reach its code names and no grants. Bugs
// that fail it: the advice never reaching the question; findings shown
// without a revision bump; the read writing the owner, the reach or a grant;
// a second read after the answer.
func TestAIReadAdviceChangesNoGrant(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	a.rt.cfg.SetAIReadAppsEnabled(true)
	reads := stubAIRead(t, []aiedit.Finding{{Kind: aiedit.ReadSendsData, Host: "api.example.com", Line: 1}})
	doc := filepath.Join(aiReadTestFolder(t, a), "ext.htmlclay")
	writeTestFile(t, doc, c7ElsewhereHTML)
	downloadedHere(t, a, doc)

	installed := make(chan error, 1)
	go func() { installed <- a.installHTMLFileApp(doc) }()
	p := installQuestion(t, a, func(p confirm.Pending) bool {
		return p.Ask.AIRead != nil && p.Ask.AIRead.State == htmlfileapps.AIReadDone
	})
	want := []htmlfileapps.AIFinding{{Kind: aiedit.ReadSendsData, Host: "api.example.com", Line: 1}}
	if !slices.Equal(p.Ask.AIRead.Findings, want) {
		t.Fatalf("findings on the question = %+v, want %+v", p.Ask.AIRead.Findings, want)
	}
	if p.Ask.AIRead.Engine != "Claude Code" {
		t.Fatalf("the question's read names engine %q, want the tool that read it", p.Ask.AIRead.Engine)
	}
	if p.Revision != 2 {
		t.Fatalf("revision = %d after findings arrived, want 2", p.Revision)
	}
	if err := a.registry().Answer(p.ID, 1, installAnswerInstall, "", ""); !errors.Is(err, confirm.ErrRequestChanged) {
		t.Fatalf("an Install click on the sheet before the findings = %v, want ErrRequestChanged", err)
	}
	if err := a.registry().Answer(p.ID, p.Revision, installAnswerInstall, "", ""); err != nil {
		t.Fatalf("install answer: %v", err)
	}
	awaitInstalled(t, installed)

	rec, ok := a.htmlFileApps.store.ForDocument(doc)
	if !ok {
		t.Fatal("no record after the install")
	}
	wantReach := []string{"https://api.example.com", "https://img.example.com"}
	if rec.Owner != htmlfileapps.OwnerElsewhere || rec.Claimed || !slices.Equal(rec.Code.Reach, wantReach) {
		t.Fatalf("record owner %s claimed %v reach %q, want elsewhere, unclaimed, %q", rec.Owner, rec.Claimed, rec.Code.Reach, wantReach)
	}
	if rows := a.htmlFileApps.grants.Rows(rec.ID); len(rows) != 0 {
		t.Fatalf("grants after an install with advice = %+v, want none", rows)
	}
	if n := reads.Load(); n != 1 {
		t.Fatalf("reads = %d, want 1", n)
	}
}

// TestAIReadRunsOnlyWhenOnForAnAppFromElsewhere guards A4's opt in: the read
// is off on a new install, and with it off, or for the person's own file with
// it on, the install question carries no AI read and no read starts. Bugs
// that fail it: a default of on, or a read for a file that is the person's
// own.
func TestAIReadRunsOnlyWhenOnForAnAppFromElsewhere(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	reads := stubAIRead(t, nil)
	dir := aiReadTestFolder(t, a)
	install := func(name string, downloaded bool, owner htmlfileapps.Owner) {
		t.Helper()
		doc := filepath.Join(dir, name)
		writeTestFile(t, doc, c7ElsewhereHTML)
		if downloaded {
			downloadedHere(t, a, doc)
		}
		installed := make(chan error, 1)
		go func() { installed <- a.installHTMLFileApp(doc) }()
		p := installQuestion(t, a, func(p confirm.Pending) bool { return p.Ask.Document == doc })
		if p.Ask.Owner != string(owner) {
			t.Fatalf("%s: owner %q, want %q", name, p.Ask.Owner, owner)
		}
		if p.Ask.AIRead != nil {
			t.Fatalf("%s: the install question carries an AI read %+v", name, p.Ask.AIRead)
		}
		if err := a.registry().Answer(p.ID, p.Revision, installAnswerInstall, "", ""); err != nil {
			t.Fatalf("%s: install answer: %v", name, err)
		}
		awaitInstalled(t, installed)
	}
	if a.rt.cfg.AIReadAppsEnabled() {
		t.Fatal("the AI read is on before the person turned it on")
	}
	install("off.htmlclay", true, htmlfileapps.OwnerElsewhere)
	a.rt.cfg.SetAIReadAppsEnabled(true)
	install("mine.htmlclay", false, htmlfileapps.OwnerYours)
	if n := reads.Load(); n != 0 {
		t.Fatalf("reads = %d, want none", n)
	}
}

// TestAIReadAppsPreferenceIsOffUntilTurnedOn guards the setting: off on a new
// install, prefs.set turns it on in config and in the snapshot, and a reload
// keeps it. Bugs that fail it: the key missing from setPreference or from the
// snapshot's preferences, or not saved.
func TestAIReadAppsPreferenceIsOffUntilTurnedOn(t *testing.T) {
	home := evalTempHome(t)
	cfgBase := t.TempDir()
	a := buildTestApp(t, home, cfgBase)
	if a.rt.cfg.AIReadAppsEnabled() {
		t.Fatal("the AI read is on by default")
	}
	snapshot, refusal := a.do(context.Background(), coreAction(t, "air-1", "prefs.set", map[string]any{"key": "aiReadApps", "value": true}), ChannelTray)
	if refusal != nil {
		t.Fatalf("prefs.set aiReadApps refused: %+v", refusal)
	}
	if !snapshot.Preferences.AIReadApps {
		t.Error("the snapshot still shows the AI read off")
	}
	reloaded, _, err := config.LoadFrom(cfgBase, platform.DirIdentity)
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	if !reloaded.AIReadAppsEnabled() {
		t.Error("the AI read is off again after a reload")
	}
}

// TestAIReadOfWordsEveryOutcome guards how a read's outcome reaches the sheet:
// too large and no Claude Code get their own reasons, every other error is a
// read that did not finish, and findings carry over as they are. Bug that
// fails it: a missing Claude Code shown as a read that did not finish.
func TestAIReadOfWordsEveryOutcome(t *testing.T) {
	cases := []struct {
		err  error
		want htmlfileapps.AIRead
	}{
		{&aiedit.Error{Code: "too_large"}, htmlfileapps.AIRead{State: htmlfileapps.AIReadFailed, Reason: htmlfileapps.AIReadTooLarge}},
		{&aiedit.Error{Code: "engine_unavailable"}, htmlfileapps.AIRead{State: htmlfileapps.AIReadFailed, Reason: htmlfileapps.AIReadNoTool}},
		{&aiedit.Error{Code: "engine_failed"}, htmlfileapps.AIRead{State: htmlfileapps.AIReadFailed, Reason: htmlfileapps.AIReadDidNotFinish}},
		{context.DeadlineExceeded, htmlfileapps.AIRead{State: htmlfileapps.AIReadFailed, Reason: htmlfileapps.AIReadDidNotFinish}},
	}
	for _, tc := range cases {
		if got := aiReadOf(aiedit.ReadResult{}, tc.err); !slices.Equal(got.Findings, tc.want.Findings) || got.State != tc.want.State || got.Reason != tc.want.Reason {
			t.Errorf("aiReadOf(%v) = %+v, want %+v", tc.err, got, tc.want)
		}
	}
	got := aiReadOf(aiedit.ReadResult{Findings: []aiedit.Finding{{Kind: aiedit.ReadTracks, Host: "stats.example.org", Line: 6}}, Engine: "Gemini"}, nil)
	if got.State != htmlfileapps.AIReadDone || got.Engine != "Gemini" || !slices.Equal(got.Findings, []htmlfileapps.AIFinding{{Kind: "tracks", Host: "stats.example.org", Line: 6}}) {
		t.Errorf("aiReadOf(findings) = %+v", got)
	}
}

// TestAIReadOffStopsAReadInProgress guards A4's switch going off: turning the
// read off through prefs.set stops the read a question is waiting on, takes it
// off the question without raising its revision, and the answer still counts.
// Bugs that fail it: a switch that only stops the next read, or a stop that
// makes the person look again.
func TestAIReadOffStopsAReadInProgress(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	a.rt.cfg.SetAIReadAppsEnabled(true)
	stopped := make(chan struct{})
	saved := aiReadWith
	aiReadWith = func(ctx context.Context, _ []byte, _ aiedit.ReadOptions) (aiedit.ReadResult, error) {
		<-ctx.Done()
		close(stopped)
		return aiedit.ReadResult{}, ctx.Err()
	}
	t.Cleanup(func() { aiReadWith = saved })
	doc := filepath.Join(aiReadTestFolder(t, a), "ext.htmlclay")
	writeTestFile(t, doc, c7ElsewhereHTML)
	downloadedHere(t, a, doc)

	installed := make(chan error, 1)
	go func() { installed <- a.installHTMLFileApp(doc) }()
	before := installQuestion(t, a, func(p confirm.Pending) bool { return p.Ask.AIRead != nil })

	snapshot, refusal := a.do(context.Background(), coreAction(t, "air-off-1", "prefs.set", map[string]any{"key": "aiReadApps", "value": false}), ChannelTray)
	if refusal != nil {
		t.Fatalf("prefs.set aiReadApps false refused: %+v", refusal)
	}
	if snapshot.Preferences.AIReadApps {
		t.Error("the snapshot still shows the AI read on")
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the read kept running after the switch went off")
	}
	after := installQuestion(t, a, func(p confirm.Pending) bool { return p.Ask.Document == doc && p.Ask.AIRead == nil })
	if after.Revision != before.Revision {
		t.Fatalf("revision = %d after the read was taken off, want %d", after.Revision, before.Revision)
	}
	if err := a.registry().Answer(after.ID, after.Revision, installAnswerInstall, "", ""); err != nil {
		t.Fatalf("install answer: %v", err)
	}
	awaitInstalled(t, installed)
}

// TestAIReadRunsOncePerFileContent guards A4's shared read: two questions
// about files with the same code run the read once, and both show the same
// findings. Bug that fails it: every question starting its own read.
func TestAIReadRunsOncePerFileContent(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	a.rt.cfg.SetAIReadAppsEnabled(true)
	var reads atomic.Int32
	release := make(chan struct{})
	saved := aiReadWith
	aiReadWith = func(ctx context.Context, _ []byte, _ aiedit.ReadOptions) (aiedit.ReadResult, error) {
		reads.Add(1)
		select {
		case <-release:
		case <-ctx.Done():
			return aiedit.ReadResult{}, ctx.Err()
		}
		return aiedit.ReadResult{Findings: []aiedit.Finding{{Kind: aiedit.ReadSendsData, Host: "api.example.com", Line: 1}}, Engine: "Claude Code"}, nil
	}
	t.Cleanup(func() { aiReadWith = saved })
	dir := aiReadTestFolder(t, a)
	docs := []string{filepath.Join(dir, "one.htmlclay"), filepath.Join(dir, "two.htmlclay")}
	for _, doc := range docs {
		writeTestFile(t, doc, c7ElsewhereHTML)
		downloadedHere(t, a, doc)
	}

	installed := make([]chan error, len(docs))
	questions := make([]confirm.Pending, len(docs))
	for i, doc := range docs {
		installed[i] = make(chan error, 1)
		go func(doc string, out chan error) { out <- a.installHTMLFileApp(doc) }(doc, installed[i])
		questions[i] = installQuestion(t, a, func(p confirm.Pending) bool { return p.Ask.Document == doc })
	}
	close(release)
	done := func(doc string) func(confirm.Pending) bool {
		return func(p confirm.Pending) bool {
			return p.Ask.Document == doc && p.Ask.AIRead != nil && p.Ask.AIRead.State == htmlfileapps.AIReadDone
		}
	}
	for i, doc := range docs {
		questions[i] = installQuestion(t, a, done(doc))
	}
	if !slices.Equal(questions[0].Ask.AIRead.Findings, questions[1].Ask.AIRead.Findings) {
		t.Fatalf("findings on the two questions = %+v and %+v, want the same", questions[0].Ask.AIRead.Findings, questions[1].Ask.AIRead.Findings)
	}
	if n := reads.Load(); n != 1 {
		t.Fatalf("reads = %d for two files with the same code, want 1", n)
	}
	for i := range docs {
		if err := a.registry().Answer(questions[i].ID, questions[i].Revision, installAnswerInstall, "", ""); err != nil {
			t.Fatalf("install answer %d: %v", i, err)
		}
	}
	for _, out := range installed {
		awaitInstalled(t, out)
	}
}

// TestAIReadRetriesAFailedRead guards A4's shared read's one exception: a read
// that did not finish (a transient engine error) is not remembered, so the
// next question about the same code asks again. Bug that fails it: caching a
// read that did not finish.
func TestAIReadRetriesAFailedRead(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	a.rt.cfg.SetAIReadAppsEnabled(true)
	var reads atomic.Int32
	saved := aiReadWith
	aiReadWith = func(context.Context, []byte, aiedit.ReadOptions) (aiedit.ReadResult, error) {
		if reads.Add(1) == 1 {
			return aiedit.ReadResult{}, &aiedit.Error{Code: "engine_failed"}
		}
		return aiedit.ReadResult{Findings: []aiedit.Finding{{Kind: aiedit.ReadSendsData, Host: "api.example.com", Line: 1}}, Engine: "Claude Code"}, nil
	}
	t.Cleanup(func() { aiReadWith = saved })
	dir := aiReadTestFolder(t, a)
	docs := []string{filepath.Join(dir, "one.htmlclay"), filepath.Join(dir, "two.htmlclay")}
	for _, doc := range docs {
		writeTestFile(t, doc, c7ElsewhereHTML)
		downloadedHere(t, a, doc)
	}

	install := func(doc string) confirm.Pending {
		t.Helper()
		installed := make(chan error, 1)
		go func() { installed <- a.installHTMLFileApp(doc) }()
		p := installQuestion(t, a, func(p confirm.Pending) bool {
			return p.Ask.Document == doc && p.Ask.AIRead != nil && p.Ask.AIRead.State != htmlfileapps.AIReadRunning
		})
		if err := a.registry().Answer(p.ID, p.Revision, installAnswerInstall, "", ""); err != nil {
			t.Fatalf("%s: install answer: %v", filepath.Base(doc), err)
		}
		awaitInstalled(t, installed)
		return p
	}
	if first := install(docs[0]); first.Ask.AIRead.Reason != htmlfileapps.AIReadDidNotFinish {
		t.Fatalf("the first question's read = %+v, want a read that did not finish", first.Ask.AIRead)
	}
	second := install(docs[1])
	if second.Ask.AIRead.State != htmlfileapps.AIReadDone || len(second.Ask.AIRead.Findings) != 1 {
		t.Fatalf("the second question's read = %+v, want the retried findings", second.Ask.AIRead)
	}
	if n := reads.Load(); n != 2 {
		t.Fatalf("reads = %d, want 2 (the failed read asked again)", n)
	}
}
