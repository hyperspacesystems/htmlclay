package htmlfileapps

import (
	"strconv"
	"strings"
)

// Accelerator is one key combination a page names, in Electron's spelling,
// which ClayJS documents: "CmdOrCtrl+Shift+J".
type Accelerator struct {
	Ctrl, Alt, Shift, Cmd bool
	Key                   string
}

// acceleratorKeys maps each key name a page may use, lowercased, to its
// canonical name.
var acceleratorKeys = func() map[string]string {
	m := map[string]string{
		"space": "Space", "return": "Return", "enter": "Return", "escape": "Escape", "esc": "Escape",
		"up": "Up", "down": "Down", "left": "Left", "right": "Right",
		"-": "-", "=": "=", "[": "[", "]": "]", ";": ";", "'": "'", ",": ",", ".": ".", "/": "/", "\\": "\\", "`": "`",
	}
	for c := 'a'; c <= 'z'; c++ {
		m[string(c)] = strings.ToUpper(string(c))
	}
	for c := '0'; c <= '9'; c++ {
		m[string(c)] = string(c)
	}
	for n := 1; n <= 12; n++ {
		m["f"+strconv.Itoa(n)] = "F" + strconv.Itoa(n)
	}
	return m
}()

var keySymbols = map[string]string{"Return": "↩", "Escape": "⎋", "Up": "↑", "Down": "↓", "Left": "←", "Right": "→"}

// ParseAccelerator reads a page's key combination: modifiers then one key,
// joined by "+", in any case. Each modifier may appear once.
func ParseAccelerator(text string) (Accelerator, bool) {
	text = strings.TrimSpace(text)
	if text == "" || len(text) > 64 {
		return Accelerator{}, false
	}
	var a Accelerator
	parts := strings.Split(text, "+")
	for i, part := range parts {
		p := strings.ToLower(strings.TrimSpace(part))
		if i == len(parts)-1 {
			key, ok := acceleratorKeys[p]
			if !ok {
				return Accelerator{}, false
			}
			a.Key = key
			break
		}
		var flag *bool
		switch p {
		case "cmd", "command", "cmdorctrl", "commandorcontrol", "meta", "super":
			flag = &a.Cmd
		case "ctrl", "control":
			flag = &a.Ctrl
		case "alt", "option":
			flag = &a.Alt
		case "shift":
			flag = &a.Shift
		default:
			return Accelerator{}, false
		}
		if *flag {
			return Accelerator{}, false
		}
		*flag = true
	}
	return a, true
}

// String is the combination in Mac symbols, in Apple's order (⌃⌥⇧⌘), such as
// "⇧⌘J". It is the grant scope, so one combination is one row however the
// page spelled it.
func (a Accelerator) String() string {
	var b strings.Builder
	if a.Ctrl {
		b.WriteString("⌃")
	}
	if a.Alt {
		b.WriteString("⌥")
	}
	if a.Shift {
		b.WriteString("⇧")
	}
	if a.Cmd {
		b.WriteString("⌘")
	}
	if s, ok := keySymbols[a.Key]; ok {
		b.WriteString(s)
	} else {
		b.WriteString(a.Key)
	}
	return b.String()
}

// GlobalAllowed reports whether a page may take this combination as a global
// shortcut on macOS: it needs ⌘, ⌃ or ⌥; ⌘ with one key and nothing else
// belongs to the app in front (⌘C, ⌘Tab, ⌘Space); and macOS keeps ⌘⌥⎋, ⇧⌘Q
// and ⌃⌘Q.
func (a Accelerator) GlobalAllowed() bool {
	if !a.Cmd && !a.Ctrl && !a.Alt {
		return false
	}
	if a.Cmd && !a.Ctrl && !a.Alt && !a.Shift {
		return false
	}
	switch {
	case a.Cmd && a.Alt && !a.Ctrl && !a.Shift && a.Key == "Escape",
		a.Cmd && a.Shift && !a.Ctrl && !a.Alt && a.Key == "Q",
		a.Cmd && a.Ctrl && !a.Alt && !a.Shift && a.Key == "Q":
		return false
	}
	return true
}

// GlobalAllowedOn is GlobalAllowed for goos. Outside the Mac, Cmd means Ctrl
// and Ctrl with one key is every app's own shortcut (Ctrl+C, Ctrl+S), so a
// shortcut for the whole desktop needs Ctrl with Alt or Shift, Alt with Shift,
// or (on Windows) Ctrl with a function key; and Ctrl+Alt with F1 to F12 stays
// the system's (it switches to a text console on Linux).
func (a Accelerator) GlobalAllowedOn(goos string) bool {
	if goos == "darwin" {
		return a.GlobalAllowed()
	}
	ctrl := a.Ctrl || a.Cmd
	isFn := len(a.Key) > 1 && a.Key[0] == 'F'
	if goos == "windows" && ctrl && !a.Alt && !a.Shift && isFn {
		return true
	}
	if !(ctrl && (a.Alt || a.Shift)) && !(a.Alt && a.Shift) {
		return false
	}
	return !(ctrl && a.Alt && isFn)
}

// MenuAllowed reports whether a page menu item may use this combination: it
// needs ⌘ or ⌃, so plain typing never fires it, and ⌘Q, ⌘W, ⌘H and ⌘M stay
// the window's own.
func (a Accelerator) MenuAllowed() bool {
	if !a.Cmd && !a.Ctrl {
		return false
	}
	if a.Cmd && !a.Ctrl && !a.Alt && !a.Shift && strings.Contains("QWHM", a.Key) && len(a.Key) == 1 {
		return false
	}
	return true
}

// MenuAllowedOn is MenuAllowed for goos. Outside the Mac, Cmd means Ctrl, so
// Ctrl+Q, Ctrl+W, Ctrl+H and Ctrl+M are refused along with Cmd+Q/W/H/M.
func (a Accelerator) MenuAllowedOn(goos string) bool {
	if goos == "darwin" {
		return a.MenuAllowed()
	}
	ctrl := a.Ctrl || a.Cmd
	if !ctrl {
		return false
	}
	if !a.Alt && !a.Shift && strings.Contains("QWHM", a.Key) && len(a.Key) == 1 {
		return false
	}
	return true
}

// SmallPowerKeys are the grant keys of milestone 5's smaller powers, which
// Settings lists with a Revoke button each.
var SmallPowerKeys = []string{"notifications", "clipboard", KeyClipboardRead, "shortcuts", "menu-bar", "always-on-top"}
