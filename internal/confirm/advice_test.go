package confirm

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// TestAdviceUpdatesTheOpenQuestionAndStopsWithIt guards A4's advice on an
// open question: a quiet update changes what the question shows without
// raising its revision, an update with problems raises it once so an answer
// to the question as it looked before is refused, the advice's context ends
// when the question is answered, and a late update after that changes
// nothing. Bugs that fail it: raising the revision on every update, never
// raising it, never ending the advice (the AI tool keeps running after the
// answer), or a late update bringing an answered question back.
func TestAdviceUpdatesTheOpenQuestionAndStopsWithIt(t *testing.T) {
	h := newHarness(t)
	shows := make(chan func(htmlfileapps.AIRead, bool), 1)
	stopped := make(chan struct{})
	out := h.ask(context.Background(), Ask{
		Kind:     "installApp",
		Document: "app.html",
		Answers:  []string{"deny", "install"},
		AIRead:   &htmlfileapps.AIRead{State: htmlfileapps.AIReadRunning},
		Advise: func(ctx context.Context, show func(htmlfileapps.AIRead, bool)) {
			shows <- show
			<-ctx.Done()
			close(stopped)
		},
	})
	var show func(htmlfileapps.AIRead, bool)
	select {
	case show = <-shows:
	case <-time.After(5 * time.Second):
		t.Fatal("the advice never started")
	}
	readIs := func(state string) func([]Pending) bool {
		return func(p []Pending) bool {
			return len(p) == 1 && p[0].Ask.AIRead != nil && p[0].Ask.AIRead.State == state
		}
	}

	show(htmlfileapps.AIRead{State: htmlfileapps.AIReadFailed, Reason: htmlfileapps.AIReadNoTool}, false)
	if p := h.awaitPending(readIs(htmlfileapps.AIReadFailed))[0]; p.Revision != 1 {
		t.Fatalf("revision = %d after a quiet update, want 1", p.Revision)
	}
	found := []htmlfileapps.AIFinding{{Kind: "sendsData", Host: "api.example.com", Line: 2}}
	show(htmlfileapps.AIRead{State: htmlfileapps.AIReadDone, Findings: found}, true)
	p := h.awaitPending(readIs(htmlfileapps.AIReadDone))[0]
	if p.Revision != 2 || !slices.Equal(p.Ask.AIRead.Findings, found) {
		t.Fatalf("after problems: revision %d, findings %+v; want 2 and %+v", p.Revision, p.Ask.AIRead.Findings, found)
	}
	if err := h.r.Answer(p.ID, 1, "install", "", ""); !errors.Is(err, ErrRequestChanged) {
		t.Fatalf("an answer to the question as it was before the problems = %v, want ErrRequestChanged", err)
	}
	if err := h.r.Answer(p.ID, 2, "install", "", ""); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if res := h.awaitAsk(out); res.err != nil || res.reply.Choice != "install" {
		t.Fatalf("Ask = %+v, %v; want install", res.reply, res.err)
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the advice kept running after the answer")
	}
	show(htmlfileapps.AIRead{State: htmlfileapps.AIReadDone}, true)
	if pending := h.r.Pending(); len(pending) != 0 {
		t.Fatalf("a late update left %+v open", pending)
	}
}

// TestStopAdviceStopsReadsInProgress guards A4's switch going off: every open
// question's advice stops (its context ends), the question keeps the revision
// it had so an answer to it as it looks still counts, and a second stop
// changes nothing. Bugs that fail it: leaving the read running, raising the
// revision when the advice is taken off, or forgetting the second question.
func TestStopAdviceStopsReadsInProgress(t *testing.T) {
	h := newHarness(t)
	stopped := make(chan struct{}, 2)
	advise := func(ctx context.Context, show func(htmlfileapps.AIRead, bool)) {
		<-ctx.Done()
		stopped <- struct{}{}
	}
	for _, doc := range []string{"one.html", "two.html"} {
		h.ask(context.Background(), Ask{
			Kind:     "installApp",
			Document: doc,
			Answers:  []string{"deny", "install"},
			AIRead:   &htmlfileapps.AIRead{State: htmlfileapps.AIReadRunning},
			Advise:   advise,
		})
	}
	h.awaitPending(func(p []Pending) bool { return len(p) == 2 })
	if !h.r.StopAdvice() {
		t.Fatal("StopAdvice = false with reads running, want true")
	}
	for i := 0; i < 2; i++ {
		select {
		case <-stopped:
		case <-time.After(5 * time.Second):
			t.Fatalf("read %d kept running after the switch went off", i+1)
		}
	}
	pending := h.awaitPending(func(p []Pending) bool {
		for _, p := range p {
			if p.Ask.AIRead != nil {
				return false
			}
		}
		return len(p) == 2
	})
	for _, p := range pending {
		if p.Revision != 1 {
			t.Fatalf("%s: revision = %d after the advice was taken off, want 1", p.Ask.Document, p.Revision)
		}
	}
	if h.r.StopAdvice() {
		t.Fatal("StopAdvice = true with no advice left, want false")
	}
	if err := h.r.Answer(pending[0].ID, 1, "install", "", ""); err != nil {
		t.Fatalf("an answer at the unchanged revision = %v, want it accepted", err)
	}
}
