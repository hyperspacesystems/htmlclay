// Package wv2win is the Windows driver of one app window: WebView2 inside a
// Win32 window, with the menus, panels, tray icon and shortcuts Windows gives
// it. What it may show and do is decided by the controller in package
// appwindow, which checks first.
package wv2win

import (
	"crypto/subtle"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	stdutf16 "unicode/utf16"

	"github.com/panphora/htmlclay/internal/appwindow/winapi"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/pagename"
)

// RegisterHotKey modifiers.
const (
	ModAlt      uint32 = 0x0001
	ModControl  uint32 = 0x0002
	ModShift    uint32 = 0x0004
	ModWin      uint32 = 0x0008
	ModNoRepeat uint32 = 0x4000
)

// specialVK maps the keys that are not a letter, a digit or a function key to
// their virtual key code.
var specialVK = map[string]uint32{
	"Space":  0x20,
	"Return": 0x0D,
	"Escape": 0x1B,
	"Left":   0x25,
	"Up":     0x26,
	"Right":  0x27,
	"Down":   0x28,
	"-":      0xBD,
	"=":      0xBB,
	"[":      0xDB,
	"]":      0xDD,
	";":      0xBA,
	"'":      0xDE,
	",":      0xBC,
	".":      0xBE,
	"/":      0xBF,
	"\\":     0xDC,
	"`":      0xC0,
}

// ToWin32Shortcut converts an accelerator to RegisterHotKey's modifiers and
// virtual key code. A combination with no modifier is not a shortcut.
func ToWin32Shortcut(acc htmlfileapps.Accelerator) (mods uint32, vk uint32, ok bool) {
	if acc.Ctrl || acc.Cmd {
		mods |= ModControl
	}
	if acc.Alt {
		mods |= ModAlt
	}
	if acc.Shift {
		mods |= ModShift
	}
	if mods == 0 {
		return 0, 0, false
	}
	mods |= ModNoRepeat
	if len(acc.Key) == 1 {
		if ch := acc.Key[0]; (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') {
			return mods, uint32(ch), true
		}
	}
	if rest, isFunction := strings.CutPrefix(acc.Key, "F"); isFunction && rest != "" {
		n := 0
		digits := true
		for _, r := range rest {
			if r < '0' || r > '9' {
				digits = false
				break
			}
			n = n*10 + int(r-'0')
		}
		if digits && n >= 1 && n <= 12 {
			return mods, 0x70 + uint32(n-1), true
		}
	}
	if code, exists := specialVK[acc.Key]; exists {
		return mods, code, true
	}
	return 0, 0, false
}

// FormatWin32Label renders an accelerator the way a Windows menu shows it:
// Ctrl+Shift+J.
func FormatWin32Label(acc htmlfileapps.Accelerator) string {
	var parts []string
	if acc.Ctrl || acc.Cmd {
		parts = append(parts, "Ctrl")
	}
	if acc.Alt {
		parts = append(parts, "Alt")
	}
	if acc.Shift {
		parts = append(parts, "Shift")
	}
	parts = append(parts, acc.Key)
	return strings.Join(parts, "+")
}

// SameOriginOtherPath reports whether frameURI is another file of the app's own
// site: same scheme and host, a different path. Such a frame could reach the
// bridge as the app itself, because WebView2 reports a same-origin frame's
// message through its parent as the top document's, so its navigation is
// cancelled. about:blank, srcdoc, data: and blob: frames are made by the app's
// own code, and cross-origin frames cannot reach the bridge at all.
func SameOriginOtherPath(frameURI, appOrigin, docPath string) bool {
	low := strings.ToLower(strings.TrimSpace(frameURI))
	if low == "" || low == "about:blank" || low == "about:srcdoc" ||
		strings.HasPrefix(low, "data:") || strings.HasPrefix(low, "blob:") || strings.HasPrefix(low, "about:") {
		return false
	}
	frame, err := url.Parse(frameURI)
	if err != nil {
		return false
	}
	want := winapi.NormalizedOriginString(appOrigin)
	if want == "" || winapi.NormalizedOrigin(frame) != want {
		return false
	}
	return !winapi.MatchesDocumentPath(frame, docPath)
}

// MatchesMainFrame reports whether a response URI is the address the main frame
// started loading, ignoring the fragment: WebView2 reports subresources and
// iframes to the same event, and only the first matching answer is the page's.
func MatchesMainFrame(respURI, navURI string) bool {
	if respURI == "" || navURI == "" {
		return false
	}
	return withoutFragment(respURI) == withoutFragment(navURI)
}

// withoutFragment is raw without its #fragment.
func withoutFragment(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	u.Fragment = ""
	u.RawFragment = ""
	return u.String()
}

// MatchesAppDocument reports whether a message's source is the app's own HTML
// file (or a history.pushState sub-path under it) on the app's origin.
func MatchesAppDocument(sourceURI, appOrigin, docPath string) bool {
	return winapi.MatchesDocumentURL(sourceURI, appOrigin, docPath)
}

// CoreWebView2 permission constants used by PermissionRequested.
const (
	PermissionKindClipboardRead int32 = 6
	PermissionStateDeny         int32 = 2
)

// PermissionDecision denies engine clipboard reads unconditionally so clipboard
// reads go only through the bridge. Other permission kinds stay untouched.
func PermissionDecision(kind int32) (state int32, handled bool) {
	if kind == PermissionKindClipboardRead {
		return PermissionStateDeny, true
	}
	return 0, false
}

// DocumentScripts returns the scripts registered for every document in order:
// the WebRTC constructor removal script first when disableWebRTC is true, then
// the bridge script.
func DocumentScripts(bridge string, disableWebRTC bool) []string {
	if disableWebRTC {
		return []string{winapi.WebRTCDisableScript, bridge}
	}
	return []string{bridge}
}

// CookieSpec describes the host-only clay-window cookie set before the first load.
type CookieSpec struct {
	Name     string
	Value    string
	Domain   string
	Path     string
	HTTPOnly bool
}

// WindowCookieSpec builds the clay-window cookie for rawURL when windowKey is set.
func WindowCookieSpec(rawURL, windowKey string) (CookieSpec, bool) {
	if windowKey == "" {
		return CookieSpec{}, false
	}
	host := winapi.WindowCookieHost(rawURL)
	if host == "" {
		return CookieSpec{}, false
	}
	return CookieSpec{
		Name:     "clay-window",
		Value:    windowKey,
		Domain:   host,
		Path:     "/",
		HTTPOnly: true,
	}, true
}

// UnwrapBridgeMessage checks one webViewMessage JSON envelope against
// expectedSecret and returns the call id, the JSON call body and the shim's
// mark that a click or key press started the call. ClayJS sends the call as a
// JSON object ({id, power, method, args}), while shims may send a JSON string;
// both unwrap to the raw JSON object text bridge.go reads.
func UnwrapBridgeMessage(message, expectedSecret string) (call json.RawMessage, body string, user bool, ok bool) {
	if expectedSecret == "" {
		return nil, "", false, false
	}
	var envelope struct {
		Secret string          `json:"s"`
		Call   json.RawMessage `json:"c"`
		Body   json.RawMessage `json:"b"`
		User   bool            `json:"u"`
	}
	if json.Unmarshal([]byte(message), &envelope) != nil || len(envelope.Call) == 0 || len(envelope.Body) == 0 {
		return nil, "", false, false
	}
	if subtle.ConstantTimeCompare([]byte(envelope.Secret), []byte(expectedSecret)) != 1 {
		return nil, "", false, false
	}
	var str string
	if json.Unmarshal(envelope.Body, &str) == nil {
		if str == "" {
			return nil, "", false, false
		}
		return envelope.Call, str, envelope.User, true
	}
	trimmed := strings.TrimSpace(string(envelope.Body))
	if !strings.HasPrefix(trimmed, "{") {
		return nil, "", false, false
	}
	return envelope.Call, trimmed, envelope.User, true
}

// ParseRuntimeEvaluateResult reads what WebView2's CallDevToolsProtocolMethod
// answered for Runtime.evaluate and returns the value as JSON text. A script
// that returns nothing answers "null", so a caller always has valid JSON.
func ParseRuntimeEvaluateResult(out string) (string, error) {
	var reply struct {
		Result struct {
			Type  string          `json:"type"`
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception *struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(out), &reply); err != nil {
		return "", fmt.Errorf("wv2win: unreadable script answer: %w", err)
	}
	if reply.Error != nil {
		return "", errors.New("wv2win: " + reply.Error.Message)
	}
	if details := reply.ExceptionDetails; details != nil {
		text := details.Text
		if details.Exception != nil && details.Exception.Description != "" {
			text = details.Exception.Description
		}
		if text == "" {
			text = "the script threw"
		}
		return "", errors.New("wv2win: " + text)
	}
	if reply.Result.Type == "undefined" || len(reply.Result.Value) == 0 {
		return "null", nil
	}
	return string(reply.Result.Value), nil
}

// TaskDialogButton64 is one 64-bit Windows TASKDIALOG_BUTTON before 1-byte
// commctrl.h packing.
type TaskDialogButton64 struct {
	ID      int32
	TextPtr uint64
}

// TaskDialogSpec64 holds the fields this driver sets in 64-bit Windows
// TASKDIALOGCONFIG before 1-byte commctrl.h packing.
type TaskDialogSpec64 struct {
	Parent          uint64
	Flags           uint32
	WindowTitle     uint64
	MainInstruction uint64
	Content         uint64
	ButtonCount     uint32
	ButtonsPtr      uint64
	DefaultButton   int32
}

// PackTaskDialogButtons64 encodes TASKDIALOG_BUTTON entries under commctrl.h
// pshpack1 rules (12 bytes per entry on 64-bit Windows: int32 at 0, PCWSTR at 4).
func PackTaskDialogButtons64(buttons []TaskDialogButton64) []byte {
	buf := make([]byte, 12*len(buttons))
	for i, b := range buttons {
		off := i * 12
		binary.LittleEndian.PutUint32(buf[off:off+4], uint32(b.ID))
		binary.LittleEndian.PutUint64(buf[off+4:off+12], b.TextPtr)
	}
	return buf
}

// PackTaskDialogConfig64 encodes TASKDIALOGCONFIG under commctrl.h pshpack1
// rules (160 bytes on 64-bit Windows; natural Go struct alignment would pad it
// to 168 bytes and make TaskDialogIndirect fail with E_INVALIDARG).
func PackTaskDialogConfig64(s TaskDialogSpec64) [160]byte {
	var cfg [160]byte
	binary.LittleEndian.PutUint32(cfg[0:4], uint32(len(cfg)))
	binary.LittleEndian.PutUint64(cfg[4:12], s.Parent)
	binary.LittleEndian.PutUint32(cfg[20:24], s.Flags)
	binary.LittleEndian.PutUint64(cfg[28:36], s.WindowTitle)
	binary.LittleEndian.PutUint64(cfg[44:52], s.MainInstruction)
	binary.LittleEndian.PutUint64(cfg[52:60], s.Content)
	binary.LittleEndian.PutUint32(cfg[60:64], s.ButtonCount)
	binary.LittleEndian.PutUint64(cfg[64:72], s.ButtonsPtr)
	binary.LittleEndian.PutUint32(cfg[72:76], uint32(s.DefaultButton))
	return cfg
}

// EncodeUTF16Fixed writes text as NUL-terminated UTF-16 into dst without
// indexing by UTF-8 byte offset or splitting a surrogate pair at the boundary.
func EncodeUTF16Fixed(dst []uint16, text string) {
	if len(dst) == 0 {
		return
	}
	clear(dst)
	if text == "" || len(dst) == 1 {
		return
	}
	units := stdutf16.Encode([]rune(text))
	limit := len(dst) - 1
	if len(units) < limit {
		limit = len(units)
	}
	if limit > 0 && units[limit-1] >= 0xD800 && units[limit-1] <= 0xDBFF {
		limit--
	}
	copy(dst[:limit], units[:limit])
}

// FormatFileDialogSpec normalizes Pick extensions into a semicolon-joined
// COMDLG_FILTERSPEC pattern (such as "*.png;*.jpg") and the first extension
// without a dot for IFileDialog::SetDefaultExtension. An "html" locate panel
// with no explicit list defaults to Hyperclay Desktop's HTML file extensions.
func FormatFileDialogSpec(kind string, extensions []string) (pattern, defaultExt string) {
	list := extensions
	if kind == "html" && len(list) == 0 {
		list = pagename.Choosable()
	}
	var patterns []string
	seen := map[string]bool{}
	for _, raw := range list {
		clean := strings.TrimLeft(strings.TrimSpace(raw), "*.")
		clean = strings.ToLower(clean)
		if clean == "" || strings.ContainsAny(clean, ";/\\:*?\"<>|\x00 ") {
			continue
		}
		if seen[clean] {
			continue
		}
		seen[clean] = true
		if defaultExt == "" {
			defaultExt = clean
		}
		patterns = append(patterns, "*."+clean)
	}
	return strings.Join(patterns, ";"), defaultExt
}

// EscapeWin32MenuLabel doubles ampersands so Win32 AppendMenuW displays "&"
// literally instead of consuming it as a mnemonic underline prefix.
func EscapeWin32MenuLabel(label string) string {
	return strings.ReplaceAll(label, "&", "&&")
}

// WebView2 profile COM interface identifiers and vtable slot indices, counted
// from IUnknown (0, 1, 2) across each interface's full inheritance chain.
const (
	IIDEnvironment10              = "{EE0EB9DF-6F12-46CE-B53F-3F47B9C928E0}"
	IIDControllerCompletedHandler = "{6C4819F3-C9B7-4260-8127-C9F5BDE7F68C}"
	IIDCoreWebView2_13            = "{F75F09A8-667E-4983-88D6-C8773F315E84}"
	IIDCoreWebView2Profile8       = "{FBF70C2F-EB1F-4383-85A0-163E92044011}"

	SlotEnv10CreateControllerOptions     = 20
	SlotEnv10CreateControllerWithOptions = 21
	SlotControllerOptsGetProfileName     = 3
	SlotControllerOptsPutProfileName     = 4
	SlotGetProfile                       = 105
	SlotProfileGetName                   = 3
	SlotProfileGetPath                   = 5
	SlotProfile8Delete                   = 24
)

// ValidWebViewProfileName enforces Microsoft's ICoreWebView2ControllerOptions
// put_ProfileName rules: 1..64 ASCII characters from [a-zA-Z0-9#@$()+_~.- ],
// never ending in '.' or ' '.
func ValidWebViewProfileName(name string) bool {
	if len(name) == 0 || len(name) > 64 {
		return false
	}
	if last := name[len(name)-1]; last == '.' || last == ' ' {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			continue
		}
		switch c {
		case '#', '@', '$', '(', ')', '+', '-', '_', '~', '.', ' ':
			continue
		default:
			return false
		}
	}
	return true
}

// ProfileCOM abstracts the raw COM vtable operations used to create, inspect
// and delete a WebView2 profile so the exact IID and slot sequence is tested on
// every platform.
type ProfileCOM interface {
	QueryInterface(obj uintptr, iid string) (uintptr, bool)
	Release(obj uintptr)
	OutPtr(obj uintptr, slot int) (uintptr, bool)
	OutString(obj uintptr, slot int) (string, bool)
	PutString(obj uintptr, slot int, value string) bool
	Call(obj uintptr, slot int, args ...uintptr) bool
}

// CreateControllerWithProfile queries ICoreWebView2Environment10 on env,
// allocates ICoreWebView2ControllerOptions, sets ProfileName, and calls
// CreateCoreWebView2ControllerWithOptions with parentHWND passed by value.
// When the installed WebView2 runtime predates Environment10, needLegacyFallback
// is true so the caller opens the app's own isolated folder instead of sharing
// Default across apps.
func CreateControllerWithProfile(com ProfileCOM, env, parentHWND uintptr, profileName string, completedHandler uintptr) (started, needLegacyFallback bool) {
	if com == nil || env == 0 || completedHandler == 0 || !ValidWebViewProfileName(profileName) {
		return false, false
	}
	env10, ok := com.QueryInterface(env, IIDEnvironment10)
	if !ok || env10 == 0 {
		return false, true
	}
	defer com.Release(env10)
	opts, ok := com.OutPtr(env10, SlotEnv10CreateControllerOptions)
	if !ok || opts == 0 {
		return false, false
	}
	defer com.Release(opts)
	if !com.PutString(opts, SlotControllerOptsPutProfileName, profileName) {
		return false, false
	}
	if !com.Call(env10, SlotEnv10CreateControllerWithOptions, parentHWND, opts, completedHandler) {
		return false, false
	}
	return true, false
}

// ReadWebViewProfilePath queries ICoreWebView2_13 on wv, obtains its
// ICoreWebView2Profile at slot 105, and returns get_ProfilePath (slot 5).
func ReadWebViewProfilePath(com ProfileCOM, wv uintptr) string {
	if com == nil || wv == 0 {
		return ""
	}
	wv13, ok := com.QueryInterface(wv, IIDCoreWebView2_13)
	if !ok || wv13 == 0 {
		return ""
	}
	defer com.Release(wv13)
	profile, ok := com.OutPtr(wv13, SlotGetProfile)
	if !ok || profile == 0 {
		return ""
	}
	defer com.Release(profile)
	path, ok := com.OutString(profile, SlotProfileGetPath)
	if !ok {
		return ""
	}
	return path
}

// DeleteWebViewProfile queries ICoreWebView2_13 on wv, obtains its
// ICoreWebView2Profile (slot 105), queries ICoreWebView2Profile8 on that
// profile (never on wv itself), and calls Delete (slot 24).
func DeleteWebViewProfile(com ProfileCOM, wv uintptr) bool {
	if com == nil || wv == 0 {
		return false
	}
	wv13, ok := com.QueryInterface(wv, IIDCoreWebView2_13)
	if !ok || wv13 == 0 {
		return false
	}
	defer com.Release(wv13)
	profile, ok := com.OutPtr(wv13, SlotGetProfile)
	if !ok || profile == 0 {
		return false
	}
	defer com.Release(profile)
	profile8, ok := com.QueryInterface(profile, IIDCoreWebView2Profile8)
	if !ok || profile8 == 0 {
		return false
	}
	defer com.Release(profile8)
	return com.Call(profile8, SlotProfile8Delete)
}
