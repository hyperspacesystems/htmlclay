//go:build darwin || linux

package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// keptApartApps names the apps installed from somewhere else in a served folder, by their path
// inside it, and nothing else: not an app from you, and nothing for another folder. Fails if it
// lists an app from you, which would cut that app off from its folder's notices, or misses an app
// from elsewhere, which would let it hear the name of every file in the folder.
func TestKeptApartAppsNamesAppsFromElsewhere(t *testing.T) {
	a, rootID, _ := keptApartFolder(t)

	if got := a.keptApartApps(rootID); !reflect.DeepEqual(got, []string{"tools/calc.htmlclay"}) {
		t.Fatalf("keptApartApps = %v, want only tools/calc.htmlclay", got)
	}
	if got := a.keptApartApps("another-folder"); len(got) != 0 {
		t.Fatalf("keptApartApps for another folder = %v, want none", got)
	}
}

// An app from somewhere else keeps its open tab, and the tab its stream, when its file is renamed
// or the app is uninstalled. Fails if a path the app left stops being kept apart, which would let
// that tab hear the name of every file in the folder.
func TestKeptApartAppsKeepsPathsAnAppLeft(t *testing.T) {
	a, rootID, theirs := keptApartFolder(t)
	rec, _ := a.htmlFileApps.store.ForDocument(theirs)
	renamed := filepath.Join(filepath.Dir(theirs), "calculator.htmlclay")
	if err := os.Rename(theirs, renamed); err != nil {
		t.Fatal(err)
	}
	rec = a.followDocument(rec, renamed)
	if got := a.keptApartApps(rootID); !reflect.DeepEqual(got, []string{"tools/calc.htmlclay", "tools/calculator.htmlclay"}) {
		t.Fatalf("after the rename keptApartApps = %v, want the old and the new path", got)
	}

	a.forgetHTMLFileApp(rec)
	if got := a.keptApartApps(rootID); !reflect.DeepEqual(got, []string{"tools/calc.htmlclay", "tools/calculator.htmlclay"}) {
		t.Fatalf("after the uninstall keptApartApps = %v, want both paths still kept apart", got)
	}
}

// keptApartFolder serves a folder holding an app from you (board.htmlclay) and an app installed
// from somewhere else (tools/calc.htmlclay), and returns the folder's id and calc's path.
func keptApartFolder(t *testing.T) (*app, string, string) {
	t.Helper()
	a, _, _ := htmlFileAppsTestApp(t)
	t.Cleanup(a.closeHTMLFileApps)

	servedDir := filepath.Join(a.rt.home, "studio")
	if err := os.MkdirAll(filepath.Join(servedDir, "tools"), 0o755); err != nil {
		t.Fatal(err)
	}
	a.startServed()
	t.Cleanup(func() { a.served.Close() })
	entry, refusal, err := a.serveFolderNamed(servedDir, "studio")
	if err != nil || refusal != nil {
		t.Fatalf("serveFolderNamed: err=%v refusal=%+v", err, refusal)
	}

	mine := filepath.Join(servedDir, "board.htmlclay")
	theirs := filepath.Join(servedDir, "tools", "calc.htmlclay")
	writeTestFile(t, mine, `<!DOCTYPE html><html><head><title>Board</title></head><body>board</body></html>`)
	writeTestFile(t, theirs, `<!DOCTYPE html><html><head><title>Calc</title></head><body>calc</body></html>`)
	downloadedHere(t, a, theirs)
	for _, doc := range []string{mine, theirs} {
		go answerInstall(t, a, installAnswerInstall)
		if err := a.installHTMLFileApp(doc); err != nil {
			t.Fatalf("install %s: %v", doc, err)
		}
	}
	if rec, _ := a.htmlFileApps.store.ForDocument(theirs); rec.Owner != htmlfileapps.OwnerElsewhere {
		t.Fatalf("calc installed as owner %q, want elsewhere", rec.Owner)
	}
	return a, entry.ID, theirs
}
