package htmlfileapps

import (
	"crypto/rand"
	"encoding/hex"
	"slices"
	"sync"
	"time"

	"github.com/panphora/htmlclay/internal/tier"
)

// ServedLife is how long a served nonce waits for its window's page frame.
const ServedLife = 5 * time.Minute

// servedMax caps the nonces waiting at once. Any local request that carries an
// app window's user agent mints one, so the oldest goes first past the cap.
const servedMax = 1024

// Loaded is the code a window loaded: what the host served it, read from the
// stored bytes (the bytes the tier store hashes), never from the served ones.
type Loaded struct {
	Path     string // canonical path of the file served
	Hash     string // codeset hash of those bytes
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
	StepAskPower                  // the power question, as Decide said (Ask or AskTyped)
	StepAskCodeChange             // the code-change question, from Gate.Prior to the code that runs
	StepReload                    // answer code_changed, forget this load's picks, push reload
)

// Gate is Judge's answer.
type Gate struct {
	Decision Decision
	Step     Step
	Code     string
	Prior    string // StepAskCodeChange: the approved version the question compares with
	Stale    bool   // StepAskCodeChange: the window runs older code than the file; reload after Allow
}

// Judge is the whole policy for one call: Decide, then whether the code the
// window loaded is still the file's code. current is the stored file's code
// hash now; picked reports a folder or file picked in this load, and matters
// only to files calls.
//
//   - Never and Refused answer at once, whatever the code.
//   - app and ai go on (Decide granted them; nothing they do is code-keyed in milestone 3).
//   - The file's code changed since the window loaded it (live sync may have
//     patched new code into the page): a full-access call the person's own
//     follow row covers goes on (David's checkbox covers every code version
//     while the file stays theirs); otherwise, if the app holds allow rows for
//     the loaded code, ask the code-change question for the file's code, then
//     reload; otherwise, if the call would ask or uses this load's picks,
//     reload, because a question must never name code that no longer runs. A
//     pick with nothing held goes on: the system panel is the person's consent.
//   - The code did not change: a call Decide would ask about, from an app that
//     holds allow rows for an older version, asks the code-change question first
//     (one question for everything held, with the diff); else the power question.
func Judge(in Input, current string, picked bool) Gate {
	d := Decide(in)
	switch d.Kind {
	case Never, Refused:
		return Gate{Decision: d, Step: StepRefuse, Code: d.Code}
	}
	if k := powerOfKey(in.Key); k == "app" || k == "ai" {
		return Gate{Decision: d, Step: StepGo}
	}
	if current != in.Loaded.Hash {
		// David's checkbox covers every code version while the file stays the
		// person's, wherever the new code came from (item 48).
		if d.Kind == Granted && in.Key == "full-access" && followGrants(in) {
			return Gate{Decision: d, Step: StepGo}
		}
		if len(HeldFor(in.Rows, in.Loaded.Hash)) > 0 {
			return Gate{Decision: d, Step: StepAskCodeChange, Prior: in.Loaded.Hash, Stale: true}
		}
		if d.Kind != Granted || (in.Key == "files" && (in.Scope != "" || picked)) {
			return Gate{Decision: d, Step: StepReload, Code: "code_changed"}
		}
		return Gate{Decision: d, Step: StepGo}
	}
	if d.Kind == Granted {
		return Gate{Decision: d, Step: StepGo}
	}
	if prior := PriorCode(in.Rows, in.Loaded.Hash); prior != "" && slices.Contains(HeldFor(in.Rows, prior), in.Key) {
		return Gate{Decision: d, Step: StepAskCodeChange, Prior: prior}
	}
	return Gate{Decision: d, Step: StepAskPower}
}

// followGrants reports whether a full-access follow row is what grants in.
func followGrants(in Input) bool {
	if in.Verdict.Tier != tier.Mine {
		return false
	}
	for _, r := range in.Rows {
		if r.Power == "full-access" && r.Answer == AnswerAllow && r.Follow == FollowMine {
			return true
		}
	}
	return false
}
