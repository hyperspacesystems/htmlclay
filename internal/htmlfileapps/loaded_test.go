package htmlfileapps

import (
	"testing"
	"time"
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

// TestJudge guards Judge's combination of Decide and loaded-window state:
// your apps outside a shared folder never reload on disk drift (even before or
// after full access is granted); unclaimed nonces refuse with code_changed;
// Pending on full-access or a kept folder asks StepAskCodeChange from the
// newest accepted hash with Stale marking drift; and an app from elsewhere
// reloads rather than showing a power question for stale code, or rather than
// using full access or a kept folder over code on disk it never accepted and
// Hyperclay Desktop never heard written. Bugs that fail it: returning StepReload for
// your app on disk drift, allowing calls when loadedHash is empty, comparing
// AskCodeChange against an empty Prior, or granting full access while the file
// holds unheard code.
func TestJudge(t *testing.T) {
	yours := Record{ID: testApp, Owner: OwnerYours, Code: CodeState{Accepted: []string{codeA}}}
	elsewhere := Record{ID: testApp, Owner: OwnerElsewhere, Code: CodeState{Accepted: []string{codeA}}}
	pending := Record{ID: testApp, Owner: OwnerElsewhere, Code: CodeState{Accepted: []string{"old0", codeA}, Pending: codeB}}

	all := []string{"full-access", "files", "shortcuts", "notifications"}
	fullAllow := Grant{AppID: testApp, Power: "full-access", Answer: AnswerAllow}
	typedFull := Grant{AppID: testApp, Power: "full-access", Answer: AnswerAllow, Typed: true}
	kept := Grant{AppID: testApp, Power: "files", Scope: rootID, Answer: AnswerAllow}

	cases := []struct {
		name               string
		in                 Input
		loadedHash, disk   string
		wantStep           Step
		wantCode, wantFrom string
		wantStale          bool
	}{
		{"your app after outside edit with new code: no question, no reload",
			Input{Rec: yours, Declared: all, Power: "full-access", Rows: []Grant{fullAllow}},
			codeA, codeB, StepGo, "", "", false},
		{"your app asking first full-access after outside edit: asks power, no reload",
			Input{Rec: yours, Declared: all, Power: "full-access"},
			codeA, codeB, StepAskPower, "", "", false},
		{"no loaded nonce refuses code_changed",
			Input{Rec: yours, Declared: all, Power: "files"},
			"", codeA, StepRefuse, "code_changed", "", false},
		{"app power works even before nonce claim",
			Input{Rec: yours, Power: "app"},
			"", codeA, StepGo, "", "", false},
		{"never refuses before nonce check",
			Input{Rec: yours, Declared: all, Power: "files", Rows: []Grant{{AppID: testApp, Power: "files", Answer: AnswerNever}}},
			"", codeA, StepRefuse, "never", "", false},
		{"elsewhere own save pending asks code change from newest accepted with Stale",
			Input{Rec: pending, Declared: all, Power: "full-access", Rows: []Grant{typedFull}},
			codeA, codeB, StepAskCodeChange, "", codeA, true},
		{"elsewhere fresh load of pending code asks code change without Stale",
			Input{Rec: pending, Declared: all, Power: "files", Scope: rootID, Rows: []Grant{kept}},
			codeB, codeB, StepAskCodeChange, "", codeA, false},
		{"elsewhere pending still lets notifications go on",
			Input{Rec: pending, Declared: all, Power: "notifications"},
			codeA, codeB, StepGo, "", "", false},
		{"elsewhere power question with drifted disk reloads instead of naming stale code",
			Input{Rec: elsewhere, Declared: all, Power: "full-access"},
			codeA, codeB, StepReload, "code_changed", "", false},
		{"shared your app power question with drifted disk reloads",
			Input{Rec: yours, Declared: all, Power: "full-access", Shared: true},
			codeA, codeB, StepReload, "code_changed", "", false},
		{"elsewhere full access over code Hyperclay Desktop never heard written reloads to ask about it",
			Input{Rec: elsewhere, Declared: all, Power: "full-access", Rows: []Grant{typedFull}},
			codeA, codeB, StepReload, "code_changed", "", false},
		{"elsewhere kept folder over code Hyperclay Desktop never heard written reloads to ask about it",
			Input{Rec: elsewhere, Declared: all, Power: "files", Scope: rootID, Rows: []Grant{kept}},
			codeA, codeB, StepReload, "code_changed", "", false},
		{"elsewhere full access over disk code already accepted goes on",
			Input{Rec: Record{ID: testApp, Owner: OwnerElsewhere, Code: CodeState{Accepted: []string{codeB, codeA}}}, Declared: all, Power: "full-access", Rows: []Grant{typedFull}},
			codeA, codeB, StepGo, "", "", false},
		{"elsewhere notifications over unheard disk code goes on",
			Input{Rec: elsewhere, Declared: all, Power: "notifications"},
			codeA, codeB, StepGo, "", "", false},
		{"danger switch: elsewhere full access over unheard disk code goes on, as for your app",
			Input{Rec: elsewhere, Declared: all, Power: "full-access", Rows: []Grant{fullAllow}, Danger: true},
			codeA, codeB, StepGo, "", "", false},
		{"danger switch: elsewhere first full access after an outside edit asks the power, no reload",
			Input{Rec: elsewhere, Declared: all, Power: "full-access", Danger: true},
			codeA, codeB, StepAskPower, "", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := c.in
			in.Code = c.loadedHash
			g := Judge(in, c.disk)
			if g.Step != c.wantStep || g.Code != c.wantCode || g.Prior != c.wantFrom || g.Stale != c.wantStale {
				t.Fatalf("Judge = %+v, want step=%d code=%q prior=%q stale=%v",
					g, c.wantStep, c.wantCode, c.wantFrom, c.wantStale)
			}
		})
	}
}
