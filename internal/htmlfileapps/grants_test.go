package htmlfileapps

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/codeset"
	"github.com/panphora/htmlclay/internal/tier"
)

const (
	testApp  = "0123456789abcdef"
	codeA    = "aaaa"
	codeB    = "bbbb"
	rootID   = "11112222333344445555666677778888"
	otherApp = "fedcba9876543210"
)

func TestDecide(t *testing.T) {
	mine := tier.Verdict{Tier: tier.Mine}
	eco := tier.Verdict{Tier: tier.Ecosystem}
	unknown := tier.Verdict{Tier: tier.Unknown}
	team := tier.Verdict{Tier: tier.Team}
	loaded := codeset.Set{Hash: codeA}
	unpinned := codeset.Set{Hash: codeA, Unpinned: []string{"https://cdn.example.com/x.js"}}
	all := []string{"full-access", "files", "clipboard", "notifications", "shortcuts"}
	allow := func(power, scope, code string) Grant {
		return Grant{AppID: testApp, Power: power, Scope: scope, Answer: AnswerAllow, Code: code}
	}
	never := func(power, scope string) Grant {
		return Grant{AppID: testApp, Power: power, Scope: scope, Answer: AnswerNever}
	}
	follow := Grant{AppID: testApp, Power: "full-access", Answer: AnswerAllow, Follow: FollowMine, Code: codeB}

	cases := []struct {
		name string
		in   Input
		want Decision
	}{
		{"1 not declared", Input{Verdict: mine, Loaded: loaded, Declared: []string{"files"}, Key: "clipboard"},
			Decision{Kind: Refused, Code: "not_declared", DropRow: -1}},
		{"1 clipboard-read needs clipboard declared", Input{Verdict: mine, Loaded: loaded, Declared: []string{"files"}, Key: KeyClipboardRead},
			Decision{Kind: Refused, Code: "not_declared", DropRow: -1}},
		{"1 app and ai need no declaration", Input{Verdict: unknown, Loaded: loaded, Key: "ai"},
			Decision{Kind: Granted, DropRow: -1}},
		{"2 never beats an allow row for the same code", Input{Verdict: unknown, Loaded: loaded, Declared: all, Key: "shortcuts", Scope: "cmd+j",
			Rows: []Grant{allow("shortcuts", "cmd+j", codeA), never("shortcuts", "")}},
			Decision{Kind: Never, Code: "never", DropRow: -1}},
		{"2 the ai switch off", Input{Verdict: mine, Loaded: loaded, Key: "ai", Rows: []Grant{never("ai", "")}},
			Decision{Kind: Never, Code: "never", DropRow: -1}},
		{"2 files never covers picks too", Input{Verdict: mine, Loaded: loaded, Declared: all, Key: "files",
			Rows: []Grant{never("files", "")}},
			Decision{Kind: Never, Code: "never", DropRow: -1}},
		{"2 never keeping leaves picks working", Input{Verdict: mine, Loaded: loaded, Declared: all, Key: "files",
			Rows: []Grant{never(KeyFilesKeep, "")}},
			Decision{Kind: Granted, DropRow: -1}},
		{"2 never keeping stops the keep question", Input{Verdict: mine, Loaded: loaded, Declared: all, Key: KeyFilesKeep, Scope: rootID,
			Rows: []Grant{never(KeyFilesKeep, "")}},
			Decision{Kind: Never, Code: "never", DropRow: -1}},
		{"2 a scoped never row does not cover another scope", Input{Verdict: unknown, Loaded: loaded, Declared: all, Key: "shortcuts", Scope: "cmd+k",
			Rows: []Grant{never("shortcuts", "cmd+j")}},
			Decision{Kind: Ask, DropRow: -1}},
		{"2 another app's never row is not this app's", Input{Verdict: unknown, Loaded: loaded, Declared: all, Key: "shortcuts",
			Rows: nil},
			Decision{Kind: Ask, DropRow: -1}},
		{"4 full access with an unpinned script", Input{Verdict: mine, Loaded: unpinned, Declared: all, Key: "full-access",
			Rows: []Grant{allow("full-access", "", codeA)}},
			Decision{Kind: Refused, Code: "unpinned_script", URL: "https://cdn.example.com/x.js", DropRow: -1}},
		{"5 notifications silent on mine", Input{Verdict: mine, Loaded: loaded, Declared: all, Key: "notifications"},
			Decision{Kind: Granted, DropRow: -1}},
		{"5 clipboard write silent on ecosystem", Input{Verdict: eco, Loaded: loaded, Declared: all, Key: "clipboard"},
			Decision{Kind: Granted, DropRow: -1}},
		{"5 clipboard read asks even on mine", Input{Verdict: mine, Loaded: loaded, Declared: all, Key: KeyClipboardRead},
			Decision{Kind: Ask, DropRow: -1}},
		{"5 a write grant never covers reads", Input{Verdict: unknown, Loaded: loaded, Declared: all, Key: KeyClipboardRead,
			Rows: []Grant{allow("clipboard", "", codeA)}},
			Decision{Kind: Ask, DropRow: -1}},
		{"5 notifications ask on team", Input{Verdict: team, Loaded: loaded, Declared: all, Key: "notifications"},
			Decision{Kind: Ask, DropRow: -1}},
		{"5b a pick needs no question", Input{Verdict: unknown, Loaded: loaded, Declared: all, Key: "files"},
			Decision{Kind: Granted, DropRow: -1}},
		{"6 a follow row on a file no longer mine is dropped and asks typed", Input{Verdict: unknown, Loaded: loaded, Declared: all, Key: "full-access",
			Rows: []Grant{follow}},
			Decision{Kind: AskTyped, DropRow: 0}},
		{"6 runs before 7: an exact row still grants, the follow row still goes", Input{Verdict: eco, Loaded: loaded, Declared: all, Key: "full-access",
			Rows: []Grant{follow, allow("full-access", "", codeA)}},
			Decision{Kind: Granted, DropRow: 0}},
		{"7 a kept folder for this code", Input{Verdict: unknown, Loaded: loaded, Declared: all, Key: "files", Scope: rootID,
			Rows: []Grant{allow("files", rootID, codeA)}},
			Decision{Kind: Granted, DropRow: -1}},
		{"7 a kept folder for older code asks", Input{Verdict: mine, Loaded: loaded, Declared: all, Key: "files", Scope: rootID,
			Rows: []Grant{allow("files", rootID, codeB)}},
			Decision{Kind: Ask, DropRow: -1}},
		{"7 another folder's row does not cover this one", Input{Verdict: mine, Loaded: loaded, Declared: all, Key: "files", Scope: rootID,
			Rows: []Grant{allow("files", "99990000999900009999000099990000", codeA)}},
			Decision{Kind: Ask, DropRow: -1}},
		{"7 a follow row while mine covers new code", Input{Verdict: mine, Loaded: loaded, Declared: all, Key: "full-access",
			Rows: []Grant{follow}},
			Decision{Kind: Granted, DropRow: -1}},
		{"8 full access on mine asks with the checkbox", Input{Verdict: mine, Loaded: loaded, Declared: all, Key: "full-access"},
			Decision{Kind: Ask, Checkbox: true, DropRow: -1}},
		{"8 full access on ecosystem asks without it", Input{Verdict: eco, Loaded: loaded, Declared: all, Key: "full-access"},
			Decision{Kind: Ask, DropRow: -1}},
		{"8 full access on team asks typed", Input{Verdict: team, Loaded: loaded, Declared: all, Key: "full-access",
			Rows: []Grant{allow("full-access", "", codeB)}},
			Decision{Kind: AskTyped, DropRow: -1}},
		{"no loaded code refuses every gated call", Input{Verdict: mine, Declared: all, Key: "files"},
			Decision{Kind: Refused, Code: "code_changed", DropRow: -1}},
		{"no loaded code still answers ai", Input{Verdict: mine, Key: "ai"},
			Decision{Kind: Granted, DropRow: -1}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Decide(c.in)
			if got != c.want {
				t.Fatalf("Decide = %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestGrantKeySplitsClipboardReads(t *testing.T) {
	if GrantKey("clipboard", "readText") != KeyClipboardRead || GrantKey("clipboard", "writeText") != "clipboard" || GrantKey("files", "readText") != "files" {
		t.Fatal("GrantKey keyed a call under the wrong power")
	}
}

func TestGrantsPersistWithPrivateMode(t *testing.T) {
	dir := t.TempDir()
	g, err := OpenGrants(dir)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)
	root := &Root{ID: rootID, Kind: "directory", Path: "/tmp/notes", Writable: true}
	if err := g.Put(Grant{AppID: testApp, Power: "files", Scope: rootID, Answer: AnswerAllow, Code: codeA, Tier: "unknown", Root: root, At: at}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(Dir(dir), "grants.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("grants.json mode = %v, %v; want 0600", info, err)
	}
	again, err := OpenGrants(dir)
	if err != nil {
		t.Fatal(err)
	}
	rows := again.Rows(testApp)
	if len(rows) != 1 || rows[0].Root == nil || rows[0].Root.Path != "/tmp/notes" || rows[0].Code != codeA {
		t.Fatalf("rows after reopening = %+v", rows)
	}
	if len(again.Rows(otherApp)) != 0 {
		t.Fatal("another app sees this app's rows")
	}
}

func TestNeverReplacesEveryAllowRowOfItsPower(t *testing.T) {
	g, _ := OpenGrants(t.TempDir())
	at := time.Now()
	g.Put(Grant{AppID: testApp, Power: "files", Scope: rootID, Answer: AnswerAllow, Code: codeA, At: at})
	g.Put(Grant{AppID: testApp, Power: "files", Scope: "99990000999900009999000099990000", Answer: AnswerAllow, Code: codeB, At: at})
	g.Put(Grant{AppID: testApp, Power: "ai", Answer: AnswerNever, At: at})
	g.Put(Grant{AppID: otherApp, Power: "files", Scope: rootID, Answer: AnswerAllow, Code: codeA, At: at})
	if err := g.Put(Grant{AppID: testApp, Power: "files", Answer: AnswerNever, Code: codeA, Root: &Root{ID: rootID}, At: at}); err != nil {
		t.Fatal(err)
	}
	rows := g.Rows(testApp)
	if len(rows) != 2 {
		t.Fatalf("rows = %+v, want the ai never row and one files never row", rows)
	}
	for _, r := range rows {
		if r.Answer != AnswerNever || r.Code != "" || r.Root != nil {
			t.Fatalf("row %+v survived a never answer, or a never row kept a code or root", r)
		}
	}
	if len(g.Rows(otherApp)) != 1 {
		t.Fatal("a never answer removed another app's row")
	}
}

func TestApproveExcept(t *testing.T) {
	g, _ := OpenGrants(t.TempDir())
	base := time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)
	g.Put(Grant{AppID: testApp, Power: "files", Scope: rootID, Answer: AnswerAllow, Code: codeA, At: base})
	g.Put(Grant{AppID: testApp, Power: "full-access", Answer: AnswerAllow, Code: codeA, At: base})
	powers, err := g.Approve(testApp, codeA, codeB, "mine", base.Add(time.Hour), "full-access")
	if err != nil || !slices.Equal(powers, []string{"files"}) {
		t.Fatalf("Approve = %v, %v", powers, err)
	}
	if held := HeldFor(g.Rows(testApp), codeB); !slices.Equal(held, []string{"files"}) {
		t.Fatalf("HeldFor(%s) = %v, want files only", codeB, held)
	}
}

func TestApproveCopiesRowsToTheNewCodeAndKeepsThreeVersions(t *testing.T) {
	g, _ := OpenGrants(t.TempDir())
	base := time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)
	for i, code := range []string{"c1", "c2", "c3"} {
		g.Put(Grant{AppID: testApp, Power: "files", Scope: rootID, Answer: AnswerAllow, Code: code, At: base.Add(time.Duration(i) * time.Hour)})
	}
	g.Put(Grant{AppID: testApp, Power: "files", Scope: rootID, Answer: AnswerAllow, Code: "c3", At: base.Add(3 * time.Hour)})
	if prior := PriorCode(g.Rows(testApp), "c4"); prior != "c3" {
		t.Fatalf("PriorCode = %q, want c3", prior)
	}
	powers, err := g.Approve(testApp, "c3", "c4", "unknown", base.Add(4*time.Hour))
	if err != nil || !slices.Equal(powers, []string{"files"}) {
		t.Fatalf("Approve = %v, %v", powers, err)
	}
	held := HeldFor(g.Rows(testApp), "c4")
	if !slices.Equal(held, []string{"files"}) {
		t.Fatalf("HeldFor(c4) = %v", held)
	}
	for i, code := range []string{"c5", "c6", "c7"} {
		g.Put(Grant{AppID: testApp, Power: "files", Scope: rootID, Answer: AnswerAllow, Code: code, At: base.Add(time.Duration(5+i) * time.Hour)})
	}
	var codes []string
	for _, r := range g.Rows(testApp) {
		if r.Answer == AnswerAllow {
			codes = append(codes, r.Code)
		}
	}
	slices.Sort(codes)
	if !slices.Equal(codes, []string{"c5", "c6", "c7"}) {
		t.Fatalf("allow rows kept for %v, want the newest three code versions", codes)
	}
}

func TestOpenGrantsRefusesAnotherVersion(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(Dir(dir), 0o700)
	os.WriteFile(filepath.Join(Dir(dir), "grants.json"), []byte(`{"version":2,"grants":[]}`), 0o600)
	if _, err := OpenGrants(dir); err == nil {
		t.Fatal("a grants file from a newer HTML Clay was read as version 1")
	}
}
