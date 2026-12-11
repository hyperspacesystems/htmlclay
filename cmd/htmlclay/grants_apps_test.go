package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/tier"
)

// appGrantHost gives a host one installed HTML file app, so the app actions a
// dashboard page asks for name a real app.
func appGrantHost(t *testing.T, a *app, document string) htmlfileapps.Record {
	t.Helper()
	store, err := htmlfileapps.OpenStore(a.rt.configDir)
	if err != nil {
		t.Fatal(err)
	}
	grants, err := htmlfileapps.OpenGrants(a.rt.configDir)
	if err != nil {
		t.Fatal(err)
	}
	id := htmlfileapps.NewID()
	launcher := filepath.Join(t.TempDir(), "notes.desktop")
	entry := "[Desktop Entry]\n" + htmlfileapps.DesktopInstallKey + "=" + id + "\n"
	if err := os.WriteFile(launcher, []byte(entry), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := htmlfileapps.Record{ID: id, Name: "Notes", DocumentPath: document, LauncherPath: launcher, InstalledAt: time.Now().UTC()}
	if err := store.Put(rec); err != nil {
		t.Fatal(err)
	}
	a.htmlFileApps = &htmlFileAppsHost{store: store, grants: grants, served: htmlfileapps.NewServed(), children: map[string]*appChild{}}
	return rec
}

// refusalField decodes the field a 409 on the action route names.
func refusalField(t *testing.T, body string) string {
	t.Helper()
	var answer struct {
		Refusal struct {
			Field string `json:"field"`
		} `json:"refusal"`
	}
	if err := json.Unmarshal([]byte(body), &answer); err != nil {
		t.Fatalf("a refusal should be JSON: %s", body)
	}
	return answer.Refusal.Field
}

// appNever is the powers an installed app's Settings row lists as turned off.
func appNever(t *testing.T, s appcore.Snapshot, appID string) []string {
	t.Helper()
	for _, app := range s.InstalledApps {
		if app.ID == appID {
			return app.Never
		}
	}
	t.Fatalf("app %s is not in the snapshot", appID)
	return nil
}

// appPath is where an installed app opens its HTML file.
func appPath(t *testing.T, s appcore.Snapshot, appID string) string {
	t.Helper()
	for _, app := range s.InstalledApps {
		if app.ID == appID {
			return app.Path
		}
	}
	t.Fatalf("app %s is not in the snapshot", appID)
	return ""
}

// noOpenRequests waits until the snapshot lists no waiting request.
func noOpenRequests(t *testing.T, c *dashboardNoService) {
	t.Helper()
	grantWait(t, "the waiting requests to empty", func() bool { return len(c.snapshot().Requests) == 0 })
}

// TestDashboardAppDirectAndConfirmedGrants: on a host that installs HTML file
// apps and has no Mac app, the dashboard answers a waiting request and moves an
// app's own settings itself, while every grant that hands out access keeps its
// dialog, and a page's own path or any other argument name is refused.
// Bugs that fail it: nativeDashboardSnapshot hiding request.answer from the
// page, the direct grant accepting a path the page sent, or a Mac host running
// one of them.
func TestDashboardAppDirectAndConfirmedGrants(t *testing.T) {
	c, dir := grantDashboard(t)
	old := filepath.Join(filepath.Dir(dir), "old.html")
	writeTestFile(t, old, servedTestDocument)
	rec := appGrantHost(t, c.app, old)

	for _, typ := range []string{"request.answer", "app.claimFile", "app.locate", "app.allowAsking", "app.setAskAI", "app.new", "apps.setDanger"} {
		if !c.snapshot().Host.Can[typ] {
			t.Fatalf("the dashboard's snapshot does not offer %s on a host that installs apps", typ)
		}
	}

	t.Run("an install request is answered from the page", func(t *testing.T) {
		reply := askThroughRegistry(t, c.app, confirm.Ask{Kind: appcore.RequestInstallApp, Document: old, Detail: "Notes",
			Answers: []string{installAnswerDeny, installAnswerInstall}, Raise: true})
		waiting := waitForOpenRequests(t, c.app, 1)[0]
		status, body := c.act("install-1", "request.answer", map[string]any{"id": waiting.ID, "revision": waiting.Revision, "answer": installAnswerInstall})
		if status != http.StatusOK {
			t.Fatalf("request.answer from the dashboard = %d %s, want it answered now", status, body)
		}
		select {
		case answer := <-reply:
			if answer.Choice != installAnswerInstall {
				t.Fatalf("the install question was answered %q", answer.Choice)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the install question was never answered")
		}
	})

	t.Run("a path the page sends is refused", func(t *testing.T) {
		noOpenRequests(t, c)
		reply := askThroughRegistry(t, c.app, confirm.Ask{Kind: appcore.RequestNoFile, Document: old, Detail: "Notes",
			Answers: appcore.AnswersFor(appcore.RequestNoFile), Raise: true})
		t.Cleanup(func() { cancelOpenRequests(t, c.app) })
		waiting := waitForOpenRequests(t, c.app, 1)[0]
		status, body := c.act("answer-path", "request.answer", map[string]any{"id": waiting.ID, "revision": waiting.Revision, "answer": "choose-file", "path": "/tmp/x"})
		if code := refusalOf(t, status, body); code != appcore.RefuseBadArguments {
			t.Fatalf("request.answer with a path from the page = %s", code)
		}
		if field := refusalField(t, body); field != "path" {
			t.Fatalf("the refusal names %q, want path", field)
		}
		stillWaiting(t, reply)
	})

	t.Run("a claim needs the typed phrase", func(t *testing.T) {
		noOpenRequests(t, c)
		claim := confirm.Ask{Kind: appcore.RequestClaimDocument, Document: old, Folder: filepath.Base(filepath.Dir(old)), Path: filepath.Dir(old),
			Typed: true, Answers: appcore.AnswersFor(appcore.RequestClaimDocument), Raise: true}
		reply := askThroughRegistry(t, c.app, claim)
		waiting := waitForOpenRequests(t, c.app, 1)[0]
		status, body := c.act("claim-1", "request.answer", map[string]any{"id": waiting.ID, "revision": waiting.Revision, "answer": "allow", "text": "i understand"})
		if code := refusalOf(t, status, body); code != appcore.RefuseBadArguments {
			t.Fatalf("a claim answered %q = %s, want bad arguments", "i understand", code)
		}
		if field := refusalField(t, body); field != "text" {
			t.Fatalf("the refusal names %q, want text", field)
		}
		status, body = c.act("claim-2", "request.answer", map[string]any{"id": waiting.ID, "revision": waiting.Revision, "answer": "allow", "text": confirm.TypedPhrase})
		if status != http.StatusOK {
			t.Fatalf("the typed claim from the dashboard = %d %s", status, body)
		}
		select {
		case answer := <-reply:
			if answer.Choice != "allow" {
				t.Fatalf("the claim question was answered %q", answer.Choice)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the claim question was never answered")
		}
	})

	t.Run("Ask AI off and on both run at once", func(t *testing.T) {
		c.app.rt.confirmTrust = func(title, message, affirmative string) (bool, error) {
			t.Error("turning Ask AI asked a question")
			return false, nil
		}
		if status, body := c.act("askai-off", "app.setAskAI", map[string]any{"id": rec.ID, "on": false}); status != http.StatusOK {
			t.Fatalf("turning Ask AI off = %d %s, want it run now", status, body)
		}
		if never := appNever(t, c.snapshot(), rec.ID); !slices.Contains(never, "ai") {
			t.Fatalf("the app's turned-off powers = %v, want ai", never)
		}

		if status, body := c.act("askai-on", "app.setAskAI", map[string]any{"id": rec.ID, "on": true}); status != http.StatusOK {
			t.Fatalf("turning Ask AI on = %d %s, want it run now", status, body)
		}
		grantWait(t, "Ask AI to be on again", func() bool { return !slices.Contains(appNever(t, c.snapshot(), rec.ID), "ai") })
	})

	// The danger switch turns on only after the host's own question shows the
	// worst case, and turns off at once. Bugs that fail it: the switch running
	// as a safe preference, so any dashboard page turns it on with no question;
	// a question with other words than the warning; or turning off that asks.
	t.Run("the danger switch asks before it turns on and not before it turns off", func(t *testing.T) {
		asked := make(chan string, 1)
		c.app.rt.confirmTrust = func(title, message, affirmative string) (bool, error) {
			asked <- message + "|" + affirmative
			return true, nil
		}
		if status, body := c.act("danger-on", "apps.setDanger", map[string]any{"on": true}); status != http.StatusAccepted {
			t.Fatalf("turning the danger switch on = %d %s, want it asked first", status, body)
		}
		select {
		case got := <-asked:
			if want := appcore.TextGrantDangerOn + "|" + appcore.TextGrantDangerOnYes; got != want {
				t.Fatalf("the question was %q, want the worst-case warning %q", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("turning the danger switch on never asked")
		}
		grantWait(t, "the danger switch to be on", func() bool { return c.snapshot().Preferences.DangerApps })

		c.app.rt.confirmTrust = func(title, message, affirmative string) (bool, error) {
			t.Error("turning the danger switch off asked a question")
			return false, nil
		}
		if status, body := c.act("danger-off", "apps.setDanger", map[string]any{"on": false}); status != http.StatusOK {
			t.Fatalf("turning the danger switch off = %d %s, want it run now", status, body)
		}
		if c.snapshot().Preferences.DangerApps {
			t.Fatal("the danger switch is still on after the dashboard turned it off")
		}
	})

	t.Run("locate takes the file the picker chose", func(t *testing.T) {
		picked := filepath.Join(dir, "index.html")
		prompts := make(chan string, 1)
		c.app.rt.selectFile = func(prompt string) (string, bool, error) {
			prompts <- prompt
			return picked, true, nil
		}
		status, body := c.act("locate-1", "app.locate", map[string]any{"id": rec.ID, "path": "/etc/passwd"})
		if code := refusalOf(t, status, body); code != appcore.RefuseBadArguments {
			t.Fatalf("app.locate with a path from the page = %s", code)
		}
		if status, body := c.act("locate-2", "app.locate", map[string]any{"id": rec.ID}); status != http.StatusAccepted {
			t.Fatalf("app.locate = %d %s", status, body)
		}
		select {
		case <-prompts:
		case <-time.After(5 * time.Second):
			t.Fatal("no file picker opened")
		}
		grantWait(t, "the app to open the picked file", func() bool { return appPath(t, c.snapshot(), rec.ID) == picked })
	})

	t.Run("a Mac host still refuses both", func(t *testing.T) {
		c.app.shell = true
		t.Cleanup(func() { c.app.shell = false })
		reply := askThroughRegistry(t, c.app, confirm.Ask{Kind: appcore.RequestInstallApp, Document: old, Detail: "Notes",
			Answers: []string{installAnswerDeny, installAnswerInstall}, Raise: true})
		waiting := waitForOpenRequests(t, c.app, 1)[0]
		status, body := c.act("shell-1", "request.answer", map[string]any{"id": waiting.ID, "revision": waiting.Revision, "answer": installAnswerDeny})
		if code := refusalOf(t, status, body); code != appcore.RefuseNeedsConfirmation {
			t.Fatalf("request.answer on a Mac host = %s", code)
		}
		stillWaiting(t, reply)
		status, body = c.act("shell-2", "app.claimFile", map[string]any{"id": rec.ID})
		if code := refusalOf(t, status, body); code != appcore.RefuseNeedsConfirmation {
			t.Fatalf("app.claimFile on a Mac host = %s", code)
		}
	})
}

// cancelOpenRequests answers every waiting request with the first answer that
// grants nothing and closes it, so the next step starts from no questions.
func cancelOpenRequests(t *testing.T, a *app) {
	t.Helper()
	for _, p := range a.registry().Pending() {
		for _, choice := range p.Ask.Answers {
			if choice != "allow" && choice != "install" {
				_ = a.registry().Answer(p.ID, p.Revision, choice, "", "")
				break
			}
		}
		a.registry().Close(p.ID)
	}
}

// TestUnknownDocumentAnswersAndDialogClaim: wherever HTML file apps install, the
// HTML file warning offers This File Is Mine and never a one-click trust, and
// the dialog's third button opens the typed claim instead of allowing the file
// for its code. Bugs that fail it: unknownDocumentAnswers keeping trust on a
// platform with apps, or the dialog mapping Always to allow-for-this-file.
func TestUnknownDocumentAnswersAndDialogClaim(t *testing.T) {
	for _, goos := range []string{"darwin", "windows", "linux"} {
		answers := unknownDocumentAnswers(goos)
		if htmlfileapps.AvailableOn(goos) {
			if !slices.Contains(answers, documentAnswerClaim) || slices.Contains(answers, documentAnswerTrust) {
				t.Fatalf("the warning's answers on %s = %v, want This File Is Mine and no trust", goos, answers)
			}
			continue
		}
		if slices.Contains(answers, documentAnswerClaim) || !slices.Contains(answers, documentAnswerTrust) {
			t.Fatalf("the warning's answers on %s = %v, want the one-click trust where apps do not install", goos, answers)
		}
	}

	if !htmlfileapps.AvailableOn(runtime.GOOS) {
		t.Skip("only a platform that installs HTML file apps drops the one-click trust")
	}
	home := evalTempHome(t)
	a := newTestApp(t, home)
	t.Cleanup(a.stopRequests)
	a.nativeGrants = true
	doc := filepath.Join(home, "proj", "page.html")
	writeTestFile(t, doc, tierTestPage)
	downloadedHere(t, a, doc)
	path := real(t, doc)

	var always string
	a.rt.confirmDocument = func(title, message string, labels platform.ConfirmLabels) (platform.ConfirmChoice, error) {
		always = labels.Always
		return platform.ConfirmAllowAlways, nil
	}
	a.askDocument(path, "ai-edit")
	var claim confirm.Pending
	waitFor(t, "the This File Is Mine question to open", func() bool {
		for _, p := range a.registry().Pending() {
			if p.Ask.Kind == appcore.RequestClaimDocument && p.Ask.Document == path {
				claim = p
				return true
			}
		}
		return false
	})
	if always != documentDialogClaimLabel {
		t.Fatalf("the dialog offered Always as %q, want %q", always, documentDialogClaimLabel)
	}
	if !claim.Ask.Typed {
		t.Fatalf("the This File Is Mine question = %+v, want a typed one", claim.Ask)
	}
	if v := a.tierOf(path); v.Tier == tier.Mine {
		t.Fatal("the file became the person's before the typed answer")
	}
	if err := a.registry().Answer(claim.ID, claim.Revision, "allow", "", confirm.TypedPhrase); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	waitFor(t, "the claim to be recorded", func() bool {
		v, _ := a.readTier(path)
		return v.Tier == tier.Mine
	})
}
