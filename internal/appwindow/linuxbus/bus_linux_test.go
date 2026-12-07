//go:build linux

package linuxbus

import (
	"fmt"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/prop"

	"github.com/panphora/htmlclay/internal/appwindow/winapi"
	"github.com/panphora/htmlclay/internal/dbustest"
)

const testDesktopID = "htmlclay-htmlfileapp-abc"

func inline(fn func()) { fn() }

type fakeWatcher struct {
	mu    sync.Mutex
	items []string
}

func (w *fakeWatcher) RegisterStatusNotifierItem(sender dbus.Sender, service string) *dbus.Error {
	w.mu.Lock()
	w.items = append(w.items, service)
	w.mu.Unlock()
	return nil
}

func startWatcher(t *testing.T, address string, hostRegistered bool) *fakeWatcher {
	t.Helper()
	conn := dbustest.Conn(t, address)
	w := &fakeWatcher{}
	if err := conn.Export(w, watcherPath, watcherName); err != nil {
		t.Fatal(err)
	}
	if _, err := prop.Export(conn, watcherPath, prop.Map{watcherName: {"IsStatusNotifierHostRegistered": {Value: hostRegistered, Emit: prop.EmitConst}}}); err != nil {
		t.Fatal(err)
	}
	if reply, err := conn.RequestName(watcherName, dbus.NameFlagDoNotQueue); err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("RequestName = %v, %v", reply, err)
	}
	return w
}

func connect(t *testing.T) *Bus {
	t.Helper()
	b := Connect(testDesktopID, inline)
	if b == nil {
		t.Fatal("Connect found no session bus")
	}
	t.Cleanup(func() { b.conn.Close() })
	return b
}

// rows reads a GetLayout answer's labels ("---" for a separator) and ids.
func rows(t *testing.T, layout row) ([]string, []int32) {
	t.Helper()
	var labels []string
	var ids []int32
	for _, c := range layout.Children {
		f, ok := c.Value().([]any)
		if !ok || len(f) != 3 {
			t.Fatalf("row %v is not (ia{sv}av)", c)
		}
		label := "---"
		if v, ok := f[1].(map[string]dbus.Variant)["label"]; ok {
			label, _ = v.Value().(string)
		}
		labels = append(labels, label)
		ids = append(ids, f[0].(int32))
	}
	return labels, ids
}

func nothingWithin[T any](t *testing.T, ch <-chan T, d time.Duration, what string) {
	t.Helper()
	select {
	case got := <-ch:
		t.Fatalf("%s: got %v", what, got)
	case <-time.After(d):
	}
}

func TestTrayShowsTheMenuAndReportsAClick(t *testing.T) {
	address := dbustest.Start(t)
	w := startWatcher(t, address, true)
	b := connect(t)
	picked := make(chan string, 4)
	b.OnTray(func(id string) { picked <- id }, func(string) {})
	if !b.TrayAvailable() {
		t.Fatal("a watcher with a host is a tray")
	}
	on := true
	status := &winapi.StatusItem{Title: "3:00", Items: []winapi.MenuItem{
		{ID: "page:pause", Label: "Pause_now"}, {Separator: true}, {ID: "page:sound", Label: "Sound", Checked: &on},
		{ID: "status-open", Label: "Open Timer"}, {ID: "status-quit", Label: "Quit Timer"},
	}}
	b.SetTray("Timer", status)
	name := fmt.Sprintf("org.kde.StatusNotifierItem-%d-1", os.Getpid())
	w.mu.Lock()
	registered := slices.Clone(w.items)
	w.mu.Unlock()
	if !slices.Equal(registered, []string{name}) {
		t.Fatalf("registered %v, want [%s]", registered, name)
	}
	host := dbustest.Conn(t, address)
	menu := host.Object(name, menuPath)
	var rev uint32
	var layout row
	if err := menu.Call(menuIface+".GetLayout", 0, int32(0), int32(-1), []string{}).Store(&rev, &layout); err != nil {
		t.Fatal(err)
	}
	labels, ids := rows(t, layout)
	if want := []string{"Pause__now", "---", "Sound", "Open Timer", "Quit Timer"}; !slices.Equal(labels, want) {
		t.Fatalf("menu rows %q, want %q", labels, want)
	}
	if err := menu.Call(menuIface+".Event", 0, ids[0], "clicked", dbus.MakeVariant(""), uint32(0)).Err; err != nil {
		t.Fatal(err)
	}
	select {
	case id := <-picked:
		if id != "page:pause" {
			t.Fatalf("picked %q, want page:pause", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a click on a row reported nothing")
	}
	var missing []int32
	if err := menu.Call(menuIface+".EventGroup", 0, []menuEvent{{ID: ids[2], Event: "clicked", Data: dbus.MakeVariant(""), Time: 0}}).Store(&missing); err != nil || len(missing) != 0 {
		t.Fatalf("EventGroup: err=%v, missing=%v", err, missing)
	}
	select {
	case id := <-picked:
		if id != "page:sound" {
			t.Fatalf("EventGroup picked %q, want page:sound", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("EventGroup reported nothing")
	}
	var label dbus.Variant
	status.Title = "2:59"
	b.SetTray("Timer", status)
	if err := host.Object(name, itemPath).Call(propsIface+".Get", 0, itemIface, "XAyatanaLabel").Store(&label); err != nil || label.Value() != "2:59" {
		t.Fatalf("label %v, %v; want 2:59", label, err)
	}
	// The menu was rebuilt, so a click on a row of the old one (Quit) does nothing.
	menu.Call(menuIface+".Event", 0, ids[4], "clicked", dbus.MakeVariant(""), uint32(0))
	nothingWithin(t, picked, 300*time.Millisecond, "a click on a replaced menu ran a row")
	b.SetTray("Timer", nil)
	var has bool
	host.BusObject().Call(busName+".NameHasOwner", 0, name).Store(&has)
	if has {
		t.Fatal("the item still owns its name after removal, so the panel still shows it")
	}
}

func TestTrayIsUnavailableWithoutAHost(t *testing.T) {
	address := dbustest.Start(t)
	b := connect(t)
	if b.TrayAvailable() {
		t.Fatal("no watcher, yet a tray")
	}
	startWatcher(t, address, false)
	if b.TrayAvailable() {
		t.Fatal("a watcher with no host, yet a tray")
	}
}

type fakeNotifier struct {
	mu    sync.Mutex
	calls []notifyCall
}

type notifyCall struct {
	replaces uint32
	body     string
	hints    map[string]dbus.Variant
}

func (f *fakeNotifier) GetCapabilities() ([]string, *dbus.Error) {
	return []string{"body", "body-markup", "actions"}, nil
}

func (f *fakeNotifier) Notify(app string, replaces uint32, icon, summary, body string, actions []string, hints map[string]dbus.Variant, timeout int32) (uint32, *dbus.Error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, notifyCall{replaces, body, hints})
	return 7, nil
}

func TestNotificationClickCountsOnlyFromItsServer(t *testing.T) {
	address := dbustest.Start(t)
	server := dbustest.Conn(t, address)
	f := &fakeNotifier{}
	if err := server.Export(f, notifyPath, notifyName); err != nil {
		t.Fatal(err)
	}
	if reply, err := server.RequestName(notifyName, dbus.NameFlagDoNotQueue); err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("RequestName = %v, %v", reply, err)
	}
	b := connect(t)
	clicks := make(chan [2]string, 4)
	b.OnNotificationClick(func(tag, token string) { clicks <- [2]string{tag, token} })
	if !b.NotificationsAvailable() {
		t.Fatal("a running server is not available")
	}
	if err := b.Notify("Timer", "Done", "a < b", "t1"); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	first := f.calls[0]
	f.mu.Unlock()
	if first.body != "a &lt; b" || first.hints["desktop-entry"].Value() != testDesktopID {
		t.Fatalf("Notify sent body %q, hints %v", first.body, first.hints)
	}
	stranger := dbustest.Conn(t, address)
	stranger.Emit(notifyPath, notifyName+".ActionInvoked", uint32(7), "default")
	nothingWithin(t, clicks, 300*time.Millisecond, "another program's ActionInvoked counted as a click")
	server.Emit(notifyPath, notifyName+".ActivationToken", uint32(7), "tok")
	server.Emit(notifyPath, notifyName+".ActionInvoked", uint32(7), "default")
	select {
	case c := <-clicks:
		if c != [2]string{"t1", "tok"} {
			t.Fatalf("click %v, want [t1 tok]", c)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the server's click reported nothing")
	}
	if err := b.Notify("Timer", "Again", "", "t1"); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls[1].replaces != 7 {
		t.Fatalf("the same tag replaced %d, want 7", f.calls[1].replaces)
	}
}

func TestBadgeIsAUnityLauncherEntry(t *testing.T) {
	address := dbustest.Start(t)
	watch := dbustest.Conn(t, address)
	if err := watch.AddMatchSignal(dbus.WithMatchInterface("com.canonical.Unity.LauncherEntry")); err != nil {
		t.Fatal(err)
	}
	signals := make(chan *dbus.Signal, 16)
	watch.Signal(signals)
	b := connect(t)
	next := func() map[string]dbus.Variant {
		t.Helper()
		deadline := time.After(2 * time.Second)
		for {
			select {
			case s := <-signals:
				if s.Name != "com.canonical.Unity.LauncherEntry.Update" {
					continue
				}
				if s.Body[0] != "application://"+testDesktopID+".desktop" {
					t.Fatalf("badge for %v", s.Body[0])
				}
				return s.Body[1].(map[string]dbus.Variant)
			case <-deadline:
				t.Fatal("no LauncherEntry update")
			}
		}
	}
	b.SetBadge("3")
	if p := next(); p["count"].Value() != int64(3) || p["count-visible"].Value() != true {
		t.Fatalf("badge 3 sent %v", p)
	}
	b.SetBadge("")
	if p := next(); p["count-visible"].Value() != false {
		t.Fatalf("an empty badge sent %v", p)
	}
}
