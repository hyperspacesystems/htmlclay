package gtkwin

import (
	"slices"
	"strings"
)

const (
	keyReturn    = 0xff0d
	keyKPEnter   = 0xff8d
	keyISOEnter  = 0xfe34
	keyEscapeVal = 0xff1b
)

type gtkQuestionKeyAction struct {
	Cancel  bool
	Consume bool
}

// classifyGTKQuestionFocus identifies which region of a GTK question window
// currently holds keyboard focus. Any focus inside the window that is neither
// the Window itself, the phrase Entry, the read-only TextView, nor an action
// Button belongs to the GtkExpander's header toggle when an expander is shown.
func classifyGTKQuestionFocus(focus, win, entry, textView uintptr, buttons []uintptr, hasExpander bool) string {
	switch {
	case focus != 0 && focus == entry:
		return "entry"
	case focus != 0 && focus == textView:
		return "changes"
	case focus == 0 || focus == win || slices.Contains(buttons, focus):
		return "button"
	case hasExpander:
		return "expander"
	default:
		return "button"
	}
}

// decideGTKQuestionKey handles Escape and Return in capture phase before child
// buttons see the key press: Escape cancels; Return propagates to GtkExpander's
// header toggle when focused, is consumed inside text controls without
// submitting, and cancels everywhere else on a dangerous question so Return
// never grants.
func decideGTKQuestionKey(keyval uint32, focusKind, cancelAnswer string, returnCancels bool) gtkQuestionKeyAction {
	switch keyval {
	case keyEscapeVal:
		return gtkQuestionKeyAction{Cancel: cancelAnswer != "", Consume: true}
	case keyReturn, keyKPEnter, keyISOEnter:
		switch focusKind {
		case "expander":
			return gtkQuestionKeyAction{Consume: false}
		case "entry", "changes":
			return gtkQuestionKeyAction{Consume: true}
		default:
			return gtkQuestionKeyAction{Cancel: returnCancels && cancelAnswer != "", Consume: true}
		}
	default:
		return gtkQuestionKeyAction{}
	}
}

func joinGTKChangesText(lines []string) string {
	return strings.Join(lines, "\n")
}
