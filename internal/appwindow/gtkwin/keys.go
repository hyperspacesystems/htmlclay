package gtkwin

import (
	"strings"

	"github.com/panphora/htmlclay/internal/appwindow/winapi"
	"github.com/panphora/htmlclay/internal/appwindow/xkeys"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// GDK modifier bits, the same on GTK 3 and GTK 4.
const (
	modShift = 1 << 0
	modLock  = 1 << 1
	modCtrl  = 1 << 2
	modAlt   = 1 << 3  // GDK_ALT_MASK on GTK 4, GDK_MOD1_MASK on GTK 3
	modMod4  = 1 << 6  // Super, as X11 reports it to GTK 3
	modSuper = 1 << 26 // GDK_SUPER_MASK
	modHyper = 1 << 27
	modMeta  = 1 << 28
)

// accel is a key combination as GDK reports it: modifier bits and the
// lower-case keysym.
type accel struct{ mods, key uint32 }

// accelOf reads a menu accelerator. Linux has no Command key, so Cmd and
// CmdOrCtrl are Ctrl, as every Linux app spells them. The label is GTK's
// accelerator text, which the menu shows beside the row.
func accelOf(text string) (accel, string, bool) {
	if text == "" {
		return accel{}, "", false
	}
	a, ok := htmlfileapps.ParseAccelerator(text)
	if !ok {
		return accel{}, "", false
	}
	sym, name, ok := xkeys.KeysymOf(a.Key)
	if !ok {
		return accel{}, "", false
	}
	k, label := accel{key: sym}, ""
	if a.Ctrl || a.Cmd {
		k.mods |= modCtrl
		label += "<Control>"
	}
	if a.Alt {
		k.mods |= modAlt
		label += "<Alt>"
	}
	if a.Shift {
		k.mods |= modShift
		label += "<Shift>"
	}
	return k, label + name, true
}

// unshifted is the key under each shifted symbol on a US keyboard. GDK
// reports the symbol a key typed ("plus" for Shift and =), and the accelerator
// names the key.
var unshifted = map[uint32]uint32{
	'+': '=', '_': '-', '{': '[', '}': ']', ':': ';', '"': '\'', '<': ',', '>': '.', '?': '/', '|': '\\', '~': '`',
	'!': '1', '@': '2', '#': '3', '$': '4', '%': '5', '^': '6', '&': '7', '*': '8', '(': '9', ')': '0',
}

// match finds the menu row a key press is. Every menu accelerator holds Ctrl
// (MenuAllowed), so plain typing never matches; Caps Lock and Num Lock are
// ignored, and Super, Hyper or Meta make it another key.
func match(accels map[accel]string, keyval, state uint32) (string, bool) {
	blocked := uint32(modMod4 | modSuper | modHyper | modMeta)
	if state&modAlt != 0 {
		blocked &^= modMeta
	}
	if state&modCtrl == 0 || state&blocked != 0 {
		return "", false
	}
	mods := state & (modShift | modCtrl | modAlt)
	key := keyval
	if key >= 'A' && key <= 'Z' {
		key += 'a' - 'A'
	}
	if id, ok := accels[accel{mods, key}]; ok {
		return id, true
	}
	if base, ok := unshifted[key]; ok && mods&modShift != 0 {
		id, ok := accels[accel{mods, base}]
		return id, ok
	}
	return "", false
}

// webScheme reports whether uri uses a scheme WebKit loads as a web resource.
func webScheme(uri string) bool {
	low := strings.ToLower(uri)
	for _, p := range []string{"http:", "https:", "about:", "data:", "blob:"} {
		if strings.HasPrefix(low, p) {
			return true
		}
	}
	return false
}

// actionMainFrame decides whether a WebKitGTK NAVIGATION_ACTION targets the
// main frame before any network request leaves. Sec-Fetch-Dest wins when
// present; otherwise non-web schemes and user link clicks outside named
// subframes are judged as main-frame navigations, and remaining loads are
// judged as subframe navigations (which still block same-origin siblings and
// unlisted origins in apps from elsewhere before the request leaves, while
// RESPONSE guards main-frame commits).
func actionMainFrame(uri, secFetchDest, frameName string, navType uint32, gesture bool) bool {
	switch strings.ToLower(strings.TrimSpace(secFetchDest)) {
	case "document":
		return true
	case "iframe", "frame", "embed", "object":
		return false
	}
	if !webScheme(uri) {
		return true
	}
	low := strings.ToLower(uri)
	if strings.HasPrefix(low, "about:srcdoc") || strings.HasPrefix(low, "data:") || strings.HasPrefix(low, "blob:") {
		return frameName == "_top"
	}
	if frameName != "" && frameName != "_self" && frameName != "_top" && frameName != "_parent" {
		return false
	}
	if gesture && (navType == 0 || navType == 1) {
		return true
	}
	return false
}

// isClipboardPermissionRequest reports whether a GObject type name is
// WebKitGTK's clipboard read permission request (WebKitGTK 2.42+).
func isClipboardPermissionRequest(typeName string) bool {
	return typeName == "WebKitClipboardPermissionRequest"
}

type gtkCookieSpec struct {
	Name     string
	Value    string
	Domain   string
	Path     string
	MaxAge   int32
	HTTPOnly bool
}

func windowCookieSpec(rawURL, windowKey string) (gtkCookieSpec, bool) {
	if windowKey == "" {
		return gtkCookieSpec{}, false
	}
	host := winapi.WindowCookieHost(rawURL)
	if host == "" {
		return gtkCookieSpec{}, false
	}
	return gtkCookieSpec{
		Name:     "clay-window",
		Value:    windowKey,
		Domain:   host,
		Path:     "/",
		MaxAge:   -1,
		HTTPOnly: true,
	}, true
}
