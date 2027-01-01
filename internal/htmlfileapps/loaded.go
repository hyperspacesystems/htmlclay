package htmlfileapps

import (
	"crypto/rand"
	"encoding/hex"
	"slices"
	"sync"
	"time"
)

// ServedLife is how long a served nonce waits for its window's page frame.
const ServedLife = 5 * time.Minute

// servedMax caps the nonces waiting at once. Any local request that carries an
// app window's user agent mints one, so the oldest goes first past the cap.
const servedMax = 1024

// Loaded is the code a window loaded: what the host served it, read from the
// stored bytes, never from the served ones.
type Loaded struct {
	Path     string // canonical path of the file served
	Hash     string // version 2 codeset hash of those bytes
	Unpinned []string
	Can      []string // the declaration in those bytes
}

// Served maps each X-Clay-Served nonce to the code it was served with. A nonce
// is claimed once, by a window of the app whose file it was served from, within
// ServedLife.
type Served struct {
	mu  sync.Mutex
	m   map[string]servedEntry
	now func() time.Time
}

type servedEntry struct {
	loaded Loaded
	at     time.Time
}

func NewServed() *Served { return &Served{m: map[string]servedEntry{}, now: time.Now} }

// Mint records l and returns a fresh nonce for the response header.
func (s *Served) Mint(l Loaded) string {
	b := make([]byte, 16)
	rand.Read(b)
	nonce := hex.EncodeToString(b)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	oldest, oldestAt := "", now
	for k, e := range s.m {
		if now.Sub(e.at) > ServedLife {
			delete(s.m, k)
		} else if !e.at.After(oldestAt) {
			oldest, oldestAt = k, e.at
		}
	}
	if len(s.m) >= servedMax {
		delete(s.m, oldest)
	}
	s.m[nonce] = servedEntry{loaded: l, at: now}
	return nonce
}

// Claim takes the nonce for a window whose app's file is path (canonical). It
// fails for an unknown, expired, already claimed or other file's nonce, and
// the window then has no loaded code: every gated call answers code_changed.
func (s *Served) Claim(nonce, path string) (Loaded, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.m[nonce]
	if !ok {
		return Loaded{}, false
	}
	delete(s.m, nonce)
	if s.now().Sub(e.at) > ServedLife || e.loaded.Path != path || e.loaded.Hash == "" {
		return Loaded{}, false
	}
	return e.loaded, true
}

// Step is what the host does with one gated call.
type Step int

const (
	StepGo            Step = iota // the call goes on
	StepRefuse                    // answer Gate.Code
	StepAskPower                  // the power question, as Decide said (AskOnce or AskTyped)
	StepAskCodeChange             // the code-change question, from Gate.Prior to Pending
	StepReload                    // answer code_changed, forget this load's picks, push reload
)

// Gate is Judge's answer.
type Gate struct {
	Verdict Verdict
	Step    Step
	Code    string
	Prior   string // StepAskCodeChange: the newest accepted version the diff compares with
	Stale   bool   // StepAskCodeChange: the window loaded older code than the file holds now
}

// Judge combines Decide with the window's loaded code (in.Code) and current,
// the file's code now.
//
//   - Not declared and never refuse at once.
//   - A window that claimed no served nonce (no loaded code) refuses every
//     gated call other than "app" with code_changed so the window reloads.
//   - Your apps outside a shared folder never reload on disk drift (StepReload
//     is never returned for them).
//   - AskCodeChange compares the newest accepted hash with the code that waits.
//   - On an app from elsewhere (or in a shared folder), a power question whose
//     window loaded older code than the file holds reloads first so the prompt
//     never describes stale code, and so does full access or a kept folder
//     while the file holds code the person never accepted and Hyperclay Desktop never
//     heard written: the reloaded window asks about it.
func Judge(in Input, current string) Gate {
	v := Decide(in)
	if v.Kind == Refused && (v.Code == "not_declared" || v.Code == "never") {
		return Gate{Verdict: v, Step: StepRefuse, Code: v.Code}
	}
	if in.Power == "app" {
		return Gate{Verdict: v, Step: StepGo}
	}
	if in.Code == "" {
		return Gate{Verdict: Verdict{Kind: Refused, Code: "code_changed"}, Step: StepRefuse, Code: "code_changed"}
	}
	switch v.Kind {
	case Refused:
		return Gate{Verdict: v, Step: StepRefuse, Code: v.Code}
	case Granted:
		if codeGated(in.Power, in.Scope) && in.Checked() && current != "" && current != in.Code && !slices.Contains(in.Rec.Code.Accepted, current) {
			return Gate{Verdict: Verdict{Kind: AskCodeChange}, Step: StepReload, Code: "code_changed"}
		}
		return Gate{Verdict: v, Step: StepGo}
	case AskCodeChange:
		prior := in.Code
		if n := len(in.Rec.Code.Accepted); n > 0 {
			prior = in.Rec.Code.Accepted[n-1]
		}
		return Gate{Verdict: v, Step: StepAskCodeChange, Prior: prior, Stale: current != "" && current != in.Code}
	}
	if in.Checked() && current != "" && current != in.Code {
		return Gate{Verdict: v, Step: StepReload, Code: "code_changed"}
	}
	return Gate{Verdict: v, Step: StepAskPower}
}
