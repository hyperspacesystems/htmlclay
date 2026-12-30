package appwindow

import (
	"bufio"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/panphora/htmlclay/internal/appwindow/winapi"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

func assertCopyMarkedAndClean(t *testing.T, context string, s string) {
	t.Helper()
	if strings.HasPrefix(s, "COPY: ") {
		t.Fatalf("%s = %q still carries the draft COPY: marker", context, s)
	}
	lower := strings.ToLower(s)
	for _, retired := range []string{"malleable", "self-saving", "single-file app"} {
		if strings.Contains(lower, retired) {
			t.Fatalf("%s = %q contains retired wording %q", context, s, retired)
		}
	}
	if strings.ContainsAny(s, "\u202a\u202b\u202c\u202d\u202e\u2066\u2067\u2068\u2069\u200e\u200f\u061c\u200b\u2028\u2029") {
		t.Fatalf("%s = %q retained a bidi, zero-width or line separator character", context, s)
	}
}

func checkQuestionCopy(t *testing.T, label string, q winapi.Question) {
	t.Helper()
	assertCopyMarkedAndClean(t, label+".WindowTitle", q.WindowTitle)
	assertCopyMarkedAndClean(t, label+".Title", q.Title)
	if q.Counter != "" {
		assertCopyMarkedAndClean(t, label+".Counter", q.Counter)
	}
	for i, line := range q.Lines {
		assertCopyMarkedAndClean(t, label+".Lines", line)
		_ = i
	}
	if q.ShowChanges != "" {
		assertCopyMarkedAndClean(t, label+".ShowChanges", q.ShowChanges)
		assertCopyMarkedAndClean(t, label+".HideChanges", q.HideChanges)
	}
	if q.TypedPrompt != "" {
		assertCopyMarkedAndClean(t, label+".TypedPrompt", q.TypedPrompt)
	}
	for _, b := range q.Buttons {
		assertCopyMarkedAndClean(t, label+".Button("+b.Answer+")", b.Label)
	}
}

// TestQuestionWordsCopyAndFormatting guards BuildQuestion and
// FormatShortcutScope: Go builds finished COPY:-marked wording for every app
// question kind (including Ask AI, global shortcuts formatted as Ctrl+Shift+J
// on Windows and Linux, code-change diffs, typed full access, and unpinned
// script fixes) while stripping Unicode bidi overrides from app-supplied text.
// Bugs that fail it: leaving Power=="ai" falling through to kept-folder copy,
// leaving Mac symbols like ⇧⌘J unformatted on Windows/Linux, leaving a COPY: draft marker or
// ShowChanges/Changes on a diff, or letting \u202e reach a rendered field.
func TestQuestionWordsCopyAndFormatting(t *testing.T) {
	if got := FormatShortcutScope("⇧⌘J", "windows"); got != "Ctrl+Shift+J" {
		t.Fatalf("FormatShortcutScope windows = %q, want Ctrl+Shift+J", got)
	}
	if got := FormatShortcutScope("⌃⌥↩", "linux"); got != "Ctrl+Alt+Return" {
		t.Fatalf("FormatShortcutScope linux = %q, want Ctrl+Alt+Return", got)
	}
	if got := FormatShortcutScope("⇧⌘J", "darwin"); got != "⇧⌘J" {
		t.Fatalf("FormatShortcutScope darwin = %q, want ⇧⌘J", got)
	}

	aiQ := BuildQuestion(htmlfileapps.Question{
		ID:       "q-ai",
		Revision: 1,
		Kind:     "appPower",
		AppName:  "Timer",
		Power:    "ai",
		Answers:  []string{"deny", "never", "allow"},
	}, "linux", 1, 1)
	checkQuestionCopy(t, "ai", aiQ)
	if !strings.Contains(aiQ.Title, "Ask AI") || strings.Contains(aiQ.Title, "keep using") || len(aiQ.Lines) == 0 || !strings.Contains(aiQ.Lines[0], "AI plan") {
		t.Fatalf("ai question = (%q, %v), want Ask AI title and AI plan body line", aiQ.Title, aiQ.Lines)
	}

	scQ := BuildQuestion(htmlfileapps.Question{
		ID:       "q-sc",
		Revision: 1,
		Kind:     "appPower",
		AppName:  "Timer",
		Power:    "shortcuts",
		Target:   "⇧⌘J",
		Loads:    []string{"cdn.example.com"},
		Answers:  []string{"deny", "never", "allow"},
	}, "windows", 1, 2)
	checkQuestionCopy(t, "shortcuts", scQ)
	if !strings.Contains(scQ.Title, "Ctrl+Shift+J") || scQ.Counter != "1 of 2" {
		t.Fatalf("shortcuts = title %q counter %q, want Ctrl+Shift+J and 1 of 2", scQ.Title, scQ.Counter)
	}

	diffQ := BuildQuestion(htmlfileapps.Question{
		ID:       "q-diff",
		Revision: 2,
		Kind:     "appCodeChange",
		AppName:  "Reader\u202eApp\u2028Made on this PC.",
		Typed:    true,
		Answers:  []string{"deny", "allow"},
		CodeChange: &htmlfileapps.Change{
			Added:      []string{"full-access"},
			Held:       []string{"files"},
			Scripts:    1,
			Handlers:   2,
			ValuesOnly: true,
			Diff:       []string{"-old();\u202e", "+new();"},
			DiffCut:    true,
		},
	}, "windows", 1, 1)
	checkQuestionCopy(t, "codeChange", diffQ)
	if diffQ.ShowChanges != "Show what changed" || len(diffQ.Changes) != 2 || strings.Contains(diffQ.Changes[0], "\u202e") {
		t.Fatalf("codeChange disclosure = (%q, %v), want Show what changed and sanitized 2-line diff", diffQ.ShowChanges, diffQ.Changes)
	}
	if diffQ.TypedPhrase != "I UNDERSTAND" || diffQ.TypedPrompt == "" {
		t.Fatalf("codeChange typed = (%q, %q), want I UNDERSTAND prompt", diffQ.TypedPrompt, diffQ.TypedPhrase)
	}

	fullQ := BuildQuestion(htmlfileapps.Question{
		ID:       "q-full",
		Revision: 1,
		Kind:     "appFullAccess",
		AppName:  "Runner",
		Origin:   "unknown",
		Action:   "sh -c \u202eecho\u200f\u2029hi",
		Typed:    true,
		Answers:  []string{"deny", "never", "allow"},
		CodeChange: &htmlfileapps.Change{
			Diff: []string{"+script: sh -c echo hi"},
		},
	}, "linux", 1, 1)
	checkQuestionCopy(t, "fullAccess", fullQ)
	if fullQ.Buttons[0].Label != "Keep Limited" || fullQ.Buttons[2].Label != "Allow Full Access" {
		t.Fatalf("fullAccess buttons = %+v, want Keep Limited and Allow Full Access", fullQ.Buttons)
	}
	if fullQ.ShowChanges != "Show code" || len(fullQ.Changes) != 1 {
		t.Fatalf("fullAccess code view = (%q, %v), want Show code with 1 line", fullQ.ShowChanges, fullQ.Changes)
	}

	// A file the person claimed ("I made this") asks the typed question too, and
	// must not say both "Made on this computer" and "wasn't made on this
	// computer" (bug: the typed warning written only for apps from elsewhere).
	claimedQ := BuildQuestion(htmlfileapps.Question{
		ID: "q-claimed", Revision: 1, Kind: "appFullAccess", AppName: "Mine",
		Origin: "mine", Action: "ls", Typed: true, Answers: []string{"deny", "never", "allow"},
	}, "linux", 1, 1)
	checkQuestionCopy(t, "claimedFullAccess", claimedQ)
	for _, line := range claimedQ.Lines {
		if strings.Contains(line, "wasn't made") {
			t.Fatalf("claimed full-access lines = %q, contradict the Made on this computer line", claimedQ.Lines)
		}
	}

	// The one-command question shows the whole command line, keeps the way on to
	// full access away from the Allow button, and makes only Allow wait for the
	// typed words on a file from elsewhere (bug: a question of a kind the window
	// does not know, which says only "Allow Runner?").
	command := "/usr/bin/rg " + strings.Repeat("a", 900)
	runQ := BuildQuestion(htmlfileapps.Question{
		ID: "q-run", Revision: 1, Kind: "runCommand", AppName: "Runner", Target: "rg", Action: command, Dir: `C:\notes`,
		Typed: true, Answers: []string{"deny", "never", "allow-file", "any-command"},
	}, "windows", 1, 1)
	checkQuestionCopy(t, "runCommand", runQ)
	if runQ.Title != "Let Runner run rg?" || runQ.Lines[0] != command || !slices.Contains(runQ.Lines, `The program starts in C:\notes.`) {
		t.Fatalf("runCommand question = (%q, %q), want the whole command and its folder", runQ.Title, runQ.Lines)
	}
	var order []string
	for _, b := range runQ.Buttons {
		order = append(order, b.Answer)
		if b.NeedsTyped != (b.Answer == "allow-file") || b.Label == b.Answer {
			t.Errorf("runCommand button %+v: want its own label, and typing for Allow alone", b)
		}
	}
	if want := []string{"any-command", "deny", "never", "allow-file"}; !slices.Equal(order, want) {
		t.Fatalf("runCommand buttons = %v, want %v", order, want)
	}

	unpinnedQ := BuildQuestion(htmlfileapps.Question{
		ID:      "q-unp",
		Kind:    "appUnpinned",
		AppName: "Notes",
		Origin:  "mine",
		Answers: []string{"deny", "fix-scripts"},
		Fixes:   []htmlfileapps.ScriptFix{{Src: "https://example.com/a.js", Action: "copy", NoVersion: true}},
	}, "linux", 1, 1)
	checkQuestionCopy(t, "unpinned", unpinnedQ)
	if unpinnedQ.Buttons[1].Label != "Copy Into File" {
		t.Fatalf("unpinned fix button = %q, want Copy Into File", unpinnedQ.Buttons[1].Label)
	}
}

// TestQuestionStateArmingPhraseAndReturn guards QuestionState's safety rules:
// refusals work immediately, grant buttons require both the 0.7s arming
// generation AND (when Typed) exact uppercase "I UNDERSTAND", partial typed
// text is stripped on refusal/never so the host never rejects a refusal with
// ErrBadText, and PressReturn never returns a grant answer even after arming.
// Bugs that fail it: enabling grant buttons before Arm, letting SetTyped bypass
// !armed, accepting lowercase "i understand", ignoring stale generations after
// Disarm, sending typed text on "deny"/"never", or returning "allow" on Return.
func TestQuestionStateArmingPhraseAndReturn(t *testing.T) {
	q := BuildQuestion(htmlfileapps.Question{
		ID:       "q-typed",
		Revision: 1,
		Kind:     "appFullAccess",
		AppName:  "Tool",
		Typed:    true,
		Answers:  []string{"deny", "never", "allow"},
		CodeChange: &htmlfileapps.Change{
			Diff: []string{"+console.log(1)"},
		},
	}, "windows", 1, 1)
	s := NewQuestionState(q)

	// Refusals work at t=0; allow does not.
	if _, ok := s.CanSubmit("deny"); !ok {
		t.Fatal("deny disabled at start; refusals must work immediately")
	}
	if _, ok := s.CanSubmit("never"); !ok {
		t.Fatal("never disabled at start; never must work immediately")
	}
	if _, ok := s.CanSubmit("allow"); ok {
		t.Fatal("allow enabled before arming and typing")
	}

	// Term 1 false, Term 2 true: matching phrase alone while disarmed still blocks allow.
	s.SetTyped("I UNDERSTAND")
	if _, ok := s.CanSubmit("allow"); ok {
		t.Fatal("allow enabled with matching phrase before 0.7s arming timer")
	}

	// Refusing after typing in the phrase box sends empty text so confirm.Registry accepts it.
	if text, ok := s.CanSubmit("deny"); !ok || text != "" {
		t.Fatalf("deny with typed box = (%q, %v), want (\"\", true)", text, ok)
	}
	if text, ok := s.CanSubmit("never"); !ok || text != "" {
		t.Fatalf("never with typed box = (%q, %v), want (\"\", true)", text, ok)
	}

	// Stale generation from before Disarm must not arm.
	oldGen := s.Gen()
	curGen := s.Disarm()
	if s.Arm(oldGen) {
		t.Fatal("stale generation armed the question after Disarm")
	}
	if _, ok := s.CanSubmit("allow"); ok {
		t.Fatal("allow enabled after stale generation")
	}

	// Term 1 true, Term 2 false: armed with lowercase or wrong phrase still blocks allow.
	s.SetTyped("i understand")
	if !s.Arm(curGen) {
		t.Fatal("current generation failed to arm")
	}
	if _, ok := s.CanSubmit("allow"); ok {
		t.Fatal("allow enabled with lowercase phrase")
	}

	// Both terms true: armed + uppercase phrase (surrounding spaces trimmed) enables allow.
	if !s.SetTyped("  I UNDERSTAND\n") {
		t.Fatal("SetTyped with valid phrase did not report button state change")
	}
	if text, ok := s.CanSubmit("allow"); !ok || text != "  I UNDERSTAND\n" {
		t.Fatalf("CanSubmit(allow) = (%q, %v), want phrase and true", text, ok)
	}

	// Even when armed and typed, Return never grants on any focus target.
	for _, target := range []string{"", "button", "allow", "entry", "changes", "expander"} {
		ans, toggle, consume := s.PressReturn(target)
		if !consume {
			t.Fatalf("PressReturn(%q) did not consume Return", target)
		}
		if ans == "allow" || IsGrantAnswer(ans) {
			t.Fatalf("PressReturn(%q) returned grant answer %q", target, ans)
		}
		if target == "expander" && !toggle {
			t.Fatal("PressReturn(expander) did not toggle changes")
		}
		if target == "button" && ans != "deny" {
			t.Fatalf("PressReturn(button) = %q, want deny", ans)
		}
		if target == "entry" && ans != "" {
			t.Fatalf("PressReturn(entry) = %q, want empty (consumed without discarding typed phrase)", ans)
		}
	}
}

func sendQuestionFrame(r *rig, q htmlfileapps.Question) {
	r.t.Helper()
	raw, err := json.Marshal(q)
	if err != nil {
		r.t.Fatal(err)
	}
	r.w.heard(&hostLine{Frame: htmlfileapps.Frame{Type: "question", ID: q.ID, Data: raw}})
}

// TestWindowQuestionFlowQueueRevisionCloseAndFallback guards window's question
// controller: Hello advertises Questions unless Driver.Lacks("questions"),
// hidden menu-bar windows come forward and exit page fullscreen, queued
// questions advance one at a time with a fresh 0.7s delay per question, a
// Revision change or window activation disarms an already-armed question,
// question-close dismisses without sending a duplicate answer, and a driver
// that cannot show a dialog reports questions:false so the host falls back.
// Bugs that fail it: letting a queued question inherit the previous question's
// armed state, keeping armed=true across a Revision bump or focus activation,
// sending an answer frame on question-close, or dropping ShowQuestion=false.
func TestWindowQuestionFlowQueueRevisionCloseAndFallback(t *testing.T) {
	r := newRig(t)
	r.w.goos = "linux"
	r.launch()

	// Hide in menu bar first: an incoming question must bring the window back and exit fullscreen.
	r.w.b.powers.hiddenInMenuBar = true
	shownBefore := len(r.d.shown)

	q1 := htmlfileapps.Question{
		ID:       "q1",
		Revision: 1,
		Kind:     "appPower",
		AppName:  "Notes",
		Power:    "clipboard-read",
		Answers:  []string{"deny", "never", "allow"},
	}
	q2 := htmlfileapps.Question{
		ID:       "q2",
		Revision: 1,
		Kind:     "appPower",
		AppName:  "Notes",
		Power:    "ai",
		Answers:  []string{"deny", "never", "allow"},
	}
	sendQuestionFrame(r, q1)
	if len(r.d.shown) <= shownBefore || r.w.b.powers.hiddenInMenuBar {
		t.Fatal("hidden menu-bar window was not brought forward for a question")
	}
	sawExitFS := false
	for _, s := range r.d.evalScripts {
		if strings.Contains(s, "exitFullscreen") {
			sawExitFS = true
		}
	}
	if !sawExitFS {
		t.Fatal("window did not ask the page to exit fullscreen before showing a question")
	}
	if r.d.question == nil || r.d.question.ID != "q1" {
		t.Fatalf("active question = %+v, want q1", r.d.question)
	}

	// Queue q2 behind q1: q1 stays on screen with "1 of 2".
	sendQuestionFrame(r, q2)
	if r.d.question == nil || r.d.question.ID != "q1" || r.d.question.Counter != "1 of 2" {
		t.Fatalf("after queueing q2: active = %+v, want q1 with 1 of 2", r.d.question)
	}

	// Clicking allow before the 0.7s timer fires sends nothing.
	framesBefore := len(r.sent())
	r.d.onQuestionAnswer("allow", "")
	if len(r.sent()) != framesBefore {
		t.Fatalf("allow before arming sent frame %+v", r.last())
	}

	// Fire q1's 0.7s timer, then re-activate the dialog: re-activation must disarm again.
	r.d.fireTimers()
	r.d.onQuestionActive(true)
	r.d.onQuestionAnswer("allow", "")
	if len(r.sent()) != framesBefore {
		t.Fatalf("allow right after window activation sent frame %+v without waiting 0.7s", r.last())
	}

	// While the dialog is not the active window, grants stay disabled even after
	// the delay (bug: arming while inactive, so a click meant for another program
	// lands on Allow); activating it again waits 0.7 s once more.
	r.d.onQuestionActive(false)
	r.d.fireTimers()
	r.d.onQuestionAnswer("allow", "")
	if len(r.sent()) != framesBefore {
		t.Fatalf("allow while the dialog is inactive sent frame %+v", r.last())
	}
	r.d.onQuestionActive(true)
	r.d.onQuestionAnswer("allow", "")
	if len(r.sent()) != framesBefore {
		t.Fatalf("allow right after reactivation sent frame %+v without waiting 0.7s", r.last())
	}

	// Fire the re-armed timer and answer q1: answer goes out and q2 appears disarmed.
	r.d.fireTimers()
	r.d.onQuestionAnswer("allow", "")
	ansFrame := r.last()
	if ansFrame.Type != "answer" || ansFrame.ID != "q1" {
		t.Fatalf("last frame = %+v, want answer for q1", ansFrame)
	}
	var gotAns htmlfileapps.QuestionAnswer
	if err := json.Unmarshal(ansFrame.Data, &gotAns); err != nil || gotAns.Answer != "allow" || gotAns.Revision != 1 {
		t.Fatalf("answer payload = %+v (err %v), want allow rev 1", gotAns, err)
	}
	if r.d.question == nil || r.d.question.ID != "q2" || r.d.question.Counter != "" {
		t.Fatalf("next question = %+v, want q2 with empty counter", r.d.question)
	}

	// q2 must NOT inherit q1's armed state.
	framesBefore = len(r.sent())
	r.d.onQuestionAnswer("allow", "")
	if len(r.sent()) != framesBefore {
		t.Fatalf("queued q2 inherited q1's armed state and sent %+v", r.last())
	}

	// Arm q2, then bump q2's Revision to 2: q2 must disarm again and send Revision 2 once re-armed.
	r.d.fireTimers()
	q2Rev2 := q2
	q2Rev2.Revision = 2
	sendQuestionFrame(r, q2Rev2)
	r.d.onQuestionAnswer("allow", "")
	if len(r.sent()) != framesBefore {
		t.Fatalf("allow right after Revision bump sent %+v without re-arming", r.last())
	}

	// External close (answered in the dashboard) closes q2 with no answer frame.
	r.w.heard(&hostLine{Frame: htmlfileapps.Frame{Type: "question-close", ID: "q2"}})
	if r.d.question != nil || len(r.sent()) != framesBefore {
		t.Fatalf("question-close left question=%+v or sent extra frame (count %d vs %d)", r.d.question, len(r.sent()), framesBefore)
	}

	// Fallback when ShowQuestion fails: window reports questions:false so host opens dashboard.
	rFail := newRig(t)
	rFail.d.questionFail = true
	rFail.launch()
	sendQuestionFrame(rFail, q1)
	last := rFail.last()
	if last.Type != "questions" || last.OK {
		t.Fatalf("ShowQuestion failure frame = %+v, want {Type:questions OK:false}", last)
	}

	// Hello carries Questions:false when driver lacks questions, true otherwise.
	var helloLines []string
	dLack := newFake()
	dLack.lacks["questions"] = true
	var outBuf strings.Builder
	wLack := newWindow(htmlfileapps.NewID(), t.TempDir(), dLack, &link{r: bufio.NewReader(strings.NewReader("")), out: &outBuf}, nil)
	wLack.run("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	helloLines = append(helloLines, strings.TrimSpace(outBuf.String()))
	var hLack htmlfileapps.Hello
	if err := json.Unmarshal([]byte(helloLines[0]), &hLack); err != nil || hLack.Questions {
		t.Fatalf("Hello with Lacks(questions) = %+v (err %v), want Questions:false", hLack, err)
	}

	outBuf.Reset()
	dOK := newFake()
	wOK := newWindow(htmlfileapps.NewID(), t.TempDir(), dOK, &link{r: bufio.NewReader(strings.NewReader("")), out: &outBuf}, nil)
	wOK.run("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	var hOK htmlfileapps.Hello
	if err := json.Unmarshal([]byte(strings.TrimSpace(outBuf.String())), &hOK); err != nil || !hOK.Questions {
		t.Fatalf("Hello with native questions = %+v (err %v), want Questions:true", hOK, err)
	}
}

// TestCodeChangeShowsTheSitesTheNewCodeReaches guards the Windows and Linux
// code-change question: it lists each site the new code reaches, cleaned of
// bidi and zero-width characters, whether or not the host sent a code change.
// Bugs that fail it: the window not reading q.Addresses, not cleaning it, or
// leaving the line out when CodeChange is nil.
func TestCodeChangeShowsTheSitesTheNewCodeReaches(t *testing.T) {
	q := htmlfileapps.Question{
		Kind:      "appCodeChange",
		AppName:   "Budget Tracker",
		Addresses: []string{"https://api.example.com\u202e", "https://cdn.example.com"},
		CodeChange: &htmlfileapps.Change{
			Scripts: 1,
		},
	}
	out := BuildQuestion(q, "windows", 1, 1)
	want := "The new code also reaches: https://api.example.com, https://cdn.example.com"
	found := 0
	for _, line := range out.Lines {
		if line == want {
			found++
		}
	}
	if found != 1 {
		t.Fatalf("code-change lines = %q, want exactly one %q", out.Lines, want)
	}

	q.Answers = []string{"deny", "never", "allow"}
	out = BuildQuestion(q, "windows", 1, 1)
	for _, b := range out.Buttons {
		if b.Answer == "never" && b.Label == "Never for This App" {
			t.Fatalf("code-change question offers %q; a code change is never remembered as Never for This App", b.Label)
		}
	}

	q.Addresses = nil
	out = BuildQuestion(q, "windows", 1, 1)
	for _, line := range out.Lines {
		if strings.HasPrefix(line, "The new code also reaches") {
			t.Fatalf("no addresses, but the question says %q", line)
		}
	}

	q.Addresses = []string{"https://api.example.com"}
	q.CodeChange = nil
	out = BuildQuestion(q, "windows", 1, 1)
	want = "The new code also reaches: https://api.example.com"
	found = 0
	for _, line := range out.Lines {
		if line == want {
			found++
		}
	}
	if found != 1 {
		t.Fatalf("no code change, but the reach line is missing from %q", out.Lines)
	}

	long := "https://api.github.com." + strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + ".attacker.example"
	q.Addresses = []string{long}
	out = BuildQuestion(q, "windows", 1, 1)
	want = "The new code also reaches: " + long
	found = 0
	for _, line := range out.Lines {
		if line == want {
			found++
		}
	}
	if found != 1 {
		t.Fatalf("a long site was cut, hiding who owns it: %q", out.Lines)
	}
}

// TestReturnPressesNothingOnAPowerQuestion: Return answers only the dangerous
// questions. Bug that fails it: Return pressing Not Now on an ordinary power
// question, which refused the folder a person had just picked.
func TestReturnPressesNothingOnAPowerQuestion(t *testing.T) {
	power := BuildQuestion(htmlfileapps.Question{ID: "q-power", Revision: 1, Kind: "appPower", AppName: "Quick Capture", Answers: []string{"deny", "never", "allow"}}, "windows", 1, 1)
	if answer, _, consume := NewQuestionState(power).PressReturn("button"); answer != "" || !consume {
		t.Fatalf("Return on a power question = (%q, consume %v), want nothing pressed", answer, consume)
	}
	full := BuildQuestion(htmlfileapps.Question{ID: "q-full", Revision: 1, Kind: "appFullAccess", AppName: "Tool", Answers: []string{"deny", "never", "allow"}}, "windows", 1, 1)
	if answer, _, _ := NewQuestionState(full).PressReturn("button"); answer != full.CancelAnswer || answer == "" {
		t.Fatalf("Return on full access = %q, want the cautious answer %q", answer, full.CancelAnswer)
	}
}
