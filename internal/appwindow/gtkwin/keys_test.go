package gtkwin

import "testing"

func TestAcceleratorsMatchAsLinuxPressesThem(t *testing.T) {
	accels := map[accel]string{}
	for text, id := range map[string]string{"CmdOrCtrl+Q": "quit", "CmdOrCtrl+Shift+=": "zoom-in", "CmdOrCtrl+Shift+G": "find-previous", "Ctrl+F5": "page:refresh", "Ctrl+Alt+F5": "page:alt-refresh", "Ctrl+Shift+1": "page:one"} {
		k, _, ok := accelOf(text)
		if !ok {
			t.Fatalf("%s did not parse", text)
		}
		accels[k] = id
	}
	for _, c := range []struct {
		name          string
		keyval, state uint32
		want          string
	}{
		{"Ctrl+q", 'q', modCtrl, "quit"},
		{"Ctrl+Q with Caps Lock on", 'Q', modCtrl | modLock, "quit"},
		{"Ctrl+Shift+= reports plus", '+', modCtrl | modShift, "zoom-in"},
		{"Ctrl+Shift+g reports G", 'G', modCtrl | modShift, "find-previous"},
		{"Ctrl+Shift+1 reports !", '!', modCtrl | modShift, "page:one"},
		{"Ctrl+F5", 0xffc2, modCtrl, "page:refresh"},
		{"Ctrl+F5 with Num Lock on", 0xffc2, modCtrl | 1<<4, "page:refresh"},
		{"Ctrl+Alt+F5 with GTK 3 Meta bit", 0xffc2, modCtrl | modAlt | modMeta, "page:alt-refresh"},
		{"plain q is typing", 'q', 0, ""},
		{"Shift+= is typing", '+', modShift, ""},
		{"Ctrl+Alt+q is another key", 'q', modCtrl | modAlt, ""},
		{"Super+Ctrl+q is another key", 'q', modCtrl | modSuper, ""},
		{"Meta+Ctrl+q without Alt is another key", 'q', modCtrl | modMeta, ""},
		{"Ctrl+= is not Ctrl+Shift+=", '=', modCtrl, ""},
	} {
		if got, _ := match(accels, c.keyval, c.state); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
	for text, want := range map[string]string{"CmdOrCtrl+Shift+=": "<Control><Shift>equal", "Alt+Ctrl+F5": "<Control><Alt>F5", "Cmd+Return": "<Control>Return"} {
		if _, label, _ := accelOf(text); label != want {
			t.Errorf("label of %s = %q, want %q", text, label, want)
		}
	}
	if _, _, ok := accelOf("Ctrl+Nope"); ok {
		t.Error("an unknown key parsed")
	}
}

// TestActionMainFrameClipboardAndCookie: WebKitGTK's NAVIGATION_ACTION policy
// classifies Sec-Fetch-Dest, non-web schemes and user link clicks so refused
// navigations never leave over the network, denies WebKitClipboardPermissionRequest
// only, and builds a host-only session HttpOnly clay-window cookie when
// WindowKey is set. Bugs that fail it: ignoring Sec-Fetch-Dest (so a top-level
// script navigation to a Reach origin is treated as an iframe), treating an
// iframe link click targeting a named frame as top-level, allowing
// WebKitClipboardPermissionRequest, or setting a persistent or dot-domain cookie.
func TestActionMainFrameClipboardAndCookie(t *testing.T) {
	cases := []struct {
		name      string
		uri       string
		secDest   string
		frameName string
		navType   uint32
		gesture   bool
		want      bool
	}{
		{"Sec-Fetch-Dest document", "https://api.example.com/leak", "document", "", 5, false, true},
		{"Sec-Fetch-Dest iframe", "https://api.example.com/embed", "iframe", "", 5, false, false},
		{"mailto without Sec-Fetch-Dest", "mailto:sam@example.com", "", "", 0, true, true},
		{"javascript without Sec-Fetch-Dest", "javascript:alert(1)", "", "", 5, false, true},
		{"clicked link in top frame", "https://example.com/docs", "", "", 0, true, true},
		{"form submitted after a click", "https://example.com/search", "", "", 1, true, true},
		{"clicked link targeting _self", "https://example.com/docs", "", "_self", 0, true, true},
		{"clicked link targeting named iframe", "https://example.com/docs", "", "previewFrame", 0, true, false},
		{"about:srcdoc in iframe", "about:srcdoc", "", "", 5, false, false},
		{"data URL targeting _top", "data:text/html,hi", "", "_top", 0, true, true},
		{"unannotated load without gesture", "https://unlisted.example.com/x", "", "", 5, false, false},
	}
	for _, c := range cases {
		if got := actionMainFrame(c.uri, c.secDest, c.frameName, c.navType, c.gesture); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}

	if !isClipboardPermissionRequest("WebKitClipboardPermissionRequest") {
		t.Fatal("WebKitClipboardPermissionRequest was not recognized")
	}
	if isClipboardPermissionRequest("WebKitNotificationPermissionRequest") {
		t.Fatal("non-clipboard permission request matched clipboard deny")
	}

	if _, ok := windowCookieSpec("http://htmlclay-fig.localhost:1212/notes.html", ""); ok {
		t.Fatal("empty WindowKey produced a cookie")
	}
	cs, ok := windowCookieSpec("http://HTMLCLAY-FIG.LOCALHOST.:1212/notes.html", "0123456789abcdef0123456789abcdef")
	if !ok || cs.Name != "clay-window" || cs.Value != "0123456789abcdef0123456789abcdef" ||
		cs.Domain != "htmlclay-fig.localhost" || cs.Path != "/" || cs.MaxAge != -1 || !cs.HTTPOnly {
		t.Fatalf("windowCookieSpec = %+v, %v", cs, ok)
	}
}
