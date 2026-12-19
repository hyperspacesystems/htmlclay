package server

import (
	"context"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/session"
	"github.com/panphora/htmlclay/internal/versions"
)

type fakeFolder struct {
	mu     sync.Mutex
	tags   []string
	answer PageFold
}

func (fd *fakeFolder) fold(_ context.Context, tag string) (PageFold, error) {
	fd.mu.Lock()
	defer fd.mu.Unlock()
	fd.tags = append(fd.tags, tag)
	return fd.answer, nil
}

func (fd *fakeFolder) calls() int {
	fd.mu.Lock()
	defer fd.mu.Unlock()
	return len(fd.tags)
}

func (fx *pageStateFixture) folder(answer PageFold) *fakeFolder {
	fd := &fakeFolder{answer: answer}
	fx.srv.ls.SetPageFolder(fd.fold)
	return fd
}

var foldedTag = pageStateYJS("folded")

// grownPage is a page a tab saved with a stored history past the fold floor, its
// last save long enough ago that nothing is still on its way.
func grownPage(t *testing.T, fx *pageStateFixture, name string) (*session.File, versions.PageStateRecord) {
	t.Helper()
	fx.write(t, name, pageStateDocument("", "one"))
	f := fx.open(t, name)
	fx.serve(t, name, nil)
	if w := fx.save(t, f, pageStateDocument(pageStateYJS(strings.Repeat("A", foldFloor)), "two")); w.Code != 200 {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	settled := time.Now().Add(-2 * foldQuiet)
	if err := os.Chtimes(f.AbsPath, settled, settled); err != nil {
		t.Fatal(err)
	}
	return f, fx.stateFor(t, f)
}

func TestFoldReplacesALongHistoryWhenNoTabHasThePageOpen(t *testing.T) {
	fx := newPageStateFixture(t)
	f, saved := grownPage(t, fx, "long.htmlclay")
	fd := fx.folder(PageFold{Kind: "folded", Tag: foldedTag})
	before := onDisk(t, f.AbsPath)

	w := fx.serve(t, "long.htmlclay", nil)
	if fd.calls() != 1 || fd.tags[0] != saved.Tag {
		t.Fatalf("fold calls = %d, want one for the stored tag", fd.calls())
	}
	record := fx.stateFor(t, f)
	if record.Tag != foldedTag || record.Generation == saved.Generation || record.FileHash != saved.FileHash {
		t.Fatalf("record = %+v, want the folded tag in a new generation for the same file", record)
	}
	if onDisk(t, f.AbsPath) != before {
		t.Fatalf("a fold wrote the file")
	}
	if !strings.Contains(w.Body.String(), foldedTag) || strings.Contains(w.Body.String(), saved.Tag) {
		t.Fatalf("the read that folded did not serve the folded state")
	}
	fx.serve(t, "long.htmlclay", nil)
	if fd.calls() != 1 {
		t.Fatalf("a folded page was folded again: %d calls", fd.calls())
	}
}

func TestFoldWaitsWhileATabHasThePageOpen(t *testing.T) {
	fx := newPageStateFixture(t)
	f, saved := grownPage(t, fx, "open.htmlclay")
	fd := fx.folder(PageFold{Kind: "folded", Tag: foldedTag})
	fx.srv.watcher.watch(f)
	fx.serve(t, "open.htmlclay", nil)
	if fd.calls() != 0 || fx.stateFor(t, f).Tag != saved.Tag {
		t.Fatalf("a page a tab has open was folded: %d calls", fd.calls())
	}
	fx.srv.watcher.unwatch(f)
	fx.serve(t, "open.htmlclay", nil)
	if fd.calls() != 1 || fx.stateFor(t, f).Tag != foldedTag {
		t.Fatalf("the page was not folded once its last tab left: %d calls", fd.calls())
	}
}

func TestFoldWaitsForTheLastSaveToSettle(t *testing.T) {
	fx := newPageStateFixture(t)
	f, saved := grownPage(t, fx, "fresh-save.htmlclay")
	fd := fx.folder(PageFold{Kind: "folded", Tag: foldedTag})
	now := time.Now()
	if err := os.Chtimes(f.AbsPath, now, now); err != nil {
		t.Fatal(err)
	}
	fx.serve(t, "fresh-save.htmlclay", nil)
	if fd.calls() != 0 || fx.stateFor(t, f).Tag != saved.Tag {
		t.Fatalf("a page saved a moment ago was folded: %d calls", fd.calls())
	}
}

func TestFoldThatKeepsTheHistoryIsNotAskedAgain(t *testing.T) {
	fx := newPageStateFixture(t)
	f, saved := grownPage(t, fx, "kept.htmlclay")
	fd := fx.folder(PageFold{Kind: "unchanged", Code: "kept"})
	fx.serve(t, "kept.htmlclay", nil)
	fx.serve(t, "kept.htmlclay", nil)
	if fd.calls() != 1 || fx.stateFor(t, f).Tag != saved.Tag {
		t.Fatalf("fold calls = %d for one stored state the folder kept, want 1", fd.calls())
	}
}

func foldedPageTag(folds int, seed string) string {
	return `<script type="application/json" merge="blockeditor" clay="live">{"v":1,"y":{"seed":"` + seed + `"},"g":` + strconv.Itoa(folds) + `}</script>`
}

func TestASaveFromBeforeAFoldIsRefusedAndTheFoldStays(t *testing.T) {
	fx := newPageStateFixture(t)
	f, _ := grownPage(t, fx, "slept.htmlclay")
	fx.folder(PageFold{Kind: "folded", Tag: foldedPageTag(1, "folded")})
	fx.serve(t, "slept.htmlclay", nil)
	folded := fx.stateFor(t, f)
	before := onDisk(t, f.AbsPath)

	w := fx.save(t, f, pageStateDocument(pageStateYJS(strings.Repeat("A", foldFloor)+"B"), "typed in a tab that slept"))
	if w.Code != 412 || !strings.Contains(w.Body.String(), `"conflict"`) {
		t.Fatalf("save from before the fold = %d %s, want a 412 conflict", w.Code, w.Body.String())
	}
	if record := fx.stateFor(t, f); record.Tag != folded.Tag || record.Generation != folded.Generation {
		t.Fatalf("a save from before the fold replaced the folded state: %+v", record)
	}
	if onDisk(t, f.AbsPath) != before {
		t.Fatalf("a refused save wrote the file")
	}

	if w := fx.save(t, f, pageStateDocument(foldedPageTag(1, "typed after"), "typed after the fold")); w.Code != 200 {
		t.Fatalf("save from a tab opened after the fold = %d %s", w.Code, w.Body.String())
	}
}

func TestTagFolds(t *testing.T) {
	for _, tc := range []struct {
		tag  string
		want int
	}{
		{pageStateYJS("x"), 0},
		{foldedPageTag(3, "x"), 3},
		{foldedPageTag(-1, "x"), 0},
		{"not a tag", 0},
	} {
		if got := tagFolds(tc.tag); got != tc.want {
			t.Errorf("tagFolds(%q) = %d, want %d", tc.tag, got, tc.want)
		}
	}
}
