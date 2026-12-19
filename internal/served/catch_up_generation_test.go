package served

import (
	"os"
	"path/filepath"
	"testing"
)

const catchUpGeneration = "0123456789abcdef0123456789abcdef"

func catchUpLogical(rev, seed string) string {
	return "<!doctype html>\n<html><body>\n" +
		`<script type="application/json" merge="blockeditor" clay="live">{"v":1,"y":{"` + seed + `":"AAA="}}</script>` + "\n" +
		`<article data-blockeditor data-rev="` + rev + `"><p>` + seed + "</p></article>\n</body></html>\n"
}

// rolledBackPage is a page saved three times in one history, with a checkout of
// its first save on disk: a revision no slot of the sidecar still holds.
func rolledBackPage(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, rev := range []string{"r1", "r2", "r3"} {
		if err := writePageStateIn(dir, "page.html", &PageRecord{V: 1, Rev: rev, Tag: "<tag " + rev + ">"}, false, catchUpGeneration); err != nil {
			t.Fatal(err)
		}
	}
	checkout, state := splitPage(catchUpLogical("r1", "one"))
	if state == nil {
		t.Fatal("the fixture is not a page with a state")
	}
	if err := os.WriteFile(filepath.Join(dir, "page.html"), []byte(checkout), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// Caught up, the checkout joins the page's history: the external rebase lane
// stores its record in the generation the answer names, and the file it writes
// is the checkout's own bytes.
func TestCatchUpRebaseKeepsTheGeneration(t *testing.T) {
	dir := rolledBackPage(t)
	stored, err := storePageStateIn(dir, "page.html", catchUpLogical("r1", "one"), false, catchUpGeneration)
	if err != nil {
		t.Fatal(err)
	}
	if checkout, _ := splitPage(catchUpLogical("r1", "one")); stored != checkout {
		t.Fatalf("the lane would write other bytes than the checkout:\n%s", stored)
	}
	record, err := readPageRecord(dir, "page.html", "r1")
	if err != nil || record == nil || record.Generation != catchUpGeneration {
		t.Fatalf("record = %+v, %v; want generation %s", record, err, catchUpGeneration)
	}

	without := rolledBackPage(t)
	if _, err := storePageState(without, "page.html", catchUpLogical("r1", "one"), false); err != nil {
		t.Fatal(err)
	}
	if record, _ := readPageRecord(without, "page.html", "r1"); record == nil || record.Generation == catchUpGeneration {
		t.Fatalf("the fixture does not need the generation: %+v", record)
	}
}
