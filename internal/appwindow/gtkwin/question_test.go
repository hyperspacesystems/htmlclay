package gtkwin

import "testing"

// TestGTKQuestionKeyAndFocusRules guards gtkwin's pure-Go question keyboard and
// focus helpers: Escape cancels, Return/KP_Enter/ISO_Enter never propagate to
// an action button (triggering CancelAnswer instead, even when Allow has focus),
// Return inside GtkEntry or GtkTextView is consumed without cancelling, Return
// on GtkExpander's toggle header propagates so the diff opens and closes, and
// ordinary keys like Tab or Space propagate to GTK.
// Bugs that fail it: letting keyReturn or keyKPEnter propagate when a grant
// button is focused, treating GtkExpander's internal focus child as a button,
// or cancelling typed input when Return is pressed in GtkEntry.
func TestGTKQuestionKeyAndFocusRules(t *testing.T) {
	buttons := []uintptr{101, 102, 103}
	if got := classifyGTKQuestionFocus(200, 10, 200, 300, buttons, true); got != "entry" {
		t.Fatalf("entry focus = %q, want entry", got)
	}
	if got := classifyGTKQuestionFocus(300, 10, 200, 300, buttons, true); got != "changes" {
		t.Fatalf("textView focus = %q, want changes", got)
	}
	if got := classifyGTKQuestionFocus(103, 10, 200, 300, buttons, true); got != "button" {
		t.Fatalf("allow button focus = %q, want button", got)
	}
	if got := classifyGTKQuestionFocus(400, 10, 200, 300, buttons, true); got != "expander" {
		t.Fatalf("expander header focus = %q, want expander", got)
	}
	if got := classifyGTKQuestionFocus(400, 10, 200, 300, buttons, false); got != "button" {
		t.Fatalf("unknown focus without expander = %q, want button", got)
	}

	for _, enter := range []uint32{keyReturn, keyKPEnter, keyISOEnter} {
		if act := decideGTKQuestionKey(enter, "button", "deny", true); !act.Consume || !act.Cancel {
			t.Fatalf("enter %#x on button = %+v, want Consume && Cancel", enter, act)
		}
		if act := decideGTKQuestionKey(enter, "entry", "deny", true); !act.Consume || act.Cancel {
			t.Fatalf("enter %#x on entry = %+v, want consumed without cancel", enter, act)
		}
		if act := decideGTKQuestionKey(enter, "expander", "deny", true); act.Consume || act.Cancel {
			t.Fatalf("enter %#x on expander = %+v, want propagated to GtkExpander", enter, act)
		}
	}
	if act := decideGTKQuestionKey(keyEscapeVal, "entry", "deny", true); !act.Consume || !act.Cancel {
		t.Fatalf("Escape = %+v, want Consume && Cancel", act)
	}
	if act := decideGTKQuestionKey(' ', "button", "deny", true); act.Consume || act.Cancel {
		t.Fatalf("Space = %+v, want propagated so Space activates focused enabled button", act)
	}
	if got := decideGTKQuestionKey(keyReturn, "button", "deny", false); got.Cancel || !got.Consume {
		t.Fatalf("Return on a question that is not dangerous = %+v, want consumed and nothing pressed", got)
	}
	if got := joinGTKChangesText([]string{"-a", "+b"}); got != "-a\n+b" {
		t.Fatalf("joinGTKChangesText = %q, want -a\\n+b", got)
	}
}
