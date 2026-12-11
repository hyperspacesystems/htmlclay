//go:build linux

package gtkwin

import (
	"strings"
	"testing"
)

// TestBridgeScriptStampsTheEnginesClick: the shim reads the engine's own
// user activation and sends no prototype the page can hook. Bug that fails it:
// the mark taken from the page's message, or the envelope built on
// Object.prototype, where a page's toJSON could read the token.
func TestBridgeScriptStampsTheEnginesClick(t *testing.T) {
	s := bridgeScript("clay-x", "token-x", "__settle")
	for _, want := range []string{"navigator.userActivation", "Reflect.apply", "__proto__: null", "user: started()"} {
		if !strings.Contains(s, want) {
			t.Fatalf("bridge script lacks %q", want)
		}
	}
}
