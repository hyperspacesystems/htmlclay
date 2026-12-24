package server

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/session"
	"github.com/panphora/htmlclay/internal/specwire"
	"github.com/panphora/htmlclay/internal/testutil"
	"github.com/panphora/htmlclay/internal/versions"
)

type catchUpCall struct {
	tag, html, generation, writer string
}

type fakeConverter struct {
	mu     sync.Mutex
	calls  []catchUpCall
	answer func(catchUpCall) PageCatchUp
}

func (c *fakeConverter) convert(_ context.Context, tag string, html []byte, generation, writer string) (PageCatchUp, error) {
	call := catchUpCall{tag: tag, html: string(html), generation: generation, writer: writer}
	c.mu.Lock()
	c.calls = append(c.calls, call)
	answer := c.answer
	c.mu.Unlock()
	return answer(call), nil
}

func (c *fakeConverter) made() []catchUpCall {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]catchUpCall(nil), c.calls...)
}

func (c *fakeConverter) set(answer func(catchUpCall) PageCatchUp) {
	c.mu.Lock()
	c.answer = answer
	c.mu.Unlock()
}

// savedAfterCatchUp is the service's answer for an edit: the new tag, and the
// file as a save of it writes it (here, the article restamped).
func savedAfterCatchUp(call catchUpCall) PageCatchUp {
	return PageCatchUp{
		Kind: "edited",
		Tag:  pageStateYJS("caught-" + versions.Hash([]byte(call.html))[:12]),
		HTML: strings.Replace(call.html, `data-rev="1"`, `data-rev="saved"`, 1),
	}
}

func (fx *pageStateFixture) converter(answer func(catchUpCall) PageCatchUp) *fakeConverter {
	c := &fakeConverter{answer: answer}
	fx.srv.ls.SetPageConverter(c.convert)
	return c
}

// savedPage is a page a tab saved with its state, the record that save stored.
func savedPage(t *testing.T, fx *pageStateFixture, name string) (*session.File, versions.PageStateRecord) {
	t.Helper()
	fx.write(t, name, pageStateDocument("", "one"))
	f := fx.open(t, name)
	fx.serve(t, name, nil)
	if w := fx.save(t, f, pageStateDocument(pageStateYJS("state-1"), "two")); w.Code != 200 {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	return f, fx.stateFor(t, f)
}

func editOnDisk(t *testing.T, path, from, to string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	next := []byte(strings.Replace(string(data), from, to, 1))
	if string(next) == string(data) {
		t.Fatalf("the edit %q -> %q changed nothing", from, to)
	}
	if err := os.WriteFile(path, next, 0644); err != nil {
		t.Fatal(err)
	}
	return next
}

func onDisk(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestCatchUpOnTheFirstReadAfterHTMLClayWasQuit(t *testing.T) {
	fx := newPageStateFixture(t)
	f, saved := savedPage(t, fx, "quit.htmlclay")
	fx.start(t)
	conv := fx.converter(savedAfterCatchUp)
	outside := editOnDisk(t, f.AbsPath, ">two<", ">three<")

	f = fx.open(t, "quit.htmlclay")
	w := fx.serve(t, "quit.htmlclay", nil)
	if w.Code != 200 {
		t.Fatalf("serve: %d", w.Code)
	}
	calls := conv.made()
	if len(calls) != 1 || calls[0].tag != saved.Tag || calls[0].generation != saved.Generation || calls[0].html != string(outside) {
		t.Fatalf("catch-up calls = %+v, want one from the saved record for the outside bytes", calls)
	}
	want := savedAfterCatchUp(calls[0])
	if got := onDisk(t, f.AbsPath); got != want.HTML {
		t.Fatalf("the file was not saved once after the catch-up:\n%s", got)
	}
	if !strings.Contains(w.Body.String(), want.Tag) {
		t.Fatalf("the first read did not serve the caught-up state")
	}
	record := fx.stateFor(t, f)
	if record.Generation != saved.Generation || record.Tag != want.Tag {
		t.Fatalf("record = %+v, want the caught-up tag in generation %s", record, saved.Generation)
	}
	state, _ := pageStateMetaDocument(t, fx.srv, f.Token)["blockeditorState"].(map[string]any)
	if state["generation"] != saved.Generation || state["principal"] != "device" {
		t.Fatalf("discovery blockeditorState = %v, want generation %s and principal device", state, saved.Generation)
	}
	fx.serve(t, "quit.htmlclay", nil)
	if n := len(conv.made()); n != 1 {
		t.Fatalf("a second read caught up again: %d calls", n)
	}
}

func TestCatchUpSaveIsNotTakenForAnotherOutsideEdit(t *testing.T) {
	fx := newPageStateFixture(t)
	f, _ := savedPage(t, fx, "loop.htmlclay")
	conv := fx.converter(savedAfterCatchUp)
	editOnDisk(t, f.AbsPath, ">two<", ">three<")

	wt := fx.srv.watcher
	wt.quiet = 0
	e := &watchEntry{file: f, refs: 1}
	wt.check(e)
	wt.check(e)
	calls := conv.made()
	if len(calls) != 1 {
		t.Fatalf("the watcher made %d catch-ups of one outside edit", len(calls))
	}
	saved := onDisk(t, f.AbsPath)
	if saved != savedAfterCatchUp(calls[0]).HTML {
		t.Fatalf("the watcher did not save the caught-up file:\n%s", saved)
	}
	for i := 0; i < 4; i++ {
		wt.check(e)
	}
	if n := len(conv.made()); n != 1 || onDisk(t, f.AbsPath) != saved {
		t.Fatalf("the save after the catch-up was caught up again: %d calls", n)
	}

	fx.start(t)
	again := fx.converter(savedAfterCatchUp)
	fx.open(t, "loop.htmlclay")
	fx.serve(t, "loop.htmlclay", nil)
	if n := len(again.made()); n != 0 {
		t.Fatalf("a new process took the host's own save for an outside edit: %d calls", n)
	}
}

func TestCatchUpLeavesAVersionThatLandsDuringItsSave(t *testing.T) {
	fx := newPageStateFixture(t)
	f, _ := savedPage(t, fx, "twice.htmlclay")
	conv := fx.converter(savedAfterCatchUp)
	editOnDisk(t, f.AbsPath, ">two<", ">three<")
	newer := ""
	beforeAtomicReplace = func() {
		beforeAtomicReplace = nil
		newer = string(editOnDisk(t, f.AbsPath, ">three<", ">four<"))
	}
	t.Cleanup(func() { beforeAtomicReplace = nil })

	wt := fx.srv.watcher
	wt.quiet = 0
	e := &watchEntry{file: f, refs: 1}
	wt.check(e)
	wt.check(e)
	if got := onDisk(t, f.AbsPath); newer == "" || got != newer {
		t.Fatalf("a program wrote the page while an earlier version was saved, and its version is gone:\n%s", got)
	}
	wt.check(e)
	wt.check(e)
	calls := conv.made()
	if got, want := onDisk(t, f.AbsPath), savedAfterCatchUp(calls[len(calls)-1]).HTML; got != want || !strings.Contains(got, ">four<") {
		t.Fatalf("the newer version was not caught up after that:\n%s", got)
	}
}

func TestCatchUpThatWaitsKeepsTheHistory(t *testing.T) {
	fx := newPageStateFixture(t)
	f, saved := savedPage(t, fx, "wait.htmlclay")
	conv := fx.converter(func(catchUpCall) PageCatchUp { return PageCatchUp{Kind: "pending", Code: "cannot-land"} })
	outside := editOnDisk(t, f.AbsPath, ">two<", ">three<")

	w := fx.serve(t, "wait.htmlclay", nil)
	if strings.Contains(w.Body.String(), saved.Tag) {
		t.Fatalf("a page still waiting was served the state of other bytes")
	}
	if onDisk(t, f.AbsPath) != string(outside) {
		t.Fatalf("a page still waiting was written")
	}
	fx.serve(t, "wait.htmlclay", nil)
	if n := len(conv.made()); n != 1 {
		t.Fatalf("%d catch-ups for the same waiting bytes, want 1", n)
	}
	conv.set(savedAfterCatchUp)
	editOnDisk(t, f.AbsPath, ">three<", ">four<")
	fx.serve(t, "wait.htmlclay", nil)
	if record := fx.stateFor(t, f); record.Generation != saved.Generation {
		t.Fatalf("the page started a new history after waiting: %s, want %s", record.Generation, saved.Generation)
	}
	if n := len(conv.made()); n != 2 {
		t.Fatalf("%d catch-ups, want the waiting one and the one that landed", n)
	}
}

func TestCatchUpFreshDropsTheState(t *testing.T) {
	fx := newPageStateFixture(t)
	f, _ := savedPage(t, fx, "fresh.htmlclay")
	fx.converter(func(catchUpCall) PageCatchUp { return PageCatchUp{Kind: "fresh", Code: "empty-state"} })
	outside := editOnDisk(t, f.AbsPath, ">two<", ">three<")
	fx.serve(t, "fresh.htmlclay", nil)
	key := fx.key(t, f)
	if _, ok, err := fx.srv.versions.PageStateBase(key, f.AbsPath, "", outside); err != nil || ok {
		t.Fatalf("a fresh answer kept the stored state: ok=%v err=%v", ok, err)
	}
}

func TestCatchUpWriterKeepsItsEpochOnlyOnItsOwnRecord(t *testing.T) {
	fx := newPageStateFixture(t)
	f, _ := savedPage(t, fx, "writer.htmlclay")
	conv := fx.converter(savedAfterCatchUp)
	writerAfter := func(from, to string) string {
		editOnDisk(t, f.AbsPath, from, to)
		fx.serve(t, "writer.htmlclay", nil)
		calls := conv.made()
		return calls[len(calls)-1].writer
	}
	first := writerAfter(">two<", ">three<")
	if !strings.HasPrefix(first, "file:") {
		t.Fatalf("writer = %q", first)
	}
	if second := writerAfter(">three<", ">four<"); second != first {
		t.Fatalf("the writer changed on a record it wrote itself: %s then %s", first, second)
	}
	if w := fx.save(t, f, pageStateDocument(pageStateYJS("tab-save"), "five")); w.Code != 200 {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	if third := writerAfter(">five<", ">six<"); third == first {
		t.Fatalf("the writer kept its epoch on a record a tab wrote")
	}
}

func TestCatchUpOfAFileWithoutARevision(t *testing.T) {
	fx := newPageStateFixture(t)
	f, _ := savedPage(t, fx, "norev.htmlclay")
	conv := fx.converter(savedAfterCatchUp)
	editOnDisk(t, f.AbsPath, ` data-rev="1"`, "")
	fx.serve(t, "norev.htmlclay", nil)
	if n := len(conv.made()); n != 1 {
		t.Fatalf("a page whose article lost its data-rev was not caught up: %d calls", n)
	}
}

func TestCatchUpOfACheckoutTheHostAlreadySavedKeepsItsBytes(t *testing.T) {
	fx := newPageStateFixture(t)
	f, saved := savedPage(t, fx, "checkout.htmlclay")
	conv := fx.converter(func(call catchUpCall) PageCatchUp {
		return PageCatchUp{Kind: "edited", Tag: pageStateYJS("rolled-back"), HTML: call.html}
	})
	checkout := editOnDisk(t, f.AbsPath, ">two<", ">one<")
	before, err := os.Stat(f.AbsPath)
	if err != nil {
		t.Fatal(err)
	}
	fx.serve(t, "checkout.htmlclay", nil)
	after, err := os.Stat(f.AbsPath)
	if err != nil {
		t.Fatal(err)
	}
	if onDisk(t, f.AbsPath) != string(checkout) || !os.SameFile(before, after) {
		t.Fatalf("a checkout that needed no save was written over")
	}
	record := fx.stateFor(t, f)
	if len(conv.made()) != 1 || record.Tag != pageStateYJS("rolled-back") || record.Generation != saved.Generation {
		t.Fatalf("record = %+v, want the caught-up tag for the checkout's own bytes", record)
	}
}

func TestCatchUpOnReadTellsTheTabsAlreadyOpen(t *testing.T) {
	fx := newPageStateFixture(t)
	f, _ := savedPage(t, fx, "open.htmlclay")
	fx.converter(savedAfterCatchUp)
	live := newSubscriber(f.AbsPath, laneLive)
	fx.srv.hub.add(live)
	editOnDisk(t, f.AbsPath, ">two<", ">three<")
	fx.serve(t, "open.htmlclay", nil)
	raw := testutil.Receive(t, 2*time.Second, "the caught-up file", live.ch)
	if !strings.Contains(string(raw.frame), "three") {
		t.Fatalf("the open tab was not sent the caught-up file: %s", raw.frame)
	}
}

// An agent turn stamps its "after" through ReadDocument; that stamp must name the bytes
// the catch-up keeps, or Undo is refused once the file is rewritten.
func TestAgentReadOfAnOutsideEditIsCaughtUpFirst(t *testing.T) {
	fx := newPageStateFixture(t)
	f, _ := savedPage(t, fx, "agent.htmlclay")
	fx.converter(savedAfterCatchUp)
	editOnDisk(t, f.AbsPath, ">two<", ">three<")
	data, etag, err := fx.srv.ReadDocument(f.AbsPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := onDisk(t, f.AbsPath); got != string(data) || !strings.Contains(got, `data-rev="saved"`) {
		t.Fatalf("the agent read bytes the catch-up did not keep")
	}
	if etag != specwire.Etag(data) {
		t.Fatalf("the stamp does not name the bytes read")
	}
}

// Keeping a version strips live host attributes and inline page tags on storage,
// and restoring even a legacy tagged version strips any inline page tag, catches
// the restored HTML up onto the page's one history, and sends the tagless
// caught-up file on the live lane, so an already-open Block editor tab fetches
// the host's caught-up state via takeHostState instead of treating an inline tag
// as unchanged.
func TestRestoreTellsTheTabsAlreadyOpenOnTheLiveLane(t *testing.T) {
	fx := newPageStateFixture(t)
	fx.write(t, "restore-live.htmlclay", "<!DOCTYPE html>\n<html>\n<head><script src=\"https://clayjs.com/v1/clay.js\"></script></head>\n<body>\n  <article data-blockeditor data-rev=\"1\"><p>one</p></article>\n</body>\n</html>")
	f := fx.open(t, "restore-live.htmlclay")
	served := fx.serve(t, "restore-live.htmlclay", nil).Body.String()
	if w := fx.save(t, f, strings.Replace(strings.Replace(served, "<article", pageStateYJS("state-1")+"\n  <article", 1), "<p>one</p>", "<p>two</p>", 1)); w.Code != 200 {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	fx.converter(savedAfterCatchUp)

	stamped := strings.Replace(strings.Replace(served, "<article", pageStateYJS("kept-inline")+"\n  <article", 1), "<p>one</p>", "<p>kept-words</p>", 1)
	if !strings.Contains(stamped, "savetoken") || !strings.Contains(stamped, "documentid") {
		t.Fatalf("served document did not carry host stamps:\n%s", stamped)
	}
	keepW := keepThroughMux(t, fx.srv, f, map[string]string{
		"html":  stamped,
		"label": "Replaced typing from 21:03",
		"key":   "k1",
	}, true)
	if keepW.Code != 200 {
		t.Fatalf("keep = %d %s", keepW.Code, keepW.Body.String())
	}
	kept := decode(t, keepW)["version"].(string)
	storedBytes, err := fx.srv.versions.Read(historyKey(f), f.AbsPath, kept)
	if err != nil {
		t.Fatalf("read kept version: %v", err)
	}
	stored := string(storedBytes)
	if strings.Contains(stored, `merge="blockeditor"`) || strings.Contains(stored, "savetoken") || strings.Contains(stored, "htmlclaytoken") || strings.Contains(stored, "documentid") {
		t.Fatalf("keep stored unstripped host state on disk:\n%s", stored)
	}

	legacy, err := fx.srv.versions.KeepLabeled(historyKey(f), f.AbsPath, []byte(pageStateDocument(pageStateYJS("legacy-inline"), "restored-words")), "Legacy backup", "k-legacy")
	if err != nil {
		t.Fatalf("seed legacy version: %v", err)
	}

	live := newSubscriber(f.AbsPath, laneLive)
	fx.srv.hub.add(live)
	t.Cleanup(func() { fx.srv.hub.remove(live) })

	req := httptest.NewRequest("POST", "/_/restore/"+f.Token+"/"+legacy, nil)
	req.Host = fmt.Sprintf("127.0.0.1:%d", fx.srv.port)
	req.SetPathValue("token", f.Token)
	req.SetPathValue("name", legacy)
	w := httptest.NewRecorder()
	fx.srv.handleRestoreVersion(w, req)
	if w.Code != 200 {
		t.Fatalf("restore = %d %s", w.Code, w.Body.String())
	}

	if strings.Contains(onDisk(t, f.AbsPath), `merge="blockeditor"`) {
		t.Fatalf("restore wrote an inline page tag onto disk:\n%s", onDisk(t, f.AbsPath))
	}
	raw := testutil.Receive(t, 2*time.Second, "the restored file on the live lane", live.ch)
	frame := string(raw.frame)
	if !strings.Contains(frame, "restored-words") || !strings.Contains(frame, `"etag"`) || strings.Contains(frame, `merge=\"blockeditor\"`) || strings.Contains(frame, `merge="blockeditor"`) {
		t.Fatalf("the open edit tab was not sent a clean tagless restored file on the live lane: %s", frame)
	}
}
