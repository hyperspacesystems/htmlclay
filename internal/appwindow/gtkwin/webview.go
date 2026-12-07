//go:build linux

package gtkwin

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/panphora/htmlclay/internal/appwindow/winapi"
)

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// newView makes the web view with the app's own storage, the page settings,
// and the bridge: a message handler with a random name that only the top
// frame's script can reach, with a random token only that script holds.
func (d *Driver) newView(s winapi.Spec) error {
	d.ucm = wkUserContentManagerNew()
	if gtk4 {
		session := wkNetworkSessionNew(s.DataDir, s.CacheDir)
		d.view = newObject(wkWebViewGetType(),
			prop{name: "network-session", typ: wkNetworkSessionGetType(), obj: session},
			prop{name: "user-content-manager", typ: wkUserContentManagerGetType(), obj: d.ucm})
	} else {
		manager := newObject(wkWebsiteDataManagerGetType(),
			prop{name: "base-data-directory", str: s.DataDir},
			prop{name: "base-cache-directory", str: s.CacheDir})
		context := wkWebContextNewWithWebsiteDataManager(manager)
		d.view = newObject(wkWebViewGetType(),
			prop{name: "web-context", typ: wkWebContextGetType(), obj: context},
			prop{name: "user-content-manager", typ: wkUserContentManagerGetType(), obj: d.ucm})
	}
	if d.view == 0 {
		return errors.New("gtkwin: WebKit made no web view")
	}
	settings := wkGetSettings(d.view)
	// The back and forward cache would show a page HTML Clay did not serve
	// for this load; the bridge's committed check is the second guard.
	wkSettingsSetEnablePageCache(settings, false)
	name, version, _ := strings.Cut(s.UserAgent, "/")
	wkSettingsSetUserAgentWithAppDetails(settings, name, version)
	wkSettingsSetEnableDeveloperExtras(settings, false)
	wkSettingsSetJSCanOpenWindows(settings, false)
	if s.Zoom > 0 {
		wkSetZoomLevel(d.view, s.Zoom)
	}
	d.handler, d.token = "__clay_"+randomHex(8), randomHex(16)
	connect(d.ucm, "script-message-with-reply-received::"+d.handler, cb.reply, 0)
	if !wkRegisterWithReply(d.ucm, d.handler, 0) {
		return errors.New("gtkwin: the bridge's message handler did not register")
	}
	// WEBKIT_USER_CONTENT_INJECT_TOP_FRAME (1), WEBKIT_USER_SCRIPT_INJECT_AT_DOCUMENT_START (0).
	script := wkUserScriptNew(bridgeScript(d.handler, d.token), 1, 0, 0, 0)
	wkAddScript(d.ucm, script)
	wkUserScriptUnref(script)
	connect(d.view, "load-changed", cb.loadChanged, 0)
	connect(d.view, "load-failed", cb.loadFailed, 0)
	connect(d.view, "decide-policy", cb.decide, 0)
	connect(d.view, "web-process-terminated", cb.crashed, 0)
	return nil
}

// bridgeScript gives the top frame window.webkit.messageHandlers.clay, which
// ClayJS calls as it does in the Mac window. Replacing window.webkit with a
// frozen JS object on window keeps JavaScriptCore's garbage collector from
// reclaiming WebKitGTK's transient messageHandlers wrapper (which drops JS
// properties added to it) and hides the raw handler name from page scripts.
func bridgeScript(handler, token string) string {
	return fmt.Sprintf(`(() => {
  if (window !== window.top) return;
  const w = window.webkit;
  const h = w && w.messageHandlers;
  const raw = h && h[%q];
  if (!raw || typeof raw.postMessage !== "function") return;
  const post = raw.postMessage.bind(raw);
  try { delete h[%q]; } catch (_) {}
  const token = %q;
  const keep = [w, h, raw];
  const clay = Object.freeze({
    postMessage(message) {
      void keep;
      return post({ token, message });
    },
  });
  const messageHandlers = Object.freeze({ clay });
  try {
    Object.defineProperty(window, "webkit", {
      value: Object.freeze({ messageHandlers }),
      configurable: false, enumerable: true, writable: false,
    });
  } catch (_) {
    Object.defineProperty(window, Symbol("clay"), {
      value: keep,
      configurable: false, enumerable: false, writable: false,
    });
    Object.defineProperty(h, "clay", {
      value: clay,
      configurable: false, enumerable: true, writable: false,
    });
  }
})();`, handler, handler, token)
}

func onReply(manager, value, reply, data uintptr) uintptr {
	d := cur
	raw := takeString(jscValueToJSON(value, 0))
	ctx := gObjectRef(jscValueGetContext(value))
	held := wkReplyRef(reply)
	answered := false
	answer := func(text string) {
		if answered {
			return
		}
		answered = true
		v := jscValueNewFromJSON(ctx, text)
		if v == 0 {
			v = jscValueNewNull(ctx)
		}
		wkReplyReturnValue(held, v)
		gObjectUnref(v)
		gObjectUnref(ctx)
		wkReplyUnref(held)
	}
	var m struct {
		Token   string          `json:"token"`
		Message json.RawMessage `json:"message"`
	}
	if json.Unmarshal([]byte(raw), &m) != nil || subtle.ConstantTimeCompare([]byte(m.Token), []byte(d.token)) != 1 || d.ev == nil {
		answer(`{"ok":false,"code":"permission_denied"}`)
		return 1
	}
	d.ev.Message(string(m.Message), answer)
	return 1
}

// onLoadChanged reports each commit (WEBKIT_LOAD_COMMITTED is 2).
func onLoadChanged(view, event, data uintptr) uintptr {
	if d := cur; uint32(event) == 2 && d.ev != nil {
		d.ev.Committed(wkGetURI(view))
	}
	return 0
}

func onCrashed(view, reason, data uintptr) uintptr {
	if d := cur; d.ev != nil {
		d.ev.Crashed()
	}
	return 0
}

// webScheme: addresses whose loads are judged at the response, where WebKit
// says which frame loads them.
func webScheme(uri string) bool {
	for _, p := range []string{"http:", "https:", "about:", "data:", "blob:"} {
		if strings.HasPrefix(uri, p) {
			return true
		}
	}
	return false
}

// onDecide applies the controller's Navigate rule. WebKitGTK names the main
// frame only for a response (spike 1), so a main frame navigation away from
// the HTML file is cancelled when its response arrives: the request goes out,
// and the page never changes. A click within the last 5 seconds counts as the
// person's, so the address opens in the browser.
func onDecide(view, decision, kind, data uintptr) uintptr {
	d := cur
	if d.ev == nil {
		return 0
	}
	switch uint32(kind) {
	case 0: // WEBKIT_POLICY_DECISION_TYPE_NAVIGATION_ACTION
		action := wkNavigationPolicyGetAction(decision)
		uri := wkURIRequestGetURI(wkNavigationActionGetRequest(action))
		gesture := wkNavigationActionIsUserGesture(action)
		if gesture {
			d.gestureAt = time.Now()
		}
		if !webScheme(uri) && !d.ev.Navigate(uri, true, gesture) {
			wkPolicyDecisionIgnore(decision)
			return 1
		}
	case 1: // WEBKIT_POLICY_DECISION_TYPE_NEW_WINDOW_ACTION: never a new window
		action := wkNavigationPolicyGetAction(decision)
		if wkNavigationActionIsUserGesture(action) {
			d.ev.Navigate(wkURIRequestGetURI(wkNavigationActionGetRequest(action)), true, true)
		}
		wkPolicyDecisionIgnore(decision)
		return 1
	case 2: // WEBKIT_POLICY_DECISION_TYPE_RESPONSE
		response := wkResponsePolicyGetResponse(decision)
		uri := wkURIResponseGetURI(response)
		if !wkResponsePolicyIsMainFrameMainResource(decision) {
			if !d.ev.Navigate(uri, false, false) {
				wkPolicyDecisionIgnore(decision)
				return 1
			}
			return 0
		}
		gesture := time.Since(d.gestureAt) < 5*time.Second
		d.gestureAt = time.Time{}
		if !d.ev.Navigate(uri, true, gesture) {
			wkPolicyDecisionIgnore(decision)
			return 1
		}
		served := ""
		if h := wkURIResponseGetHTTPHeaders(response); h != 0 {
			served = soupHeadersGetOne(h, "X-Clay-Served")
		}
		d.ev.Response(uri, served)
	}
	return 0
}

// Eval runs body as an async function in the page and gives done its result as JSON.
func (d *Driver) Eval(body string, done func(string, error)) {
	if d.view == 0 {
		done("", errors.New("gtkwin: no page"))
		return
	}
	d.next++
	id := d.next
	d.evals[id] = done
	wkCallAsyncJavascriptFunction(d.view, body, -1, 0, 0, 0, 0, cb.eval, uintptr(id))
}

func onEval(source, result, data uintptr) uintptr {
	d := cur
	done := d.evals[int(data)]
	delete(d.evals, int(data))
	var gerr uintptr
	v := wkCallAsyncJavascriptFunctionFinish(source, result, &gerr)
	if done == nil {
		if v != 0 {
			gObjectUnref(v)
		}
		errorMessage(gerr)
		return 0
	}
	if v == 0 {
		done("", errors.New(errorMessage(gerr)))
		return 0
	}
	text := takeString(jscValueToJSON(v, 0))
	gObjectUnref(v)
	if text == "" {
		text = "null"
	}
	done(text, nil)
	return 0
}

// Deliver dispatches a clayapp event in the top frame. The data is a JSON
// string literal passed to JSON.parse, never script text of its own.
func (d *Driver) Deliver(detailJSON string) {
	if d.view == 0 {
		return
	}
	literal, _ := json.Marshal(detailJSON)
	script := `window.dispatchEvent(new CustomEvent("clayapp", { detail: JSON.parse(` + string(literal) + `) }))`
	wkEvaluateJavascript(d.view, script, -1, 0, 0, 0, 0, 0)
}

// onLoadFailed stops a failed off-origin link click (such as an offline click)
// from replacing the HTML file app with WebKitGTK's error page, while still
// handing a clicked http or https address to the browser.
func onLoadFailed(view, event, failingURI, gerr, data uintptr) uintptr {
	d := cur
	if d.ev == nil {
		return 0
	}
	uri := cString(failingURI)
	gesture := time.Since(d.gestureAt) < 5*time.Second
	d.gestureAt = time.Time{}
	if !d.ev.Navigate(uri, true, gesture) {
		return 1
	}
	return 0
}
