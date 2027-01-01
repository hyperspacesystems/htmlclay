//go:build linux && e2e

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/prop"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/appwindow"
	"github.com/panphora/htmlclay/internal/appwindow/gtkwin"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/dbustest"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/procsweep"
)

// boxPage asks the test what to do on each launch, then calls the bridge the
// way ClayJS would and reports every answer. REPORT and RUN are replaced with
// JavaScript string literals.
const boxPage = `<!DOCTYPE html><html><head><title>Box Check</title>
<script type="text/x-clay-app">{"can":["files","full-access","menu-bar"]}</script>
<script>
const report = (step, value) => fetch(REPORT + "/report/" + step, {method: "POST", mode: "no-cors", body: JSON.stringify(value === undefined ? null : value)});
let n = 0;
const churn = () => { let s = 0; for (let i = 0; i < 25000; i++) s += ({i, pad: "x".repeat(64)}).i; return s; };
const call = (power, method, args) => { churn(); return window.webkit.messageHandlers.clay.postMessage({id: "c" + (++n), power, method, args: args || {}}); };
addEventListener("clayapp", e => report("event", e.detail));
(async () => {
  try {
    const phase = await (await fetch(REPORT + "/next")).text();
    if (phase === "first") {
      localStorage.setItem("box", "1");
      await report("menu-absent", await call("menu-bar", "use"));
      await report("kept", await call("files", "chooseFolder", {keep: true}));
      await report("slow", await call("full-access", "run", {command: "/bin/bash", args: ["-c", "sleep 12; echo slow"]}));
      const r1 = await call("full-access", "run", {command: "/bin/bash", args: ["-c", RUN1]});
      await report("run1", r1);
      call("full-access", "run", {command: "/bin/bash", args: ["-c", RUN2]}).then(v => report("run2", v));
    } else if (phase === "relaunch") {
      report("kept-list", await call("files", "kept"));
    } else if (phase === "menu") {
      report("menu-use", await call("menu-bar", "use"));
      report("menu-set", await call("menu-bar", "set", {title: "3:00", menu: [{id: "pause", label: "Pause"}]}));
    }
  } catch (e) {
    report("error", String(e));
  }
})();
</script></head><body>box</body></html>`

type boxReports struct {
	mu    sync.Mutex
	phase string
	got   chan [2]string
}

func (b *boxReports) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if r.URL.Path == "/next" {
		b.mu.Lock()
		phase := b.phase
		b.mu.Unlock()
		io.WriteString(w, phase)
		return
	}
	if step, ok := strings.CutPrefix(r.URL.Path, "/report/"); ok {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<16))
		b.got <- [2]string{step, string(body)}
	}
}

func (b *boxReports) next(phase string) {
	b.mu.Lock()
	b.phase = phase
	b.mu.Unlock()
}

// await returns the first report of step whose body holds want. Other
// reports (a command's output events) are logged and passed over.
func (b *boxReports) await(t *testing.T, step, want string) string {
	t.Helper()
	deadline := time.After(45 * time.Second)
	for {
		select {
		case r := <-b.got:
			if r[0] == "error" {
				t.Fatalf("the page failed: %s", r[1])
			}
			if r[0] == step && strings.Contains(r[1], want) {
				return r[1]
			}
			t.Logf("page: %s %s", r[0], r[1])
		case <-deadline:
			t.Fatalf("the page never reported %s holding %q", step, want)
		}
	}
}

// answerAll answers every question as a person who says yes, and keeps
// what was asked.
func answerAll(a *app, stop <-chan struct{}) func() []confirm.Ask {
	var mu sync.Mutex
	var asked []confirm.Ask
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
			}
			for _, p := range a.registry().Pending() {
				choice := map[string]string{
					appcore.RequestInstallApp:    installAnswerInstall,
					appcore.RequestAppPower:      "allow",
					appcore.RequestRunCommand:    anyCommand,
					appcore.RequestAppFullAccess: "allow",
				}[p.Ask.Kind]
				if choice == "" {
					continue
				}
				if a.registry().Answer(p.ID, p.Revision, choice, "", "") == nil {
					mu.Lock()
					asked = append(asked, p.Ask)
					mu.Unlock()
				}
			}
		}
	}()
	return func() []confirm.Ask {
		mu.Lock()
		defer mu.Unlock()
		return append([]confirm.Ask(nil), asked...)
	}
}

// running lists live processes whose command line holds needle.
func running(needle string) []string {
	var found []string
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		cmdline, err := os.ReadFile("/proc/" + e.Name() + "/cmdline")
		if err != nil || !bytes.Contains(cmdline, []byte(needle)) {
			continue
		}
		if stat, _ := os.ReadFile("/proc/" + e.Name() + "/stat"); bytes.Contains(stat, []byte(") Z ")) {
			continue
		}
		found = append(found, e.Name()+": "+strings.ReplaceAll(string(cmdline), "\x00", " "))
	}
	return found
}

func waitUntil(t *testing.T, what string, wait time.Duration, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(wait)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

type boxWatcher struct{ items chan string }

func (w *boxWatcher) RegisterStatusNotifierItem(sender dbus.Sender, service string) *dbus.Error {
	w.items <- service
	return nil
}

func TestLinuxAppWindowEndToEnd(t *testing.T) {
	if !gtkwin.Present() || os.Getenv("DISPLAY") == "" {
		t.Fatal("needs WebKitGTK and an X display: run it through scripts/linux-checks/app-windows.sh")
	}
	address := dbustest.Start(t)
	marker := "m8b-e2e-" + strconv.Itoa(os.Getpid())
	t.Setenv(procsweep.TestMarkerEnv, marker)
	home, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))

	reports := &boxReports{got: make(chan [2]string, 64)}
	web, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go http.Serve(web, reports)
	t.Cleanup(func() { web.Close() })
	folder := filepath.Join(home, "Kept Folder")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HTMLCLAY_TEST_PICK_PATH", folder)
	run1 := fmt.Sprintf(`( setsid bash -c "exec -a sleep-%[1]s-child sleep 300" & ) ; exec -a sleep-%[1]s-main1 sleep 300`, marker)
	run2 := fmt.Sprintf(`( setsid bash -c "exec 3>&- 4>&- ; exec -a sleep-%[1]s-nofd sleep 300" </dev/null >/dev/null 2>&1 & ) ; exec -a sleep-%[1]s-main2 sleep 300`, marker)
	reportJS, _ := json.Marshal("http://" + web.Addr().String())
	run1JS, _ := json.Marshal(run1)
	run2JS, _ := json.Marshal(run2)
	page := strings.NewReplacer("REPORT", string(reportJS), "RUN1", string(run1JS), "RUN2", string(run2JS)).Replace(boxPage)
	doc := filepath.Join(home, "box.htmlclay")
	if err := os.WriteFile(doc, []byte(page), 0o644); err != nil {
		t.Fatal(err)
	}

	a := newTestApp(t, home)
	madeHere(t, a, doc)
	a.startHTMLFileApps()
	if a.htmlFileApps == nil {
		t.Fatal("apps did not start; is WebKitGTK on LD_LIBRARY_PATH?")
	}
	a.serveHTMLFileApps()
	t.Cleanup(a.closeHTMLFileApps)
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	asked := answerAll(a, stop)
	d := a.htmlFileApps
	closed := func(id string) {
		t.Helper()
		if !d.server.Quit(id, 15*time.Second) {
			t.Fatal("the window did not close when Hyperclay Desktop asked")
		}
		waitUntil(t, "the window process to end", 10*time.Second, func() bool { return len(running(appwindow.Arg+"\x00"+id)) == 0 })
	}

	// First launch: install opens the app.
	reports.next("first")
	if err := a.installHTMLFileApp(doc); err != nil {
		t.Fatal(err)
	}
	var rec htmlfileapps.Record
	for _, r := range d.store.List() {
		if canonicalPath(r.DocumentPath) == canonicalPath(doc) {
			rec = r
		}
	}
	id := rec.ID
	desktop := filepath.Join(htmlfileapps.DesktopAppsFolder(home), htmlfileapps.DesktopID(id)+".desktop")
	if rec.LauncherPath != desktop {
		t.Fatalf("launcher at %q, want %q", rec.LauncherPath, desktop)
	}
	entry, err := os.ReadFile(desktop)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"--app " + id, "StartupWMClass=" + htmlfileapps.DesktopID(id), "Icon=" + htmlfileapps.DesktopID(id)} {
		if !strings.Contains(string(entry), want) {
			t.Fatalf("the desktop file lacks %q:\n%s", want, entry)
		}
	}
	if _, err := os.Stat(htmlfileapps.DesktopIconPath(home, id)); err != nil {
		t.Fatalf("no icon: %v", err)
	}
	if got := reports.await(t, "menu-absent", ""); !strings.Contains(got, `"unavailable"`) {
		t.Fatalf("menu-bar with no panel answered %s, want unavailable", got)
	}
	if got := reports.await(t, "kept", ""); !strings.Contains(got, `"ok":true`) {
		t.Fatalf("chooseFolder keep answered %s", got)
	}
	for _, q := range asked() {
		if q.Kind == appcore.RequestAppPower && q.Power == "files" {
			t.Fatalf("keeping a folder asked a separate power question %+v; the picker is the answer", q)
		}
	}
	// WebKitGTK carries a reply only about ten seconds, so an answer that came
	// later (a person answering a question, or a long command) reached the page
	// as {} and read as io_error although the command ran. Bug for the planted
	// check: onReply holding WebKit's reply open until the answer comes.
	if got := reports.await(t, "slow", ""); !strings.Contains(got, `"ok":true`) || !strings.Contains(got, `slow\n`) {
		t.Fatalf("a full-access run that took 12 seconds answered %s", got)
	}
	waitUntil(t, "the first command and its detached child", 15*time.Second, func() bool {
		return len(running("sleep-"+marker+"-main1")) == 1 && len(running("sleep-"+marker+"-child")) == 1
	})
	var runID string
	for _, item := range d.runningNow() {
		if item.AppID == id && item.Kind == "command" {
			runID = item.ID
		}
	}
	if runID == "" || !a.stopRun(id, runID) {
		t.Fatalf("no command in Running to stop (%q)", runID)
	}
	if got := reports.await(t, "run1", `"end":"stopped"`); !strings.Contains(got, `"ok":true`) {
		t.Fatalf("stopped full-access run answered %s", got)
	}
	waitUntil(t, "Stop to end the first command and its detached child", 10*time.Second, func() bool {
		return len(running("sleep-"+marker+"-main1")) == 0 && len(running("sleep-"+marker+"-child")) == 0
	})
	waitUntil(t, "the second command and its fd-closing subreaper orphan", 15*time.Second, func() bool {
		return len(running("sleep-"+marker+"-main2")) == 1 && len(running("sleep-"+marker+"-nofd")) == 1
	})
	closed(id)
	if left := running(marker); len(left) > 0 {
		t.Fatalf("processes left after the window closed: %v", left)
	}

	// Relaunch, as the desktop file's hyperclay --app does: the kept folder is back.
	reports.next("relaunch")
	if got := a.handleInstanceCommand("open-app " + id); got != "ok" {
		t.Fatalf("open-app answered %q", got)
	}
	var kept []struct {
		Name string `json:"name"`
	}
	var answer struct {
		OK    bool            `json:"ok"`
		Value json.RawMessage `json:"value"`
	}
	if got := reports.await(t, "kept-list", ""); json.Unmarshal([]byte(got), &answer) != nil || !answer.OK || json.Unmarshal(answer.Value, &kept) != nil || len(kept) != 1 || kept[0].Name != filepath.Base(folder) {
		t.Fatalf("files.kept after relaunch answered %s", got)
	}
	closed(id)

	// A panel appears: menu-bar is there, the item and its menu show, a click
	// reaches the page.
	watcherConn := dbustest.Conn(t, address)
	watcher := &boxWatcher{items: make(chan string, 4)}
	if err := watcherConn.Export(watcher, "/StatusNotifierWatcher", "org.kde.StatusNotifierWatcher"); err != nil {
		t.Fatal(err)
	}
	if _, err := prop.Export(watcherConn, "/StatusNotifierWatcher", prop.Map{"org.kde.StatusNotifierWatcher": {"IsStatusNotifierHostRegistered": {Value: true, Emit: prop.EmitConst}}}); err != nil {
		t.Fatal(err)
	}
	if reply, err := watcherConn.RequestName("org.kde.StatusNotifierWatcher", dbus.NameFlagDoNotQueue); err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("watcher name: %v %v", reply, err)
	}
	reports.next("menu")
	if got := a.handleInstanceCommand("open-app " + id); got != "ok" {
		t.Fatalf("open-app answered %q", got)
	}
	if got := reports.await(t, "menu-use", ""); !strings.Contains(got, `"ok":true`) {
		t.Fatalf("menu-bar with a panel answered %s", got)
	}
	if got := reports.await(t, "menu-set", ""); !strings.Contains(got, `"ok":true`) {
		t.Fatalf("menu-bar set answered %s", got)
	}
	var item string
	select {
	case item = <-watcher.items:
	case <-time.After(10 * time.Second):
		t.Fatal("the menu bar item never registered with the panel")
	}
	var rev uint32
	var layout struct {
		ID       int32
		Props    map[string]dbus.Variant
		Children []dbus.Variant
	}
	menu := watcherConn.Object(item, "/MenuBar")
	if err := menu.Call("com.canonical.dbusmenu.GetLayout", 0, int32(0), int32(-1), []string{}).Store(&rev, &layout); err != nil {
		t.Fatal(err)
	}
	if len(layout.Children) < 4 {
		t.Fatalf("the menu has %d rows, want Pause, a separator, Open and Quit", len(layout.Children))
	}
	first, _ := layout.Children[0].Value().([]any)
	if len(first) != 3 || first[1].(map[string]dbus.Variant)["label"].Value() != "Pause" {
		t.Fatalf("the first row is %v, want Pause", layout.Children[0])
	}
	if err := menu.Call("com.canonical.dbusmenu.Event", 0, first[0].(int32), "clicked", dbus.MakeVariant(""), uint32(0)).Err; err != nil {
		t.Fatal(err)
	}
	reports.await(t, "event", "pause")
	closed(id)
	var owned bool
	watcherConn.BusObject().Call("org.freedesktop.DBus.NameHasOwner", 0, item).Store(&owned)
	if owned {
		t.Fatal("the menu bar item outlived its window")
	}

	// Uninstall removes the desktop file, the icon and the app's own data.
	paths := htmlfileapps.AppDataPaths(home, htmlfileapps.DesktopID(id))
	if _, err := os.Stat(paths[0]); err != nil {
		t.Fatalf("the window kept no data (localStorage) to remove: %v", err)
	}
	if err := a.uninstallHTMLFileAppByID(id); err != nil {
		t.Fatal(err)
	}
	for _, p := range append([]string{desktop}, paths...) {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s is still there after uninstall", p)
		}
	}
	if _, ok := d.store.Get(id); ok {
		t.Error("the install record outlived uninstall")
	}
	if left := running(marker); len(left) > 0 {
		t.Fatalf("processes left at the end: %v", left)
	}
}
