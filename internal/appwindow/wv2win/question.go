package wv2win

import (
	"strings"
	"unicode/utf8"

	"github.com/panphora/htmlclay/internal/appwindow/winapi"
)

// QuestionControlRect is one child control's pixel rectangle inside the
// question dialog's client area.
type QuestionControlRect struct {
	X, Y, W, H int32
}

// QuestionLayout holds the DPI-scaled positions of every control in a Windows
// native question dialog.
type QuestionLayout struct {
	ClientW, ClientH int32
	Counter          QuestionControlRect
	Title            QuestionControlRect
	Lines            []QuestionControlRect
	Toggle           QuestionControlRect
	Changes          QuestionControlRect
	TypedPrompt      QuestionControlRect
	TypedEdit        QuestionControlRect
	Buttons          []QuestionControlRect
}

// QuestionKeyOutcome is what pressing one virtual key inside the question
// dialog does before IsDialogMessageW sees the message.
type QuestionKeyOutcome struct {
	Cancel        bool
	ToggleChanges bool
	Consume       bool
}

// Win32ChangesText joins diff or code lines with CRLF ("\r\n"), as Win32
// multiline EDIT controls require to break lines.
func Win32ChangesText(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	norm := make([]string, len(lines))
	for i, line := range lines {
		s := strings.ReplaceAll(line, "\r\n", "\n")
		s = strings.ReplaceAll(s, "\r", "\n")
		norm[i] = strings.ReplaceAll(s, "\n", "\r\n")
	}
	return strings.Join(norm, "\r\n")
}

// DecideQuestionKey routes Escape and Return before Win32's dialog navigation:
// Escape cancels when CancelAnswer is set; Return toggles the changes button
// when focused, is consumed inside text fields so typing never discards or
// submits, and triggers CancelAnswer everywhere else on a dangerous question
// (never a grant button).
func DecideQuestionKey(vk uintptr, focusKind string, hasChanges bool, cancelAnswer string, returnCancels bool) QuestionKeyOutcome {
	const (
		keyReturn = 0x0D
		keyEscape = 0x1B
	)
	switch vk {
	case keyEscape:
		return QuestionKeyOutcome{Cancel: cancelAnswer != "", Consume: true}
	case keyReturn:
		switch focusKind {
		case "toggle":
			return QuestionKeyOutcome{ToggleChanges: hasChanges, Consume: true}
		case "phrase", "changes":
			return QuestionKeyOutcome{Consume: true}
		default:
			return QuestionKeyOutcome{Cancel: returnCancels && cancelAnswer != "", Consume: true}
		}
	default:
		return QuestionKeyOutcome{}
	}
}

// ComputeQuestionLayout places a question dialog's controls in physical pixels
// at dpi. When measure is nil (for unit tests without GDI), line heights are
// estimated from rune length and DPI.
func ComputeQuestionLayout(q winapi.Question, dpi uint32, expanded bool, measure func(text string, width int32, bold bool) int32) QuestionLayout {
	if dpi == 0 {
		dpi = 96
	}
	scale := func(v int32) int32 { return int32(int64(v) * int64(dpi) / 96) }

	clientW := scale(468)
	pad := scale(20)
	contentW := clientW - 2*pad

	measureBlock := func(text string, width int32, bold bool) int32 {
		if text == "" {
			return 0
		}
		if measure != nil {
			if h := measure(text, width, bold); h > 0 {
				return h
			}
		}
		charsPerLine := int(max(width/max(scale(7), 1), 24))
		lines := int32(0)
		for _, para := range strings.Split(text, "\n") {
			n := utf8.RuneCountInString(para)
			rows := int32((n + charsPerLine - 1) / charsPerLine)
			if rows < 1 {
				rows = 1
			}
			lines += rows
		}
		lineH := scale(19)
		if bold {
			lineH = scale(22)
		}
		return lines*lineH + scale(2)
	}

	var out QuestionLayout
	out.ClientW = clientW
	y := pad

	if q.Counter != "" {
		h := measureBlock(q.Counter, contentW, false)
		out.Counter = QuestionControlRect{X: pad, Y: y, W: contentW, H: h}
		y += h + scale(6)
	}

	titleH := measureBlock(q.Title, contentW, true)
	out.Title = QuestionControlRect{X: pad, Y: y, W: contentW, H: titleH}
	y += titleH + scale(10)

	out.Lines = make([]QuestionControlRect, len(q.Lines))
	for i, line := range q.Lines {
		lh := measureBlock(line, contentW, false)
		out.Lines[i] = QuestionControlRect{X: pad, Y: y, W: contentW, H: lh}
		y += lh + scale(8)
	}

	if len(q.Changes) > 0 {
		y += scale(4)
		toggleLabel := q.ShowChanges
		if expanded && q.HideChanges != "" {
			toggleLabel = q.HideChanges
		}
		toggleW := min(max(int32(utf8.RuneCountInString(toggleLabel))*scale(8)+scale(24), scale(150)), contentW)
		toggleH := scale(28)
		out.Toggle = QuestionControlRect{X: pad, Y: y, W: toggleW, H: toggleH}
		y += toggleH + scale(8)
		if expanded {
			changesH := scale(180)
			out.Changes = QuestionControlRect{X: pad, Y: y, W: contentW, H: changesH}
			y += changesH + scale(10)
		}
	}

	if q.TypedPrompt != "" {
		y += scale(4)
		promptH := measureBlock(q.TypedPrompt, contentW, false)
		out.TypedPrompt = QuestionControlRect{X: pad, Y: y, W: contentW, H: promptH}
		y += promptH + scale(6)
		editH := scale(28)
		out.TypedEdit = QuestionControlRect{X: pad, Y: y, W: contentW, H: editH}
		y += editH + scale(10)
	}

	y += scale(8)
	btnH := scale(30)
	gap := scale(8)
	out.Buttons = make([]QuestionControlRect, len(q.Buttons))
	widths := make([]int32, len(q.Buttons))
	var totalBtnW int32
	for i, b := range q.Buttons {
		w := max(int32(utf8.RuneCountInString(b.Label))*scale(8)+scale(24), scale(88))
		if w > contentW {
			w = contentW
		}
		widths[i] = w
		totalBtnW += w
		if i > 0 {
			totalBtnW += gap
		}
	}
	if totalBtnW > contentW && len(q.Buttons) > 0 {
		// Widen the dialog cleanly if three long labels exceed 468px.
		extra := totalBtnW - contentW
		clientW += extra
		contentW += extra
		out.ClientW = clientW
		out.Title.W = contentW
		if out.Counter.W > 0 {
			out.Counter.W = contentW
		}
		for i := range out.Lines {
			out.Lines[i].W = contentW
		}
		if out.Changes.W > 0 {
			out.Changes.W = contentW
		}
		if out.TypedPrompt.W > 0 {
			out.TypedPrompt.W = contentW
			out.TypedEdit.W = contentW
		}
	}

	x := clientW - pad
	for i := len(q.Buttons) - 1; i >= 0; i-- {
		x -= widths[i]
		out.Buttons[i] = QuestionControlRect{X: x, Y: y, W: widths[i], H: btnH}
		x -= gap
	}
	if len(q.Buttons) > 0 {
		y += btnH
	}
	out.ClientH = y + pad
	return out
}

// PlaceQuestionWindow positions an outer window of size (winW, winH) centered
// horizontally on owner (near its upper third, overlapping the title area) and
// clamped inside workArea.
func PlaceQuestionWindow(winW, winH int32, owner, workArea winapi.Rect, hasOwner bool) (x, y int32) {
	waLeft := int32(workArea.X)
	waTop := int32(workArea.Y)

	if hasOwner && owner.Width > 0 && owner.Height > 0 {
		x = int32(owner.X) + (int32(owner.Width)-winW)/2
		y = int32(owner.Y) + max((int32(owner.Height)-winH)/4, 8)
	} else if workArea.Width > 0 && workArea.Height > 0 {
		x = waLeft + (int32(workArea.Width)-winW)/2
		y = waTop + (int32(workArea.Height)-winH)/3
	}

	return ClampQuestionWindow(x, y, winW, winH, workArea)
}

// ClampQuestionWindow keeps an outer window of size (winW, winH) at (x, y)
// inside workArea, so its buttons never sit under the taskbar or off screen.
func ClampQuestionWindow(x, y, winW, winH int32, workArea winapi.Rect) (int32, int32) {
	waLeft := int32(workArea.X)
	waTop := int32(workArea.Y)
	waRight := waLeft + int32(workArea.Width)
	waBottom := waTop + int32(workArea.Height)
	if workArea.Width > 0 && workArea.Height > 0 {
		if x+winW > waRight {
			x = waRight - winW
		}
		if x < waLeft {
			x = waLeft
		}
		if y+winH > waBottom {
			y = waBottom - winH
		}
		if y < waTop {
			y = waTop
		}
	}
	return x, y
}

// GrowToHoldClient is the window size whose client area holds wantW by wantH,
// given the window's size now and the client area it got. grow is false when
// the client area already holds the layout.
func GrowToHoldClient(winW, winH, clientW, clientH, wantW, wantH int32) (w, h int32, grow bool) {
	w, h = winW+max(wantW-clientW, 0), winH+max(wantH-clientH, 0)
	return w, h, w != winW || h != winH
}
