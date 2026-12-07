//go:build linux

package linuxbus

import (
	"context"
	"hash/crc32"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	notifyName = "org.freedesktop.Notifications"
	notifyPath = dbus.ObjectPath("/org/freedesktop/Notifications")
	busName    = "org.freedesktop.DBus"
	busPath    = dbus.ObjectPath("/org/freedesktop/DBus")
)

// Bus is one window's session bus connection.
type Bus struct {
	conn      *dbus.Conn
	desktopID string
	post      func(func())

	mu         sync.Mutex
	notified   map[uint32]string // notification id to its tag
	byTag      map[string]uint32 // a tag's showing notification, which the next one replaces
	tokens     map[uint32]string // activation tokens the server sent before a click
	server     string            // unique name of the server that showed our last notification
	markup     *bool             // whether that server reads the body as markup
	onClick    func(tag, token string)
	onPick     func(id string)
	onActivate func(token string)

	tray *tray // UI thread only
}

// Connect opens the window's connection, or returns nil when there is no
// session bus; the powers that need one then answer unavailable.
func Connect(desktopID string, post func(func())) *Bus {
	conn, err := dbus.SessionBusPrivateNoAutoStartup()
	if err != nil {
		return nil
	}
	if conn.Auth(nil) != nil || conn.Hello() != nil {
		conn.Close()
		return nil
	}
	b := &Bus{conn: conn, desktopID: desktopID, post: post, notified: map[uint32]string{}, byTag: map[string]uint32{}, tokens: map[uint32]string{}}
	signals := make(chan *dbus.Signal, 64)
	conn.Signal(signals)
	if conn.AddMatchSignal(dbus.WithMatchInterface(notifyName), dbus.WithMatchObjectPath(notifyPath)) != nil ||
		conn.AddMatchSignal(dbus.WithMatchSender(busName), dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, watcherName)) != nil {
		conn.Close()
		return nil
	}
	go b.listen(signals)
	return b
}

func (b *Bus) call(timeout time.Duration, dest string, path dbus.ObjectPath, method string, args ...any) *dbus.Call {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return b.conn.Object(dest, path).CallWithContext(ctx, method, 0, args...)
}

// hasName reports whether a service is running or the bus can start it.
func (b *Bus) hasName(name string) bool {
	var has bool
	if b.call(time.Second, busName, busPath, busName+".NameHasOwner", name).Store(&has) == nil && has {
		return true
	}
	var names []string
	return b.call(time.Second, busName, busPath, busName+".ListActivatableNames").Store(&names) == nil && slices.Contains(names, name)
}

func (b *Bus) OnNotificationClick(fn func(tag, token string)) {
	b.mu.Lock()
	b.onClick = fn
	b.mu.Unlock()
}

// OnTray sets what a menu bar row pick and an activation of the item do.
func (b *Bus) OnTray(pick func(id string), activate func(token string)) {
	b.mu.Lock()
	b.onPick, b.onActivate = pick, activate
	b.mu.Unlock()
}

func (b *Bus) NotificationsAvailable() bool { return b.hasName(notifyName) }

var markupEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// Notify shows one notification. A notification with the tag of one still
// showing replaces it, as on the Mac. The click comes back only from the
// server that showed it (listen).
func (b *Bus) Notify(appName, title, body, tag string) error {
	b.mu.Lock()
	replaces, markup := b.byTag[tag], b.markup
	b.mu.Unlock()
	if markup == nil {
		var caps []string
		b.call(time.Second, notifyName, notifyPath, notifyName+".GetCapabilities").Store(&caps)
		m := slices.Contains(caps, "body-markup")
		markup = &m
	}
	if *markup {
		body = markupEscaper.Replace(body)
	}
	hints := map[string]dbus.Variant{"desktop-entry": dbus.MakeVariant(b.desktopID)}
	var id uint32
	err := b.call(3*time.Second, notifyName, notifyPath, notifyName+".Notify",
		appName, replaces, b.desktopID, title, body, []string{"default", ""}, hints, int32(-1)).Store(&id)
	if err != nil {
		return err
	}
	var owner string
	b.call(time.Second, busName, busPath, busName+".GetNameOwner", notifyName).Store(&owner)
	b.mu.Lock()
	b.markup, b.server, b.notified[id] = markup, owner, tag
	if tag != "" {
		b.byTag[tag] = id
	}
	b.mu.Unlock()
	return nil
}

func (b *Bus) forget(id uint32) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if tag, ok := b.notified[id]; ok && b.byTag[tag] == id {
		delete(b.byTag, tag)
	}
	delete(b.notified, id)
	delete(b.tokens, id)
}

func idAndString(body []any) (uint32, string, bool) {
	if len(body) != 2 {
		return 0, "", false
	}
	id, ok1 := body[0].(uint32)
	s, ok2 := body[1].(string)
	return id, s, ok1 && ok2
}

// listen reads what the bus sends. Any program on the session bus can send a
// signal named ActionInvoked, so a click counts only from the server that
// showed the notification, for a notification this window showed.
func (b *Bus) listen(signals <-chan *dbus.Signal) {
	for s := range signals {
		switch s.Name {
		case notifyName + ".ActivationToken":
			if id, token, ok := idAndString(s.Body); ok {
				b.mu.Lock()
				if _, ours := b.notified[id]; ours && s.Sender == b.server {
					b.tokens[id] = token
				}
				b.mu.Unlock()
			}
		case notifyName + ".ActionInvoked":
			id, action, ok := idAndString(s.Body)
			if !ok || action != "default" {
				continue
			}
			b.mu.Lock()
			tag, ours := b.notified[id]
			ours = ours && s.Sender == b.server
			token, click := b.tokens[id], b.onClick
			if ours {
				delete(b.tokens, id)
			}
			b.mu.Unlock()
			if ours && click != nil {
				b.post(func() { click(tag, token) })
			}
		case notifyName + ".NotificationClosed":
			if len(s.Body) == 2 {
				if id, ok := s.Body[0].(uint32); ok {
					b.forget(id)
				}
			}
		case busName + ".NameOwnerChanged":
			// The panel came back: register the menu bar item with it again.
			if len(s.Body) == 3 {
				if owner, _ := s.Body[2].(string); owner != "" {
					b.post(func() {
						if b.tray != nil {
							b.tray.register()
						}
					})
				}
			}
		}
	}
}

// SetBadge shows a count on the app's launcher where the dock reads Unity's
// LauncherEntry (Ubuntu's dock, KDE, Plank). Text that is not a whole number
// above 0 hides the count.
func (b *Bus) SetBadge(text string) {
	n, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
	props := map[string]dbus.Variant{"count-visible": dbus.MakeVariant(err == nil && n > 0)}
	if err == nil && n > 0 {
		props["count"] = dbus.MakeVariant(n)
	}
	path := dbus.ObjectPath("/com/canonical/unity/launcherentry/" + strconv.FormatUint(uint64(crc32.ChecksumIEEE([]byte(b.desktopID))), 10))
	b.conn.Emit(path, "com.canonical.Unity.LauncherEntry.Update", "application://"+b.desktopID+".desktop", props)
}
