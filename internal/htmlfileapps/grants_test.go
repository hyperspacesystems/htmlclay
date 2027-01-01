package htmlfileapps

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/codeset"
	"github.com/panphora/htmlclay/internal/jsonkeep"
	"github.com/panphora/htmlclay/internal/tier"
)

const (
	testApp  = "0123456789abcdef"
	codeA    = "aaaa"
	codeB    = "bbbb"
	rootID   = "11112222333344445555666677778888"
	otherApp = "fedcba9876543210"
)

// TestDecideV2 guards every row of the nine-row permission decision table
// (design.md 2.4.1). Bugs that make it fail: skipping declaration checks for
// non-free powers (row 1), letting an allow row override a never row (row 2),
// refusing app (row 3), allowing full-access with an unpinned script (row 4),
// skipping AskCodeChange when Pending is set on a checked app or the window
// runs code an app from elsewhere never accepted, asking about a Pending your
// app outside a shared folder still carries from before it was yours, or
// blocking smaller powers on Pending (row 5), granting an unkept root id on files (row 6), asking before
// clipboard-read or shortcuts on your app (row 7), granting full-access with
// AskOnce on a claimed app before its first typed allow (row 8), or leaving
// Ask AI free or full-access untyped on an app from elsewhere (row 9).
// With the danger switch on, an app from elsewhere follows row 7 like yours
// while rows 1, 2 and 4 and row 5's shared folder still apply; bug that fails
// it: Danger skipping a row it must keep, or full access granted with no click.
func TestDecideV2(t *testing.T) {
	all := []string{"full-access", "files", "clipboard", "notifications", "shortcuts", "menu-bar", "always-on-top"}
	yours := Record{ID: testApp, Owner: OwnerYours, Code: CodeState{Accepted: []string{codeA}}}
	claimed := Record{ID: testApp, Owner: OwnerYours, Claimed: true, Code: CodeState{Accepted: []string{codeA}}}
	elsewhere := Record{ID: testApp, Owner: OwnerElsewhere, Code: CodeState{Accepted: []string{codeA}}}
	pending := Record{ID: testApp, Owner: OwnerElsewhere, Code: CodeState{Accepted: []string{codeA}, Pending: codeB}}
	yoursPending := Record{ID: testApp, Owner: OwnerYours, Code: CodeState{Accepted: []string{codeA}, Pending: codeB}}

	allow := func(power, scope string, typed bool) Grant {
		return Grant{AppID: testApp, Power: power, Scope: scope, Answer: AnswerAllow, Typed: typed}
	}
	never := func(power, scope string) Grant {
		return Grant{AppID: testApp, Power: power, Scope: scope, Answer: AnswerNever}
	}

	search := []string{"/usr/bin/rg", "todo"}
	command := func(answer string, typed bool) Grant {
		return Grant{AppID: testApp, Power: PowerCommand, Scope: CommandScope(search, "/n"), Command: search, Dir: "/n", Answer: answer, Typed: typed}
	}
	runs := func(rec Record, rows ...Grant) Input {
		return Input{Rec: rec, Declared: all, Power: "full-access", Command: search, Dir: "/n", Rows: rows}
	}
	filesOnly := runs(yours, command(AnswerAllow, true))
	filesOnly.Command, filesOnly.Dir = nil, ""
	withEnv := func(in Input) Input { in.AnyOnly = true; return in }

	cases := []struct {
		name string
		in   Input
		want Verdict
	}{
		// One exact command line: its answer covers that run alone, is typed where
		// full access must be, and waits on changed code as full access does.
		{"one command allowed on yours", runs(yours, command(AnswerAllow, false)), Verdict{Kind: Granted, Command: CommandScope(search, "/n")}},
		{"one command never covers a call that runs no one command", filesOnly, Verdict{Kind: AskOnce}},
		{"one command untyped is not enough on a claimed app", runs(claimed, command(AnswerAllow, false)), Verdict{Kind: AskTyped}},
		{"one command typed on a claimed app", runs(claimed, command(AnswerAllow, true)), Verdict{Kind: Granted, Command: CommandScope(search, "/n")}},
		{"one command untyped is not enough on an app from elsewhere", runs(elsewhere, command(AnswerAllow, false)), Verdict{Kind: AskTyped}},
		{"one command typed on an app from elsewhere", runs(elsewhere, command(AnswerAllow, true)), Verdict{Kind: Granted, Command: CommandScope(search, "/n")}},
		{"one command waits while an app from elsewhere has new code", runs(pending, command(AnswerAllow, true)), Verdict{Kind: AskCodeChange}},
		{"full access speaks before one command", runs(yours, command(AnswerAllow, false), allow("full-access", "", false)), Verdict{Kind: Granted}},
		{"never for one command beats full access", runs(yours, allow("full-access", "", false), command(AnswerNever, false)), Verdict{Kind: Refused, Code: "never"}},
		{"never for one command holds when the run sets its environment", withEnv(runs(yours, allow("full-access", "", false), command(AnswerNever, false))), Verdict{Kind: Refused, Code: "never"}},
		{"one command never allows a run that sets its environment", withEnv(runs(yours, command(AnswerAllow, false))), Verdict{Kind: AskOnce}},
		{"never for full access beats one command", runs(yours, never("full-access", ""), command(AnswerAllow, false)), Verdict{Kind: Refused, Code: "never"}},

		// Row 1: not declared (app and ai need no declaration; clipboard-read checks clipboard).
		{"row 1 not declared", Input{Rec: yours, Declared: []string{"files"}, Power: "clipboard"},
			Verdict{Kind: Refused, Code: "not_declared"}},
		{"row 1 clipboard-read needs clipboard declared", Input{Rec: yours, Declared: []string{"files"}, Power: KeyClipboardRead},
			Verdict{Kind: Refused, Code: "not_declared"}},
		{"row 1 ai needs no declaration", Input{Rec: yours, Power: "ai"},
			Verdict{Kind: Granted}},
		{"row 1 danger switch still needs the declaration", Input{Rec: elsewhere, Declared: []string{"files"}, Power: "clipboard", Danger: true},
			Verdict{Kind: Refused, Code: "not_declared"}},

		// Row 2: never row beats allow.
		{"row 2 never beats allow", Input{Rec: yours, Declared: all, Power: "shortcuts", Scope: "⇧⌘J",
			Rows: []Grant{allow("shortcuts", "⇧⌘J", false), never("shortcuts", "")}},
			Verdict{Kind: Refused, Code: "never"}},
		{"row 2 ai never refuses even without declaration", Input{Rec: yours, Power: "ai",
			Rows: []Grant{never("ai", "")}},
			Verdict{Kind: Refused, Code: "never"}},
		{"row 2 the hourly question's never leaves Ask AI on", Input{Rec: elsewhere, Power: "ai",
			Rows: []Grant{allow("ai", "", false), never("ai", ScopeAIHourly)}},
			Verdict{Kind: Granted}},
		{"row 2 the hourly question's never stops asks past the cap", Input{Rec: elsewhere, Power: "ai", Scope: ScopeAIHourly,
			Rows: []Grant{allow("ai", "", false), never("ai", ScopeAIHourly)}},
			Verdict{Kind: Refused, Code: "never"}},
		{"row 2 scoped never leaves other scopes alone", Input{Rec: elsewhere, Declared: all, Power: "shortcuts", Scope: "⇧⌘K",
			Rows: []Grant{never("shortcuts", "⇧⌘J")}},
			Verdict{Kind: AskOnce}},
		{"row 2 another app never row ignored", Input{Rec: elsewhere, Declared: all, Power: "shortcuts", Scope: "⇧⌘K",
			Rows: []Grant{{AppID: otherApp, Power: "shortcuts", Answer: AnswerNever}}},
			Verdict{Kind: AskOnce}},
		{"row 2 danger switch keeps never", Input{Rec: elsewhere, Declared: all, Power: "shortcuts", Scope: "⇧⌘J", Danger: true,
			Rows: []Grant{never("shortcuts", "")}},
			Verdict{Kind: Refused, Code: "never"}},

		// Row 3: app is always granted (unless row 2 never).
		{"row 3 app granted without declaration", Input{Rec: elsewhere, Power: "app"},
			Verdict{Kind: Granted}},

		// Row 4: full-access with unpinned outside script refused with URL.
		{"row 4 full-access unpinned script", Input{Rec: yours, Declared: all, Power: "full-access",
			Unpinned: []string{"https://cdn.example.com/x.js"}, Rows: []Grant{allow("full-access", "", false)}},
			Verdict{Kind: Refused, Code: "unpinned_script", URL: "https://cdn.example.com/x.js"}},
		{"row 4 danger switch keeps the unpinned script refusal", Input{Rec: elsewhere, Declared: all, Power: "full-access", Danger: true,
			Unpinned: []string{"https://cdn.example.com/x.js"}, Rows: []Grant{allow("full-access", "", false)}},
			Verdict{Kind: Refused, Code: "unpinned_script", URL: "https://cdn.example.com/x.js"}},

		// Row 5: Pending asks AskCodeChange for full-access, kept folders and clipboard reads, while other powers keep working.
		{"row 5 pending asks code change on full-access", Input{Rec: pending, Declared: all, Power: "full-access",
			Rows: []Grant{allow("full-access", "", true)}},
			Verdict{Kind: AskCodeChange}},
		{"row 5 pending asks code change on kept folder", Input{Rec: pending, Declared: all, Power: "files", Scope: rootID,
			Rows: []Grant{allow("files", rootID, false)}},
			Verdict{Kind: AskCodeChange}},
		{"row 5 pending on shared yours asks code change", Input{Rec: yoursPending, Declared: all, Power: "full-access", Shared: true,
			Rows: []Grant{allow("full-access", "", false)}},
			Verdict{Kind: AskCodeChange}},
		{"row 5 pending on your app outside a shared folder asks nothing", Input{Rec: yoursPending, Declared: all, Power: "full-access",
			Code: codeA, Rows: []Grant{allow("full-access", "", false)}},
			Verdict{Kind: Granted}},
		{"row 5 pending on an app from elsewhere with the danger switch asks nothing", Input{Rec: pending, Declared: all, Power: "full-access", Danger: true,
			Code: codeA, Rows: []Grant{allow("full-access", "", false)}},
			Verdict{Kind: Granted}},
		{"row 5 danger switch still asks in a shared folder", Input{Rec: pending, Declared: all, Power: "full-access", Danger: true, Shared: true,
			Code: codeA, Rows: []Grant{allow("full-access", "", false)}},
			Verdict{Kind: AskCodeChange}},
		{"row 5 pending leaves notifications and picks working", Input{Rec: pending, Declared: all, Power: "notifications"},
			Verdict{Kind: Granted}},
		{"row 5 pending leaves file pick working", Input{Rec: pending, Declared: all, Power: "files"},
			Verdict{Kind: Granted}},
		{"row 5 a window running code an app from elsewhere never accepted asks code change", Input{Rec: elsewhere, Declared: all, Power: "full-access",
			Code: codeB, Rows: []Grant{allow("full-access", "", true)}},
			Verdict{Kind: AskCodeChange}},
		{"row 5 accepted loaded code keeps full access", Input{Rec: elsewhere, Declared: all, Power: "full-access",
			Code: codeA, Rows: []Grant{allow("full-access", "", true)}},
			Verdict{Kind: Granted}},
		{"row 5 your app runs code it never heard about", Input{Rec: yours, Declared: all, Power: "full-access",
			Code: codeB, Rows: []Grant{allow("full-access", "", false)}},
			Verdict{Kind: Granted}},
		{"row 5 your app in a shared folder asks about code it never accepted", Input{Rec: yours, Declared: all, Power: "full-access", Shared: true,
			Code: codeB, Rows: []Grant{allow("full-access", "", false)}},
			Verdict{Kind: AskCodeChange}},
		{"row 5 pending on shared yours asks code change before a clipboard read", Input{Rec: yoursPending, Declared: all, Power: KeyClipboardRead, Shared: true},
			Verdict{Kind: AskCodeChange}},
		{"row 5 pending on an app from elsewhere asks code change before a clipboard read", Input{Rec: pending, Declared: all, Power: KeyClipboardRead,
			Rows: []Grant{allow(KeyClipboardRead, "", false)}},
			Verdict{Kind: AskCodeChange}},
		{"row 5 pending on shared yours leaves clipboard writes working", Input{Rec: yoursPending, Declared: all, Power: "clipboard", Shared: true},
			Verdict{Kind: Granted}},
		{"row 5 unaccepted loaded code leaves notifications working", Input{Rec: elsewhere, Declared: all, Power: "notifications", Code: codeB},
			Verdict{Kind: Granted}},

		// Row 6: files pick vs root scope.
		{"row 6 files pick granted", Input{Rec: elsewhere, Declared: all, Power: "files"},
			Verdict{Kind: Granted}},
		{"row 6 files kept root with allow row granted", Input{Rec: elsewhere, Declared: all, Power: "files", Scope: rootID,
			Rows: []Grant{allow("files", rootID, false)}},
			Verdict{Kind: Granted}},
		{"row 6 files root without allow row refused no_root", Input{Rec: yours, Declared: all, Power: "files", Scope: rootID},
			Verdict{Kind: Refused, Code: "no_root"}},

		// Row 7: yours (unclaimed, or claimed with typed full-access already).
		{"row 7 your app reads the clipboard with no question", Input{Rec: yours, Declared: all, Power: KeyClipboardRead},
			Verdict{Kind: Granted}},
		{"row 7 your app shortcuts and ai granted with no question", Input{Rec: yours, Declared: all, Power: "shortcuts", Scope: "⇧⌘J"},
			Verdict{Kind: Granted}},
		{"row 7 your app full-access without allow asks once", Input{Rec: yours, Declared: all, Power: "full-access"},
			Verdict{Kind: AskOnce}},
		{"row 7 your app full-access with untyped allow granted", Input{Rec: yours, Declared: all, Power: "full-access",
			Rows: []Grant{allow("full-access", "", false)}},
			Verdict{Kind: Granted}},
		{"row 7 claimed app with typed full-access allow granted", Input{Rec: claimed, Declared: all, Power: "full-access",
			Rows: []Grant{allow("full-access", "", true)}},
			Verdict{Kind: Granted}},
		{"row 7 danger switch treats elsewhere as yours", Input{Rec: elsewhere, Declared: all, Power: KeyClipboardRead, Danger: true},
			Verdict{Kind: Granted}},
		{"row 7 danger switch still asks once for full access", Input{Rec: elsewhere, Declared: all, Power: "full-access", Danger: true},
			Verdict{Kind: AskOnce}},
		{"row 7 danger switch takes an untyped full access allow", Input{Rec: elsewhere, Declared: all, Power: "full-access", Danger: true,
			Rows: []Grant{allow("full-access", "", false)}},
			Verdict{Kind: Granted}},
		{"row 7 danger switch lets Ask AI go with no question", Input{Rec: elsewhere, Power: "ai", Danger: true},
			Verdict{Kind: Granted}},

		// Row 8: yours and claimed without a typed full-access allow row.
		{"row 8 claimed app without typed allow asks typed on full-access", Input{Rec: claimed, Declared: all, Power: "full-access",
			Rows: []Grant{allow("full-access", "", false)}},
			Verdict{Kind: AskTyped}},
		{"row 8 claimed app still reads clipboard with no question", Input{Rec: claimed, Declared: all, Power: KeyClipboardRead},
			Verdict{Kind: Granted}},

		// Row 9: elsewhere.
		{"row 9 elsewhere notifications granted", Input{Rec: elsewhere, Declared: all, Power: "notifications"},
			Verdict{Kind: Granted}},
		{"row 9 elsewhere clipboard write granted", Input{Rec: elsewhere, Declared: all, Power: "clipboard"},
			Verdict{Kind: Granted}},
		{"row 9 elsewhere menu-bar keep-running granted", Input{Rec: elsewhere, Declared: all, Power: "menu-bar", Scope: "keep-running"},
			Verdict{Kind: Granted}},
		{"row 9 elsewhere always-on-top granted", Input{Rec: elsewhere, Declared: all, Power: "always-on-top"},
			Verdict{Kind: Granted}},
		{"row 9 Ask AI asks once for an app from elsewhere", Input{Rec: elsewhere, Power: "ai"},
			Verdict{Kind: AskOnce}},
		{"row 9 Ask AI granted after allow on elsewhere", Input{Rec: elsewhere, Power: "ai",
			Rows: []Grant{allow("ai", "", false)}},
			Verdict{Kind: Granted}},
		{"row 9 clipboard-read asks once on elsewhere and write allow does not cover read", Input{Rec: elsewhere, Declared: all, Power: KeyClipboardRead,
			Rows: []Grant{allow("clipboard", "", false)}},
			Verdict{Kind: AskOnce}},
		{"row 9 shortcuts asks once per scope on elsewhere", Input{Rec: elsewhere, Declared: all, Power: "shortcuts", Scope: "⇧⌘J"},
			Verdict{Kind: AskOnce}},
		{"row 9 full-access asks typed on elsewhere even with untyped allow", Input{Rec: elsewhere, Declared: all, Power: "full-access",
			Rows: []Grant{allow("full-access", "", false)}},
			Verdict{Kind: AskTyped}},
		{"row 9 full-access granted on elsewhere with typed allow", Input{Rec: elsewhere, Declared: all, Power: "full-access",
			Rows: []Grant{allow("full-access", "", true)}},
			Verdict{Kind: Granted}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Decide(c.in); got != c.want {
				t.Fatalf("Decide = %+v, want %+v", got, c.want)
			}
		})
	}
}

// TestGrantsMigrate guards the one-time migration from grants.json to
// grants-v2.json (design.md 2.4.1): the hourly question's never becomes an "ai"
// never scoped to the hourly cap, the keep question's never is dropped (the
// system picker is the answer now), and an "ai-hourly" allow is dropped;
// Follow:"mine" rows survive with Follow dropped; a typed
// full-access allow survives only when its Code matches the file's current
// version 1 hash; other allow rows drop Code and Tier and keep Root; grants.json
// stays byte-for-byte untouched; and unknown jsonkeep fields in grants-v2.json
// survive reads and writes. Bugs that make it fail: keeping a stale typed
// full-access row whose file changed, comparing typed Code against HashV2
// instead of version 1 Hash, dropping a kept folder's Root, an hourly never
// turning Ask AI off, a keep never refusing every file pick, or rewriting
// grants.json.
func TestGrantsMigrate(t *testing.T) {
	config := t.TempDir()
	appsDir := Dir(config)
	if err := os.MkdirAll(appsDir, 0o700); err != nil {
		t.Fatal(err)
	}

	appMatch := "1111111111111111"
	appStale := "2222222222222222"
	appMine := "3333333333333333"

	htmlMatch := []byte("<!doctype html><script>window.same = 1;</script>")
	htmlStaleNow := []byte("<!doctype html><script>window.changed = 2;</script>")
	htmlStaleOld := []byte("<!doctype html><script>window.changed = 1;</script>")

	setMatch, _ := codeset.Of(htmlMatch)
	setStaleOld, _ := codeset.Of(htmlStaleOld)

	docMatch := filepath.Join(config, "match.html")
	docStale := filepath.Join(config, "stale.html")
	if err := os.WriteFile(docMatch, htmlMatch, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(docStale, htmlStaleNow, 0o600); err != nil {
		t.Fatal(err)
	}

	installedV1, _ := json.MarshalIndent(storeFileV1{
		Version: 1,
		Apps: []recordV1{
			{ID: appMatch, Name: "Match", DocumentPath: docMatch, LauncherPath: "/x/Match.app"},
			{ID: appStale, Name: "Stale", DocumentPath: docStale, LauncherPath: "/x/Stale.app"},
			{ID: appMine, Name: "Mine", DocumentPath: "/x/missing.html", LauncherPath: "/x/Mine.app", Origin: OriginMine},
		},
	}, "", "  ")
	if err := os.WriteFile(filepath.Join(appsDir, storeV1Name), installedV1, 0o600); err != nil {
		t.Fatal(err)
	}

	t0 := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	v1Raw, _ := json.MarshalIndent(grantsFileV1{
		Version: 1,
		Grants: []grantV1{
			// The hourly never keeps its scope; the keep never is dropped.
			{AppID: appMine, Power: "ai-hourly", Answer: AnswerNever, Tier: "mine", At: t0},
			{AppID: appStale, Power: "files-keep", Answer: AnswerNever, Tier: "unknown", At: t0},
			// Follow: "mine" kept as allow with Follow/Code/Tier dropped.
			{AppID: appMine, Power: "full-access", Answer: AnswerAllow, Follow: "mine", Code: "oldcode", Tier: "mine", At: t0},
			// Typed full-access matching current v1 hash survives; stale one drops.
			{AppID: appMatch, Power: "full-access", Answer: AnswerAllow, Typed: true, Code: setMatch.Hash, Tier: "unknown", At: t0},
			{AppID: appStale, Power: "full-access", Answer: AnswerAllow, Typed: true, Code: setStaleOld.Hash, Tier: "unknown", At: t0},
			// Other allow rows kept with Code/Tier dropped, Root preserved, duplicates collapsed; an ai-hourly allow dropped.
			{AppID: appMatch, Power: "ai-hourly", Answer: AnswerAllow, Code: "c1", Tier: "unknown", At: t0},
			{AppID: appMatch, Power: "files", Scope: rootID, Answer: AnswerAllow, Code: "c1", Tier: "unknown",
				Root: &Root{ID: rootID, Kind: "directory", Path: "/tmp/kept", Writable: true}, At: t0},
			{AppID: appMatch, Power: "shortcuts", Scope: "⇧⌘J", Answer: AnswerAllow, Code: "c1", Tier: "unknown", At: t0},
			{AppID: appMatch, Power: "shortcuts", Scope: "⇧⌘J", Answer: AnswerAllow, Code: "c2", Tier: "unknown", At: t0.Add(time.Hour)},
		},
	}, "", "  ")
	v1Path := filepath.Join(appsDir, grantsV1Name)
	if err := os.WriteFile(v1Path, v1Raw, 0o600); err != nil {
		t.Fatal(err)
	}

	g, err := OpenGrants(config)
	if err != nil {
		t.Fatal(err)
	}

	// grants.json is byte-identical.
	afterV1, err := os.ReadFile(v1Path)
	if err != nil || !bytes.Equal(afterV1, v1Raw) {
		t.Fatal("grants.json was modified during migration")
	}

	// appMine: never ai past the hourly cap, typed full-access because This
	// File Is Mine took the typed phrase (Follow and Code dropped).
	mineRows := g.Rows(appMine)
	if len(mineRows) != 2 ||
		!slices.ContainsFunc(mineRows, func(r Grant) bool { return r.Power == "ai" && r.Scope == ScopeAIHourly && r.Answer == AnswerNever }) ||
		!slices.ContainsFunc(mineRows, func(r Grant) bool {
			return r.Power == "full-access" && r.Answer == AnswerAllow && r.Typed && r.Code == ""
		}) {
		t.Fatalf("appMine migrated rows = %+v", mineRows)
	}

	// appStale: typed full-access dropped because file changed; files-keep never dropped.
	if staleRows := g.Rows(appStale); len(staleRows) != 0 {
		t.Fatalf("appStale migrated rows = %+v, want none", staleRows)
	}

	// appMatch: typed full-access kept, files allow with Root kept, shortcuts deduplicated to 1 row.
	matchRows := g.Rows(appMatch)
	if len(matchRows) != 3 {
		t.Fatalf("appMatch migrated rows = %+v, want 3 rows", matchRows)
	}
	if !slices.ContainsFunc(matchRows, func(r Grant) bool { return r.Power == "full-access" && r.Typed && r.Code == "" }) {
		t.Fatalf("appMatch missing typed full-access: %+v", matchRows)
	}
	if !slices.ContainsFunc(matchRows, func(r Grant) bool {
		return r.Power == "files" && r.Scope == rootID && r.Root != nil && r.Root.Path == "/tmp/kept"
	}) {
		t.Fatalf("appMatch missing kept root: %+v", matchRows)
	}

	// Unknown fields in grants-v2.json survive a read and write, and minReader > 2 is refused.
	v2Path := filepath.Join(appsDir, grantsFileName)
	seeded := `{"version":2,"minReader":2,"futureTop":true,"grants":[{"appId":"` + appMatch + `","power":"ai","answer":"allow","at":"2026-12-02T00:00:00Z","futureRow":"keep-me"}]}`
	if err := os.WriteFile(v2Path, []byte(seeded), 0o600); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenGrants(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := reopened.Answer(Record{ID: otherApp}, KeyClipboardRead, "", AnswerAllow, false, codeA); err != nil {
		t.Fatal(err)
	}
	written, err := os.ReadFile(v2Path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(written), `"futureTop": true`) || !strings.Contains(string(written), `"futureRow": "keep-me"`) {
		t.Fatalf("unknown jsonkeep keys lost:\n%s", written)
	}

	tooNew := filepath.Join(t.TempDir(), "cfg")
	if err := os.MkdirAll(Dir(tooNew), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(Dir(tooNew), grantsFileName), []byte(`{"version":3,"minReader":3,"grants":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenGrants(tooNew); !errors.Is(err, jsonkeep.ErrTooNew) {
		t.Fatalf("OpenGrants on minReader 3 = %v, want ErrTooNew", err)
	}
}

// TestGrantsMigrateKeepsWhatDecideReads guards the migration against the
// records the store wrote at the same start, read through Decide: full access
// on an app version 1 called Mine and the store made claimed stays granted,
// full access on your app stays granted, an untyped full access on an app from
// elsewhere is dropped rather than shown as allowed while Decide asks for the
// typed phrase, and at a later start an app the store took from installed.json
// brings its grants.json rows while an app whose rows were revoked gets none
// back. Bugs that fail it: migrating Follow mine full access untyped on a
// claimed app, keeping the untyped row on an app from elsewhere, migrating only
// when grants-v2.json is missing, or migrating every app without rows.
// TestGrantsMigrateRunsOnce: a first start whose v1 rows all drop still
// leaves a grants file, so a later start never migrates again against records
// that changed since. Bug that fails it: the migration writing nothing when
// nothing carried over, and running at every start.
func TestGrantsMigrateRunsOnce(t *testing.T) {
	config := t.TempDir()
	appsDir := Dir(config)
	if err := os.MkdirAll(appsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	app := "4444444444444444"
	installedV1, _ := json.MarshalIndent(storeFileV1{Version: 1, Apps: []recordV1{
		{ID: app, Name: "Mine", DocumentPath: "/x/missing.html", LauncherPath: "/x/Mine.app", Origin: OriginMine},
	}}, "", "  ")
	if err := os.WriteFile(filepath.Join(appsDir, storeV1Name), installedV1, 0o600); err != nil {
		t.Fatal(err)
	}
	writeV1 := func(rows ...grantV1) {
		t.Helper()
		raw, _ := json.MarshalIndent(grantsFileV1{Version: 1, Grants: rows}, "", "  ")
		if err := os.WriteFile(filepath.Join(appsDir, grantsV1Name), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t0 := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	writeV1(grantV1{AppID: app, Power: "files-keep", Answer: AnswerNever, Tier: "mine", At: t0})
	if _, err := OpenGrants(config); err != nil {
		t.Fatal(err)
	}
	// A row the migration would carry over, seen only if it runs again.
	writeV1(grantV1{AppID: app, Power: "ai-hourly", Answer: AnswerNever, Tier: "mine", At: t0})
	g, err := OpenGrants(config)
	if err != nil {
		t.Fatal(err)
	}
	if rows := g.Rows(app); len(rows) != 0 {
		t.Fatalf("a second start migrated again: %+v", rows)
	}
}

func TestGrantsMigrateKeepsWhatDecideReads(t *testing.T) {
	config := t.TempDir()
	if err := os.MkdirAll(Dir(config), 0o700); err != nil {
		t.Fatal(err)
	}
	appClaimed, appFrom, appYours, appLater := "1111111111111111", "2222222222222222", "3333333333333333", "4444444444444444"
	html := []byte(`<!doctype html><script type="text/x-clay-app">{"can":["full-access","shortcuts"]}</script><script>1</script>`)
	doc := func(name string) string {
		path := filepath.Join(config, name)
		if err := os.WriteFile(path, html, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	downloaded := map[string]bool{doc("claimed.html"): true, doc("from.html"): true, doc("yours.html"): false, doc("later.html"): false}
	seen := func(path string) (tier.SeenRecord, bool) { return tier.SeenRecord{Downloaded: downloaded[path]}, true }
	laterLauncher := filepath.Join(config, "Later.app")
	if err := os.Mkdir(laterLauncher, 0o700); err != nil {
		t.Fatal(err)
	}
	writeV1 := func(name string, v any) {
		data, _ := json.Marshal(v)
		if err := os.WriteFile(filepath.Join(Dir(config), name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	apps := []recordV1{
		{ID: appClaimed, Name: "Claimed", DocumentPath: filepath.Join(config, "claimed.html"), LauncherPath: "/x/Claimed.app", Origin: OriginMine},
		{ID: appFrom, Name: "From", DocumentPath: filepath.Join(config, "from.html"), LauncherPath: "/x/From.app"},
		{ID: appYours, Name: "Yours", DocumentPath: filepath.Join(config, "yours.html"), LauncherPath: "/x/Yours.app"},
	}
	at := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	rows := []grantV1{
		{AppID: appClaimed, Power: "full-access", Answer: AnswerAllow, Follow: "mine", Code: "x", Tier: "mine", At: at},
		{AppID: appFrom, Power: "full-access", Answer: AnswerAllow, Tier: "local", At: at},
		{AppID: appFrom, Power: "shortcuts", Scope: "⇧⌘J", Answer: AnswerAllow, Tier: "local", At: at},
		{AppID: appYours, Power: "full-access", Answer: AnswerAllow, Tier: "local", At: at},
	}
	writeV1(storeV1Name, storeFileV1{Version: 1, Apps: apps})
	writeV1(grantsV1Name, grantsFileV1{Version: 1, Grants: rows})

	store, g, err := Open(config, seen)
	if err != nil {
		t.Fatal(err)
	}
	fullAccess := func(id string) Verdict {
		rec, _ := store.Get(id)
		return Decide(Input{Rec: rec, Power: "full-access", Rows: g.Rows(id), Declared: []string{"full-access"}, Code: rec.Code.Accepted[len(rec.Code.Accepted)-1]})
	}
	if rec, _ := store.Get(appClaimed); !rec.Claimed {
		t.Fatalf("the store did not claim version 1's Mine app on a downloaded file: %+v", rec)
	}
	if v := fullAccess(appClaimed); v.Kind != Granted {
		t.Fatalf("full access on a claimed app version 1 called Mine = %+v, want Granted", v)
	}
	if v := fullAccess(appYours); v.Kind != Granted {
		t.Fatalf("full access on your app = %+v, want Granted", v)
	}
	if fromRows := g.Rows(appFrom); len(fromRows) != 1 || fromRows[0].Power != "shortcuts" {
		t.Fatalf("an app from elsewhere migrated %+v, want its shortcut and no untyped full access", fromRows)
	}

	// A later start: an older Hyperclay Desktop installed appLater and answered one
	// question, and the person revoked everything on appYours.
	if _, err := g.Delete(func(r Grant) bool { return r.AppID == appYours }); err != nil {
		t.Fatal(err)
	}
	writeV1(storeV1Name, storeFileV1{Version: 1, Apps: append(apps, recordV1{ID: appLater, Name: "Later", DocumentPath: filepath.Join(config, "later.html"), LauncherPath: laterLauncher})})
	writeV1(grantsV1Name, grantsFileV1{Version: 1, Grants: append(rows, grantV1{AppID: appLater, Power: "shortcuts", Scope: "⇧⌘K", Answer: AnswerAllow, Tier: "local", At: at})})
	if store, g, err = Open(config, seen); err != nil {
		t.Fatal(err)
	}
	if later := g.Rows(appLater); len(later) != 1 || later[0].Scope != "⇧⌘K" {
		t.Fatalf("an app installed by an older Hyperclay Desktop migrated %+v at a later start, want its shortcut", later)
	}
	if yours := g.Rows(appYours); len(yours) != 0 {
		t.Fatalf("revoked rows came back at a later start: %+v", yours)
	}
	if fromRows := g.Rows(appFrom); len(fromRows) != 1 {
		t.Fatalf("a later start migrated an app's rows twice: %+v", fromRows)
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
	if err := g.Put(Grant{AppID: testApp, Power: "files", Scope: rootID, Answer: AnswerAllow, Code: codeA, Root: root, At: at}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(Dir(dir), grantsFileName))
	if err != nil || !privateMode(info) {
		t.Fatalf("grants-v2.json mode = %v, %v; want 0600", info, err)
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

// TestNeverReplacesEveryAllowRowOfItsPower guards Put: a never answer replaces
// every row of its power for that app, except that turning Ask AI off keeps
// the hourly question's never. Bugs that fail it: a never that leaves an allow
// row, keeps its code, typed flag or root, touches another app, or deletes the
// hourly never, so turning Ask AI back on drops the person's answer to it.
func TestNeverReplacesEveryAllowRowOfItsPower(t *testing.T) {
	g, _ := OpenGrants(t.TempDir())
	at := time.Now().UTC()
	g.Put(Grant{AppID: testApp, Power: "files", Scope: rootID, Answer: AnswerAllow, Code: codeA, At: at})
	g.Put(Grant{AppID: testApp, Power: "files", Scope: "99990000999900009999000099990000", Answer: AnswerAllow, Code: codeB, At: at})
	g.Put(Grant{AppID: testApp, Power: "ai", Answer: AnswerNever, At: at})
	g.Put(Grant{AppID: otherApp, Power: "files", Scope: rootID, Answer: AnswerAllow, Code: codeA, At: at})
	if err := g.Put(Grant{AppID: testApp, Power: "files", Answer: AnswerNever, Code: codeA, Typed: true, Root: &Root{ID: rootID}, At: at}); err != nil {
		t.Fatal(err)
	}
	rows := g.Rows(testApp)
	if len(rows) != 2 {
		t.Fatalf("rows = %+v, want the ai never row and one files never row", rows)
	}
	for _, r := range rows {
		if r.Answer != AnswerNever || r.Code != "" || r.Typed || r.Root != nil {
			t.Fatalf("row %+v survived a never answer, or kept a code, typed flag or root", r)
		}
	}
	if len(g.Rows(otherApp)) != 1 {
		t.Fatal("a never answer removed another app's row")
	}

	g.Put(Grant{AppID: otherApp, Power: "ai", Answer: AnswerAllow, At: at})
	g.Put(Grant{AppID: otherApp, Power: "ai", Scope: ScopeAIHourly, Answer: AnswerNever, At: at})
	if err := g.Put(Grant{AppID: otherApp, Power: "ai", Answer: AnswerNever, At: at}); err != nil {
		t.Fatal(err)
	}
	var ai []string
	for _, r := range g.Rows(otherApp) {
		if r.Power == "ai" {
			ai = append(ai, r.Scope+":"+r.Answer)
		}
	}
	if slices.Sort(ai); !slices.Equal(ai, []string{":never", "hourly:never"}) {
		t.Fatalf("Ask AI rows after turning it off = %v, want its never and the hourly question's never", ai)
	}
}
