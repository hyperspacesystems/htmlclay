//go:build linux

package main

import (
	"slices"
	"sync"
	"testing"
)

// A Start menu entry, taskbar pin or app grid entry that opens nothing tells
// the person why in a notification: its app was uninstalled, or HTML file apps
// are turned off; and with apps off no window starts. Bugs that fail it:
// openAppCommand answering unknown with no message (2.2.1, where the pin of an
// uninstalled app did nothing at all when clicked), or a window process started
// while apps are off.
func TestOpenAppCommandSaysWhyNothingOpened(t *testing.T) {
	a, doc, _ := htmlFileAppsTestApp(t)
	go answerInstall(t, a, installAnswerInstall)
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	r, ok := a.htmlFileApps.store.ForDocument(doc)
	if !ok {
		t.Fatal("the app was not installed")
	}
	a.serveHTMLFileApps()
	<-a.htmlFileApps.startupDone
	var mu sync.Mutex
	var notes []string
	a.rt.notify = func(title, body string) error {
		mu.Lock()
		defer mu.Unlock()
		notes = append(notes, title+"\n"+body)
		return nil
	}
	if got := a.openAppCommand("0123456789abcdef", ""); got != "unknown" {
		t.Fatalf("the shortcut of an uninstalled app = %q, want unknown", got)
	}
	a.rt.cfg.SetHTMLFileAppsEnabled(false)
	if got := a.openAppCommand(r.ID, ""); got != "off" {
		t.Fatalf("a shortcut with apps off = %q, want off", got)
	}
	a.htmlFileApps.childMu.Lock()
	started := a.htmlFileApps.children[r.ID] != nil
	a.htmlFileApps.childMu.Unlock()
	if started {
		t.Fatal("a window process started while apps are off")
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{textAppUninstalledTitle + "\n" + textAppUninstalled, r.Name + "\n" + textAppsOffNotice}
	if !slices.Equal(notes, want) {
		t.Fatalf("notifications = %q, want %q", notes, want)
	}
}
