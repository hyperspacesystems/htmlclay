package wv2win

import (
	"encoding/binary"
	"strings"
	"testing"
	stdutf16 "unicode/utf16"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

func accel(t *testing.T, text string) htmlfileapps.Accelerator {
	t.Helper()
	a, ok := htmlfileapps.ParseAccelerator(text)
	if !ok {
		t.Fatalf("ParseAccelerator(%q) failed", text)
	}
	return a
}

// TestToWin32Shortcut: an accelerator becomes a RegisterHotKey combination.
// Bug that fails it: dropping MOD_NOREPEAT, so holding a shortcut fires it again
// and again, or mapping Command to the Windows key instead of Control.
func TestToWin32Shortcut(t *testing.T) {
	cases := []struct {
		text  string
		mods  uint32
		vk    uint32
		works bool
	}{
		{"CmdOrCtrl+Shift+J", ModControl | ModShift | ModNoRepeat, 'J', true},
		{"Ctrl+Alt+Space", ModControl | ModAlt | ModNoRepeat, 0x20, true},
		{"Alt+F4", ModAlt | ModNoRepeat, 0x73, true},
		{"CmdOrCtrl+F12", ModControl | ModNoRepeat, 0x7B, true},
		{"Ctrl+Return", ModControl | ModNoRepeat, 0x0D, true},
		{"Ctrl+/", ModControl | ModNoRepeat, 0xBF, true},
		{"F5", 0, 0, false},
		{"Shift+A", ModShift | ModNoRepeat, 'A', true},
	}
	for _, c := range cases {
		mods, vk, ok := ToWin32Shortcut(accel(t, c.text))
		if ok != c.works || (ok && (mods != c.mods || vk != c.vk)) {
			t.Errorf("ToWin32Shortcut(%q) = %#x, %#x, %v; want %#x, %#x, %v", c.text, mods, vk, ok, c.mods, c.vk, c.works)
		}
	}
}

// TestFormatWin32Label: a menu shows Windows' key names, never ⌘.
func TestFormatWin32Label(t *testing.T) {
	cases := map[string]string{
		"CmdOrCtrl+Shift+J": "Ctrl+Shift+J",
		"CmdOrCtrl+=":       "Ctrl+=",
		"Alt+Escape":        "Alt+Escape",
		"F5":                "F5",
	}
	for text, want := range cases {
		if got := FormatWin32Label(accel(t, text)); got != want {
			t.Errorf("FormatWin32Label(%q) = %q, want %q", text, got, want)
		}
	}
}

// TestSameOriginOtherPath: another file of the app's own site is refused as a
// frame, because WebView2 would report its bridge calls as the app's own.
// Bug that fails it: returning false for every frame, so a sibling page of the
// app's folder runs with the app's powers.
func TestSameOriginOtherPath(t *testing.T) {
	const origin = "http://127.0.0.1:41234"
	const doc = "/app.html"
	refused := []string{
		"http://127.0.0.1:41234/other.html",
		"http://127.0.0.1:41234/sub/app.html",
		"http://127.0.0.1:41234/",
		"http://127.0.0.1:41234/app.html2",
		"http://127.0.0.1:41234/app.html/%2e%2e/other.html",
		"http://127.0.0.1:41234/other.html/..%2fapp.html",
	}
	for _, uri := range refused {
		if !SameOriginOtherPath(uri, origin, doc) {
			t.Errorf("SameOriginOtherPath(%q) = false, want true", uri)
		}
	}
	allowed := []string{
		"http://127.0.0.1:41234/app.html",
		"http://127.0.0.1:41234/app.html#x",
		"http://127.0.0.1:41234/app.html?frame=1",
		"http://127.0.0.1:41234/app.html/today",
		"about:blank",
		"about:srcdoc",
		"data:text/html,hi",
		"blob:http://127.0.0.1:41234/abc",
		"http://localhost:41234/other.html",
		"https://127.0.0.1:41234/other.html",
		"http://127.0.0.1:41235/other.html",
		"",
	}
	for _, uri := range allowed {
		if SameOriginOtherPath(uri, origin, doc) {
			t.Errorf("SameOriginOtherPath(%q) = true, want false", uri)
		}
	}
}

// TestMatchesMainFrame: a response belongs to the main frame only when its
// address is the one the frame started loading, so a favicon's 404 or an
// iframe's document never answers for the page.
func TestMatchesMainFrame(t *testing.T) {
	cases := []struct {
		resp, nav string
		want      bool
	}{
		{"http://127.0.0.1:41234/app.html", "http://127.0.0.1:41234/app.html", true},
		{"http://127.0.0.1:41234/app.html#x", "http://127.0.0.1:41234/app.html", true},
		{"http://127.0.0.1:41234/app.html?v=2", "http://127.0.0.1:41234/app.html", false},
		{"http://127.0.0.1:41234/favicon.ico", "http://127.0.0.1:41234/app.html", false},
		{"", "http://127.0.0.1:41234/app.html", false},
		{"http://127.0.0.1:41234/app.html", "", false},
	}
	for _, c := range cases {
		if got := MatchesMainFrame(c.resp, c.nav); got != c.want {
			t.Errorf("MatchesMainFrame(%q, %q) = %v, want %v", c.resp, c.nav, got, c.want)
		}
	}
}

// TestMatchesAppDocument: a message counts only from the app's own HTML file,
// which is applied to every message the web view reports.
func TestMatchesAppDocument(t *testing.T) {
	const origin = "http://127.0.0.1:41234"
	const doc = "/app.html"
	cases := []struct {
		source string
		want   bool
	}{
		{"http://127.0.0.1:41234/app.html", true},
		{"http://127.0.0.1:41234/app.html?b=2#x", true},
		{"HTTP://127.0.0.1:41234/app.html", true},
		{"http://127.0.0.1:41234/app.html/today?x=1", true},
		{"http://127.0.0.1:41234/app.html2", false},
		{"http://127.0.0.1:41234/app.html/%2e%2e/other.html", false},
		{"http://127.0.0.1:41234/other.html", false},
		{"http://localhost:41234/app.html", false},
		{"https://127.0.0.1:41234/app.html", false},
		{"about:blank", false},
		{"", false},
	}
	for _, c := range cases {
		if got := MatchesAppDocument(c.source, origin, doc); got != c.want {
			t.Errorf("MatchesAppDocument(%q) = %v, want %v", c.source, got, c.want)
		}
	}
}

// TestParseRuntimeEvaluateResult: the driver's Eval answers with the script's
// JSON value, "null" when it returned nothing, and an error when it threw.
// Bug that fails it: reading the DevTools envelope without unwrapping it, so
// every Eval answers with the whole reply object.
// TestUnwrapBridgeMessage: ClayJS passes a JavaScript object ({id, power,
// method, args}) to window.webkit.messageHandlers.clay.postMessage, so the
// envelope's "b" field is a JSON object rather than a double-encoded string.
// Bug that fails it: json.Unmarshal(envelope.Body, &body) into a Go string,
// which silently drops every ClayJS bridge call and leaves clay.use hanging.
func TestUnwrapBridgeMessage(t *testing.T) {
	secret := "0123456789abcdef0123456789abcdef"
	msg := `{"s":"` + secret + `","c":7,"b":{"id":"1","power":"app","method":"use","args":{}}}`
	call, body, ok := UnwrapBridgeMessage(msg, secret)
	if !ok || string(call) != "7" || body != `{"id":"1","power":"app","method":"use","args":{}}` {
		t.Fatalf("UnwrapBridgeMessage(object) = (%s, %q, %v)", call, body, ok)
	}
	if _, _, ok := UnwrapBridgeMessage(`{"s":"wrong","c":7,"b":{"id":"1"}}`, secret); ok {
		t.Fatal("accepted wrong secret")
	}
	if _, _, ok := UnwrapBridgeMessage(`{"s":"`+secret+`","c":7,"b":123}`, secret); ok {
		t.Fatal("accepted non-object non-string body")
	}
}

func TestParseRuntimeEvaluateResult(t *testing.T) {
	ok := map[string]string{
		`{"result":{"type":"boolean","value":true}}`:       "true",
		`{"result":{"type":"string","value":"hello"}}`:     `"hello"`,
		`{"result":{"type":"number","value":42}}`:          "42",
		`{"result":{"type":"undefined"}}`:                  "null",
		`{"result":{"type":"object","value":{"ok":true}}}`: `{"ok":true}`,
	}
	for out, want := range ok {
		got, err := ParseRuntimeEvaluateResult(out)
		if err != nil || got != want {
			t.Errorf("ParseRuntimeEvaluateResult(%s) = %q, %v; want %q", out, got, err, want)
		}
	}
	broken := []string{
		`{"result":{"type":"object"},"exceptionDetails":{"text":"Uncaught","exception":{"description":"Error: boom"}}}`,
		`{"error":{"code":-32602,"message":"bad params"}}`,
		`not json`,
	}
	for _, out := range broken {
		if _, err := ParseRuntimeEvaluateResult(out); err == nil {
			t.Errorf("ParseRuntimeEvaluateResult(%q) gave no error", out)
		}
	}
}

// TestPackTaskDialog64: TaskDialogIndirect on 64-bit Windows reads 1-byte
// packed structs from commctrl.h (12-byte buttons and a 160-byte config).
// Bug that fails it: natural 8-byte pointer alignment, which puts hwndParent at
// offset 8 and grows TASKDIALOGCONFIG to 168 bytes so TaskDialogIndirect fails
// with E_INVALIDARG and drops every button label past the first two.
func TestPackTaskDialog64(t *testing.T) {
	btns := PackTaskDialogButtons64([]TaskDialogButton64{
		{ID: 100, TextPtr: 0x1122334455667788},
		{ID: 101, TextPtr: 0x99aabbccddeeff00},
	})
	if len(btns) != 24 {
		t.Fatalf("len(btns) = %d, want 24", len(btns))
	}
	if got := binary.LittleEndian.Uint32(btns[0:4]); got != 100 {
		t.Fatalf("button[0].id = %d, want 100", got)
	}
	if got := binary.LittleEndian.Uint64(btns[4:12]); got != 0x1122334455667788 {
		t.Fatalf("button[0].text = %#x, want 0x1122334455667788", got)
	}
	if got := binary.LittleEndian.Uint32(btns[12:16]); got != 101 {
		t.Fatalf("button[1].id = %d, want 101", got)
	}
	if got := binary.LittleEndian.Uint64(btns[16:24]); got != 0x99aabbccddeeff00 {
		t.Fatalf("button[1].text = %#x, want 0x99aabbccddeeff00", got)
	}

	cfg := PackTaskDialogConfig64(TaskDialogSpec64{
		Parent:          0x1001,
		Flags:           0x01001008,
		WindowTitle:     0x2002,
		MainInstruction: 0x3003,
		Content:         0x4004,
		ButtonCount:     2,
		ButtonsPtr:      0x5005,
		DefaultButton:   100,
	})
	if got := binary.LittleEndian.Uint32(cfg[0:4]); got != 160 {
		t.Fatalf("cbSize = %d, want 160", got)
	}
	if got := binary.LittleEndian.Uint64(cfg[4:12]); got != 0x1001 {
		t.Fatalf("hwndParent = %#x, want 0x1001", got)
	}
	if got := binary.LittleEndian.Uint32(cfg[20:24]); got != 0x01001008 {
		t.Fatalf("dwFlags = %#x, want 0x01001008", got)
	}
	if got := binary.LittleEndian.Uint64(cfg[28:36]); got != 0x2002 {
		t.Fatalf("pszWindowTitle = %#x, want 0x2002", got)
	}
	if got := binary.LittleEndian.Uint64(cfg[44:52]); got != 0x3003 {
		t.Fatalf("pszMainInstruction = %#x, want 0x3003", got)
	}
	if got := binary.LittleEndian.Uint64(cfg[52:60]); got != 0x4004 {
		t.Fatalf("pszContent = %#x, want 0x4004", got)
	}
	if got := binary.LittleEndian.Uint32(cfg[60:64]); got != 2 {
		t.Fatalf("cButtons = %d, want 2", got)
	}
	if got := binary.LittleEndian.Uint64(cfg[64:72]); got != 0x5005 {
		t.Fatalf("pButtons = %#x, want 0x5005", got)
	}
	if got := binary.LittleEndian.Uint32(cfg[72:76]); got != 100 {
		t.Fatalf("nDefaultButton = %d, want 100", got)
	}
}

func decodeUTF16Z(buf []uint16) string {
	end := 0
	for end < len(buf) && buf[end] != 0 {
		end++
	}
	return string(stdutf16.Decode(buf[:end]))
}

// TestEncodeUTF16Fixed: tray tooltips and notification balloons preserve
// accented, CJK and supplementary characters without cutting off after the
// first multi-byte UTF-8 rune or leaving an unpaired high surrogate.
// Bug that fails it: indexing dst by range byte offset i, which leaves a 0 word
// right after "é" or "日" and truncates the string.
func TestEncodeUTF16Fixed(t *testing.T) {
	var buf [64]uint16
	for _, want := range []string{"Café opened your notes", "日記 saved", "Launch 🚀 ready"} {
		EncodeUTF16Fixed(buf[:], want)
		if got := decodeUTF16Z(buf[:]); got != want {
			t.Fatalf("EncodeUTF16Fixed(%q) decoded as %q", want, got)
		}
	}
	// Boundary check: buffer of 3 uint16s (2 code units + NUL) cannot hold a
	// 1-unit ASCII char plus a 2-unit surrogate pair, so it drops the whole pair.
	var tiny [3]uint16
	EncodeUTF16Fixed(tiny[:], "A🚀")
	if got := decodeUTF16Z(tiny[:]); got != "A" {
		t.Fatalf("surrogate boundary = %q, want %q", got, "A")
	}
}

// TestFormatFileDialogSpec: leading dots are stripped instead of producing
// "*..json", multiple extensions join with ";" in one filter, and an HTML
// locate dialog defaults to HTML extensions.
func TestFormatFileDialogSpec(t *testing.T) {
	pat, def := FormatFileDialogSpec("file", []string{".json", "*.JSON", "png"})
	if pat != "*.json;*.png" || def != "json" {
		t.Fatalf("FormatFileDialogSpec(file) = %q, %q; want *.json;*.png, json", pat, def)
	}
	pat, def = FormatFileDialogSpec("html", nil)
	if pat != "*.htmlclay;*.html;*.htm" || def != "htmlclay" {
		t.Fatalf("FormatFileDialogSpec(html) = %q, %q", pat, def)
	}
	if got := EscapeWin32MenuLabel("Focus & Timer"); got != "Focus && Timer" {
		t.Fatalf("EscapeWin32MenuLabel = %q, want Focus && Timer", got)
	}
}

// TestDocumentScriptsAndClipboardAndWindowCookie: WebRTC constructor deletion
// runs only when DisableWebRTC is true (before the bridge script), engine
// clipboard reads are denied while other permission kinds are left untouched,
// and clay-window is built as a host-only HttpOnly cookie at "/" only when
// WindowKey is set. Bugs that fail it: adding the WebRTC script to yours
// windows, omitting webkitRTCPeerConnection, allowing PermissionKindClipboardRead,
// adding a leading dot to the cookie domain, or setting an empty cookie.
func TestDocumentScriptsAndClipboardAndWindowCookie(t *testing.T) {
	yours := DocumentScripts("BRIDGE", false)
	if len(yours) != 1 || yours[0] != "BRIDGE" {
		t.Fatalf("DocumentScripts(false) = %v, want [BRIDGE]", yours)
	}
	elsewhere := DocumentScripts("BRIDGE", true)
	if len(elsewhere) != 2 || elsewhere[1] != "BRIDGE" ||
		!strings.Contains(elsewhere[0], `"RTCPeerConnection"`) ||
		!strings.Contains(elsewhere[0], `"webkitRTCPeerConnection"`) ||
		!strings.Contains(elsewhere[0], "delete window[n]") {
		t.Fatalf("DocumentScripts(true) = %v", elsewhere)
	}

	if state, ok := PermissionDecision(PermissionKindClipboardRead); !ok || state != PermissionStateDeny {
		t.Fatalf("PermissionDecision(ClipboardRead) = %d, %v; want %d, true", state, ok, PermissionStateDeny)
	}
	if state, ok := PermissionDecision(4); ok || state != 0 {
		t.Fatalf("PermissionDecision(Notifications) = %d, %v; want 0, false", state, ok)
	}

	if _, ok := WindowCookieSpec("http://htmlclay-fig.localhost:1212/notes.html", ""); ok {
		t.Fatal("empty WindowKey produced a cookie")
	}
	cs, ok := WindowCookieSpec("http://HTMLCLAY-FIG.LOCALHOST.:1212/notes.html", "0123456789abcdef0123456789abcdef")
	if !ok || cs.Name != "clay-window" || cs.Value != "0123456789abcdef0123456789abcdef" ||
		cs.Domain != "htmlclay-fig.localhost" || cs.Path != "/" || !cs.HTTPOnly {
		t.Fatalf("WindowCookieSpec = %+v, %v", cs, ok)
	}
}
