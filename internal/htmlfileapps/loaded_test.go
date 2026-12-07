package htmlfileapps

import (
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/codeset"
	"github.com/panphora/htmlclay/internal/tier"
)

func TestServedNonceIsClaimedOnceForItsOwnFile(t *testing.T) {
	s := NewServed()
	l := Loaded{Path: "/a/journal.html", Hash: codeA, Can: []string{"files"}}
	n := s.Mint(l)
	if _, ok := s.Claim(n, "/a/other.html"); ok {
		t.Fatal("another app's window claimed the nonce")
	}
	n = s.Mint(l)
	got, ok := s.Claim(n, l.Path)
	if !ok || got.Hash != codeA {
		t.Fatalf("Claim = %+v, %v", got, ok)
	}
	if _, ok := s.Claim(n, l.Path); ok {
		t.Fatal("a nonce was claimed twice: a restored page could reuse a served nonce")
	}
	clock := time.Now()
	s.now = func() time.Time { return clock }
	n = s.Mint(l)
	clock = clock.Add(ServedLife + time.Second)
	if _, ok := s.Claim(n, l.Path); ok {
		t.Fatal("an expired nonce was claimed")
	}
	if _, ok := s.Claim("deadbeef", l.Path); ok {
		t.Fatal("an unknown nonce was claimed")
	}
}

func TestServedKeepsAtMostItsCap(t *testing.T) {
	s := NewServed()
	clock := time.Now()
	s.now = func() time.Time { clock = clock.Add(time.Millisecond); return clock }
	l := Loaded{Path: "/a/journal.html", Hash: codeA}
	first := s.Mint(l)
	var last string
	for range servedMax {
		last = s.Mint(l)
	}
	if len(s.m) != servedMax {
		t.Fatalf("%d nonces waiting, want %d", len(s.m), servedMax)
	}
	if _, ok := s.Claim(first, l.Path); ok {
		t.Fatal("the oldest nonce survived past the cap")
	}
	if _, ok := s.Claim(last, l.Path); !ok {
		t.Fatal("the newest nonce was dropped")
	}
}

func TestJudge(t *testing.T) {
	mine := tier.Verdict{Tier: tier.Mine}
	loadedA := codeset.Set{Hash: codeA}
	loadedB := codeset.Set{Hash: codeB}
	kept := func(code string) Grant {
		return Grant{AppID: testApp, Power: "files", Scope: rootID, Answer: AnswerAllow, Code: code, At: time.Now()}
	}
	plain := func(code string) Grant {
		return Grant{AppID: testApp, Power: "full-access", Answer: AnswerAllow, Code: code, Tier: "mine", At: time.Now()}
	}
	followed := func() Grant {
		return Grant{AppID: testApp, Power: "full-access", Answer: AnswerAllow, Code: codeA, Follow: FollowMine, Tier: "mine", At: time.Now()}
	}
	files := []string{"files"}
	fullAccess := []string{"full-access"}
	cases := []struct {
		name    string
		in      Input
		current string
		picked  bool
		step    Step
		prior   string
	}{
		{"never answers whatever the code", Input{Verdict: mine, Loaded: loadedA, Declared: files, Key: "files", Rows: []Grant{{AppID: testApp, Power: "files", Answer: AnswerNever}}},
			codeB, false, StepRefuse, ""},
		{"ai goes on while the code drifted", Input{Verdict: mine, Loaded: loadedA, Key: "ai"}, codeB, false, StepGo, ""},
		{"a kept folder for this code", Input{Verdict: mine, Loaded: loadedA, Declared: files, Key: "files", Scope: rootID, Rows: []Grant{kept(codeA)}},
			codeA, false, StepGo, ""},
		{"drift while holding a row asks the code-change question", Input{Verdict: mine, Loaded: loadedA, Declared: files, Key: "files", Rows: []Grant{kept(codeA)}},
			codeB, false, StepAskCodeChange, codeA},
		{"drift with this load's pick reloads", Input{Verdict: mine, Loaded: loadedA, Declared: files, Key: "files"},
			codeB, true, StepReload, ""},
		{"drift with nothing held: a pick goes on", Input{Verdict: mine, Loaded: loadedA, Declared: files, Key: "files"},
			codeB, false, StepGo, ""},
		{"drift with nothing held: a question reloads instead of naming old code", Input{Verdict: mine, Loaded: loadedA, Declared: files, Key: KeyFilesKeep, Scope: rootID},
			codeB, false, StepReload, ""},
		{"a fresh load of edited code asks the code-change question", Input{Verdict: mine, Loaded: loadedB, Declared: files, Key: "files", Scope: rootID, Rows: []Grant{kept(codeA)}},
			codeB, false, StepAskCodeChange, codeA},
		{"a new folder to keep is a power question", Input{Verdict: mine, Loaded: loadedA, Declared: files, Key: KeyFilesKeep, Scope: rootID},
			codeA, false, StepAskPower, ""},
		{"a follow row covers new code while the file is mine",
			Input{Verdict: mine, Loaded: loadedA, Declared: fullAccess, Key: "full-access", Rows: []Grant{followed()}},
			codeB, false, StepGo, ""},
		{"a follow row on a file that changed hands reloads instead", Input{Verdict: tier.Verdict{Tier: tier.Unknown}, Loaded: loadedA, Declared: fullAccess, Key: "full-access", Rows: []Grant{followed()}},
			codeB, false, StepReload, ""},
		{"a plain full-access row for old code asks the code-change question", Input{Verdict: mine, Loaded: loadedA, Declared: fullAccess, Key: "full-access", Rows: []Grant{plain(codeA)}},
			codeB, false, StepAskCodeChange, codeA},
		{"full access with nothing held is a power question, not a reload", Input{Verdict: mine, Loaded: loadedA, Declared: fullAccess, Key: "full-access"},
			codeA, true, StepAskPower, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := Judge(c.in, c.current, c.picked)
			if g.Step != c.step || g.Prior != c.prior {
				t.Fatalf("Judge = step %d prior %q, want step %d prior %q", g.Step, g.Prior, c.step, c.prior)
			}
		})
	}
}

// TestAFollowedSmallPowerGoesOnStaleCode: a window that loaded code A while the
// file is now at B, with a follow row for the menu bar item, goes on for the
// menu bar item, and asks the code-change question once the row is plain.
// Guards: Judge's stale branch. Bug that fails it: the follow counted for full
// access only.
func TestAFollowedSmallPowerGoesOnStaleCode(t *testing.T) {
	mine := tier.Verdict{Tier: tier.Mine}
	row := Grant{AppID: testApp, Power: "menu-bar", Scope: "keep-running", Answer: AnswerAllow, Code: codeA, Tier: "mine", At: time.Now()}
	in := Input{Verdict: mine, Loaded: codeset.Set{Hash: codeA}, Declared: []string{"menu-bar"}, Key: "menu-bar", Scope: "keep-running"}
	row.Follow = FollowMine
	in.Rows = []Grant{row}
	if g := Judge(in, codeB, false); g.Step != StepGo || !g.Decision.ByFollow {
		t.Fatalf("a followed menu bar item on new code = step %d, want go", g.Step)
	}
	row.Follow = ""
	in.Rows = []Grant{row}
	if g := Judge(in, codeB, false); g.Step != StepAskCodeChange || g.Prior != codeA {
		t.Fatalf("a plain menu bar row on new code = step %d prior %q, want the code-change question", g.Step, g.Prior)
	}
}
