package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/panphora/htmlclay/internal/aiedit"
	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/codeset"
	"github.com/panphora/htmlclay/internal/recents"
	"github.com/panphora/htmlclay/internal/server"
	"github.com/panphora/htmlclay/internal/shellapi"
	"github.com/panphora/htmlclay/internal/tier"
)

// New App (01-design.md, "Making a new app"): the panel's card takes one
// sentence, the person's own AI engine writes an HTML file, and HTML Clay
// saves it in ~/htmlclay as theirs, pins any outside script, and offers
// Install.
const (
	newAppMaxSentence  = 500
	newAppMaxFile      = 512 << 10
	newAppTimeout      = 5 * time.Minute
	noticeNewAppFailed = "newAppFailed"
)

// newAppRun is the one New App writing a file now.
type newAppRun struct {
	started  time.Time
	sentence string
	cancel   context.CancelFunc
	stopped  bool
}

// newAppSystem is the system prompt New App sends the person's engine. It is
// not copy a person reads. It follows the ClayJS guide's save model (the
// saved HTML is the record), so the file saves itself in HTML Clay.
const newAppSystem = `You write one complete HTML file that works as a small app, from the person's one-sentence description. HTML Clay saves your answer as an HTML file on their Mac and offers to install it as its own Mac app.

Answer with the HTML file only. Start with <!DOCTYPE html> and end with </html>. No Markdown fences and no words before or after it.

The file:
- Starts with <html lang="en" autosave> so HTML Clay saves it by itself.
- Loads ClayJS in <head> with exactly <script src="https://clayjs.com/v1/clay.js"></script> and loads nothing else from outside: no other scripts, stylesheets, fonts or images. All CSS goes in one <style> element and all other JavaScript in inline <script> elements.
- Has a <title> that names the app in two or three words.
- Keeps every piece of the person's data in the page itself, because the saved HTML is the record: text in elements, settings in attributes, and form controls marked with the persist attribute. Each repeated item gets a data-id. Never keep data in localStorage, IndexedDB or cookies.
- Never rewrites or rebuilds saved content when it starts: it reads what the HTML already holds and changes it only when the person does something.
- Puts controls that only make sense while editing behind show-when:editmode="true", when it has any.
- Looks calm and plain: system fonts, one accent color, comfortable spacing, and a layout that works from 360 pixels wide.

Mac app powers (use only what the description needs):
- Declare powers in <head> with <script type="text/x-clay-app">{"window": {"width": 420, "height": 560}, "can": ["notifications"]}</script>. Powers: "notifications", "clipboard", "shortcuts", "menu-bar", "always-on-top", "files", "full-access". Declare "full-access" only when the description needs to run commands or read and write files anywhere.
- In script, await clay.use("notifications") returns the feature, or null in a browser tab or when the person said no: always handle null. Features: notifications.show({title, body}); clipboard.writeText(text) and readText(); shortcuts.register("CmdOrCtrl+Shift+J", onPress); clay.use("menu-bar") with set({title, menu: [{id, label}], keepRunning}) and onSelect(id => ...); clay.use("always-on-top") with set(true); clay.use("files") with chooseFolder() and chooseFile(); clay.use("full-access") with run(command, args) and readText(path). With no declaration: clay.use("app") with setTitle(text) and setBadge(text), and clay.use("ai") with ask(prompt).
- Time with Date.now(), never by counting timer ticks, because timers slow down while the window is closed.`

var (
	htmlStart = regexp.MustCompile(`(?i)<!doctype\s+html|<html[\s>]`)
	htmlEnd   = regexp.MustCompile(`(?i)</html\s*>`)
	errNoHTML = errors.New("the answer held no HTML file")
)

// startNewApp is app.new: it starts writing, or says why it cannot.
func (a *app) startNewApp(sentence string) *appcore.Refusal {
	d := a.htmlFileApps
	if d == nil || !a.rt.cfg.HTMLFileAppsEnabled() {
		return &appcore.Refusal{Code: appcore.RefuseAppFailed}
	}
	sentence = strings.TrimSpace(sentence)
	if sentence == "" || utf8.RuneCountInString(sentence) > newAppMaxSentence {
		return &appcore.Refusal{Code: appcore.RefuseBadArguments, Field: "prompt"}
	}
	def, engines := a.rt.cfg.AIEditEngines()
	if _, ready, _ := aiedit.AskReady(def, engines, false); !ready && os.Getenv("MOCK_MODEL") != "1" {
		a.setNotice("new-app-no-engine")
		return nil
	}
	if d.notice() == "new-app-no-engine" {
		a.setNotice("")
	}
	ctx, cancel := context.WithTimeout(context.Background(), newAppTimeout)
	run := &newAppRun{started: time.Now(), sentence: sentence, cancel: cancel}
	d.newAppMu.Lock()
	if d.newApp != nil {
		d.newAppMu.Unlock()
		cancel()
		return &appcore.Refusal{Code: appcore.RefuseNotAllowedNow}
	}
	d.newApp = run
	d.newAppMu.Unlock()
	a.changed()
	go a.makeNewApp(ctx, run)
	return nil
}

// stopNewApp is the card's Stop: the engine stops and nothing is saved.
func (a *app) stopNewApp() {
	d := a.htmlFileApps
	if d == nil {
		return
	}
	d.newAppMu.Lock()
	run := d.newApp
	if run != nil {
		run.stopped = true
	}
	d.newAppMu.Unlock()
	if run != nil {
		run.cancel()
	}
}

// newAppFacts is the card's state for the snapshot: nil when nothing runs.
func (a *app) newAppFacts() *appcore.NewAppRun {
	d := a.htmlFileApps
	if d == nil {
		return nil
	}
	d.newAppMu.Lock()
	defer d.newAppMu.Unlock()
	if d.newApp == nil {
		return nil
	}
	return &appcore.NewAppRun{Sentence: d.newApp.sentence, Started: d.newApp.started.UTC().Format(time.RFC3339)}
}

// makeNewApp writes, saves and offers the new app. A failure the person did
// not cause shows HTML Clay's notification; a Stop shows nothing.
func (a *app) makeNewApp(ctx context.Context, run *newAppRun) {
	def, engines := a.rt.cfg.AIEditEngines()
	result, err := askAIWith(ctx, aiedit.AskRequest{System: newAppSystem, Prompt: run.sentence},
		aiedit.AskOptions{Default: def, Engines: engines, Models: a.rt.cfg.AIEditModels(), Efforts: a.rt.cfg.AIEditEfforts(), Mock: os.Getenv("MOCK_MODEL") == "1"}, nil)
	var doc []byte
	if err == nil {
		doc, err = newAppHTML(result.Text)
	}
	var path string
	if err == nil {
		doc = pinNewAppScripts(ctx, doc)
		// A Stop or the time limit while scripts were pinned saves nothing.
		if err = ctx.Err(); err == nil {
			path, err = a.saveNewApp(doc)
		}
	}
	d := a.htmlFileApps
	d.newAppMu.Lock()
	stopped := run.stopped
	if d.newApp == run {
		d.newApp = nil
	}
	d.newAppMu.Unlock()
	run.cancel()
	a.changed()
	if err != nil {
		if !stopped {
			a.rt.logger.Printf("New App did not make a file: %v", err)
			a.notice(shellapi.Notice{ID: "new-app-failed-" + newHandleID()[:8], Kind: noticeNewAppFailed, Name: cutRunes(run.sentence, 40)})
		}
		return
	}
	// The person asked for this file, so it is in Recent HTML files, and
	// declining Install keeps it there and opens nothing; an install that
	// failed opens the file, so what the engine wrote is in view.
	a.noteOpen(path, recents.HowFile, true)
	if err := a.installHTMLFileApp(path); err != nil {
		var declined server.ActionRefusal
		if errors.As(err, &declined) {
			return
		}
		a.rt.logger.Printf("Could not install the new app %s: %v", path, err)
		if refusal := a.openPath(path); refusal != nil {
			a.rt.logger.Printf("Could not open the new app's file %s: %s", path, refusal.Code)
		}
	}
}

// newAppHTML takes the HTML file out of the engine's answer: from <!DOCTYPE
// or <html to the last </html>, which drops a Markdown fence or a sentence
// around it.
func newAppHTML(text string) ([]byte, error) {
	start := htmlStart.FindStringIndex(text)
	ends := htmlEnd.FindAllStringIndex(text, -1)
	if start == nil || len(ends) == 0 || ends[len(ends)-1][1] <= start[0] {
		return nil, errNoHTML
	}
	doc := text[start[0]:ends[len(ends)-1][1]]
	if len(doc) > newAppMaxFile {
		return nil, fmt.Errorf("the HTML file is %d bytes, more than %d", len(doc), newAppMaxFile)
	}
	return []byte(doc + "\n"), nil
}

// pinNewAppScripts pins or copies in any https script the engine added besides
// ClayJS, as Pin These Scripts does, so the new app can ask for full access. A
// relative script is left alone: the file has no folder of its own yet. A
// script it cannot fix stays, and the app explains it on first use.
func pinNewAppScripts(ctx context.Context, doc []byte) []byte {
	set, err := codeset.Of(doc)
	if err != nil || len(set.Unpinned) == 0 {
		return doc
	}
	var outside []string
	for _, src := range set.Unpinned {
		if u, err := url.Parse(strings.TrimSpace(src)); err == nil && u.Scheme == "https" {
			outside = append(outside, src)
		}
	}
	if len(outside) == 0 {
		return doc
	}
	fixes := planScriptFixes(ctx, doc, outside, "", "null")
	fixed, err := applyScriptFixes(doc, fixes)
	if err != nil || checkFixed(fixed, fixes) != nil {
		return doc
	}
	return fixed
}

// saveNewApp writes the new file to a free name in ~/htmlclay and records it
// as the person's own, because HTML Clay wrote it for them.
func (a *app) saveNewApp(doc []byte) (string, error) {
	dir, refusal := a.newFileDir()
	if refusal != nil {
		return "", fmt.Errorf("~/htmlclay cannot hold a new file (%s)", refusal.Code)
	}
	path, err := createFreeDocument(dir, numberedName(newAppSlug(documentTitle(doc)), "-", ".htmlclay"), doc)
	if err != nil {
		return "", err
	}
	if err := a.recordMadeDocument(path, tier.HowCreated); err != nil {
		a.rt.logger.Printf("Could not record %s as yours: %v", path, err)
	}
	return path, nil
}

// newAppSlug is a file name from the app's <title>: lowercase letters and
// digits joined by "-", at most 40, or "new-app".
func newAppSlug(title string) string {
	var b strings.Builder
	gap := false
	for _, r := range strings.ToLower(title) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			if gap && b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r)
			gap = false
			if b.Len() >= 40 {
				break
			}
			continue
		}
		gap = true
	}
	if b.Len() == 0 {
		return "new-app"
	}
	return b.String()
}

// cutRunes cuts s to at most n characters, ending with "…" when it cut.
func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}
