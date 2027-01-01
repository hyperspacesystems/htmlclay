package wv2win

import (
	"testing"

	"github.com/panphora/htmlclay/internal/appwindow/winapi"
)

// TestWin32QuestionLayoutCRLFAndKeyRouting guards wv2win's pure-Go dialog
// helpers: Win32ChangesText normalizes diff lines to CRLF for Win32 EDIT,
// ComputeQuestionLayout scales cleanly with DPI, expands for "Show what
// changed" without overlapping controls, widens when three COPY: button labels
// need more horizontal room, PlaceQuestionWindow clamps inside the screen work
// area, and DecideQuestionKey ensures VK_RETURN never grants while handling
// VK_ESCAPE, expander toggle, and phrase-box consumption.
// Bugs that fail it: joining diff lines with bare "\n", leaving Changes height
// 0 when expanded, letting buttons overlap or overflow ClientW, or letting
// VK_RETURN pass through to IsDialogMessageW on a focused grant button.
func TestWin32QuestionLayoutCRLFAndKeyRouting(t *testing.T) {
	gotText := Win32ChangesText([]string{"-old\nline", "+new\r\nline", " same"})
	wantText := "-old\r\nline\r\n+new\r\nline\r\n same"
	if gotText != wantText {
		t.Fatalf("Win32ChangesText = %q, want %q", gotText, wantText)
	}

	q := winapi.Question{
		ID:           "q1",
		Revision:     1,
		WindowTitle:  "COPY: Hyperclay Desktop",
		Counter:      "COPY: 1 of 2",
		Title:        "COPY: Allow Runner to run commands and change files on this PC?",
		Lines:        []string{"COPY: It is trying to run: git status", "COPY: Runner wasn't made on this PC."},
		ShowChanges:  "COPY: Show what changed",
		HideChanges:  "COPY: Hide changes",
		Changes:      []string{"-a()", "+b()"},
		TypedPrompt:  "COPY: Type I UNDERSTAND to confirm",
		TypedPhrase:  "I UNDERSTAND",
		CancelAnswer: "deny",
		Buttons: []winapi.QuestionButton{
			{Answer: "deny", Label: "COPY: Keep Limited", Role: winapi.QuestionRefuse, Enabled: true},
			{Answer: "never", Label: "COPY: Never for This App", Role: winapi.QuestionSecondary, Enabled: true},
			{Answer: "allow", Label: "COPY: Allow Full Access", Role: winapi.QuestionPrimary, Delayed: true, NeedsTyped: true},
		},
	}

	collapsed := ComputeQuestionLayout(q, 96, false, nil)
	expanded := ComputeQuestionLayout(q, 96, true, nil)
	hiDPI := ComputeQuestionLayout(q, 192, true, nil)

	if collapsed.Changes.H != 0 {
		t.Fatalf("collapsed Changes.H = %d, want 0", collapsed.Changes.H)
	}
	if expanded.Changes.H <= 0 || expanded.ClientH <= collapsed.ClientH {
		t.Fatalf("expanded layout (Changes.H=%d ClientH=%d) did not grow past collapsed ClientH=%d", expanded.Changes.H, expanded.ClientH, collapsed.ClientH)
	}
	if expanded.TypedPrompt.Y < expanded.Changes.Y+expanded.Changes.H {
		t.Fatalf("TypedPrompt.Y=%d overlaps Changes bottom=%d", expanded.TypedPrompt.Y, expanded.Changes.Y+expanded.Changes.H)
	}
	if expanded.Buttons[0].X < 0 || expanded.Buttons[2].X+expanded.Buttons[2].W > expanded.ClientW {
		t.Fatalf("buttons %+v overflow ClientW=%d", expanded.Buttons, expanded.ClientW)
	}
	for i := 1; i < len(expanded.Buttons); i++ {
		prev := expanded.Buttons[i-1]
		cur := expanded.Buttons[i]
		if cur.X <= prev.X+prev.W {
			t.Fatalf("button[%d] %+v overlaps button[%d] %+v", i, cur, i-1, prev)
		}
	}
	if hiDPI.ClientW != expanded.ClientW*2 || hiDPI.Changes.H != expanded.Changes.H*2 {
		t.Fatalf("192 DPI layout (%d, %d) did not double 96 DPI (%d, %d)", hiDPI.ClientW, hiDPI.Changes.H, expanded.ClientW, expanded.Changes.H)
	}

	x, y := PlaceQuestionWindow(500, 400, winapi.Rect{X: 1700, Y: 900, Width: 600, Height: 400}, winapi.Rect{X: 0, Y: 0, Width: 1920, Height: 1080}, true)
	if x < 0 || x+500 > 1920 || y < 0 || y+400 > 1080 {
		t.Fatalf("PlaceQuestionWindow = (%d, %d), want clamped within 1920x1080", x, y)
	}

	// An app on a second monitor (right of a 1920 px main one, taskbar at the
	// bottom) gets its dialog on that monitor's work area, and a dialog that grows
	// for "Show what changed" stays above the taskbar (bug: the main screen's
	// size used as the work area, with no clamp after the dialog grows).
	second := winapi.Rect{X: 1920, Y: 0, Width: 1920, Height: 1040}
	x, y = PlaceQuestionWindow(500, 400, winapi.Rect{X: 2400, Y: 100, Width: 900, Height: 700}, second, true)
	if x < 1920 || x+500 > 3840 || x != 2400+(900-500)/2 {
		t.Fatalf("PlaceQuestionWindow on second monitor = (%d, %d), want centered over the app at x 2600", x, y)
	}
	if cx, cy := ClampQuestionWindow(2600, 820, 500, 400, second); cx != 2600 || cy+400 > 1040 {
		t.Fatalf("ClampQuestionWindow after growing = (%d, %d), want bottom at or above 1040", cx, cy)
	}

	// VK_RETURN must never fall through unconsumed and must never grant.
	if out := DecideQuestionKey(0x0D, "allow", true, "deny", true); !out.Consume || !out.Cancel || out.ToggleChanges {
		t.Fatalf("VK_RETURN on allow = %+v, want Consume && Cancel", out)
	}
	if out := DecideQuestionKey(0x0D, "phrase", true, "deny", true); !out.Consume || out.Cancel || out.ToggleChanges {
		t.Fatalf("VK_RETURN in phrase box = %+v, want consumed without cancelling", out)
	}
	if out := DecideQuestionKey(0x0D, "toggle", true, "deny", true); !out.Consume || !out.ToggleChanges || out.Cancel {
		t.Fatalf("VK_RETURN on toggle = %+v, want ToggleChanges", out)
	}
	if out := DecideQuestionKey(0x1B, "phrase", true, "deny", true); !out.Consume || !out.Cancel {
		t.Fatalf("VK_ESCAPE = %+v, want Consume && Cancel", out)
	}
	if out := DecideQuestionKey(0x09, "phrase", true, "deny", true); out.Consume {
		t.Fatalf("VK_TAB = %+v, want unconsumed so IsDialogMessageW moves focus", out)
	}
	if got := DecideQuestionKey(0x0D, "button", false, "deny", false); got.Cancel || !got.Consume {
		t.Fatalf("Return on a question that is not dangerous = %+v, want consumed and nothing pressed", got)
	}
}

// Guards the question window at display scaling: when the frame Windows draws
// leaves a shorter client area than the layout needs (160% scaling cut the
// buttons in half in the Windows VM pass), the window grows by the shortfall.
// Fails when the size ignores the client area the window actually got.
func TestTheQuestionWindowGrowsToHoldItsLayout(t *testing.T) {
	if w, h, grow := GrowToHoldClient(780, 600, 749, 540, 749, 590); !grow || w != 780 || h != 650 {
		t.Fatalf("a client area 50 short = %d x %d (grow %v), want 780 x 650", w, h, grow)
	}
	if w, h, grow := GrowToHoldClient(780, 600, 749, 590, 749, 590); grow || w != 780 || h != 600 {
		t.Fatalf("a client area that fits = %d x %d (grow %v), want it unchanged", w, h, grow)
	}
}
