//go:build linux

package linuxbus

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
	"github.com/godbus/dbus/v5/prop"

	"github.com/panphora/htmlclay/internal/appwindow/winapi"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

const (
	watcherName = "org.kde.StatusNotifierWatcher"
	watcherPath = dbus.ObjectPath("/StatusNotifierWatcher")
	itemIface   = "org.kde.StatusNotifierItem"
	itemPath    = dbus.ObjectPath("/StatusNotifierItem")
	menuIface   = "com.canonical.dbusmenu"
	menuPath    = dbus.ObjectPath("/MenuBar")
	propsIface  = "org.freedesktop.DBus.Properties"
	introIface  = "org.freedesktop.DBus.Introspectable"
	maxRows     = 255
)

var errNoRow = errors.New("no such menu row")

type pixmap struct {
	Width, Height int32
	ARGB          []byte
}

type toolTip struct {
	Icon   string
	Images []pixmap
	Title  string
	Text   string
}

// row is one dbusmenu row, (ia{sv}av): its id, its properties, and its
// children, each a variant holding a row.
type row struct {
	ID       int32
	Props    map[string]dbus.Variant
	Children []dbus.Variant
}

type rowProps struct {
	ID    int32
	Props map[string]dbus.Variant
}

type menuEvent struct {
	ID    int32
	Event string
	Data  dbus.Variant
	Time  uint32
}

// tray is the menu bar item. Row ids carry a generation, so a click on a row
// of a menu the page has since replaced does nothing.
type tray struct {
	b     *Bus
	name  string
	props *prop.Properties

	mu    sync.Mutex
	gen   int32
	rev   uint32
	items []winapi.MenuItem
	token string
}

// TrayAvailable reports whether a panel shows StatusNotifierItems now: KDE,
// Ubuntu's GNOME, Xfce or Cinnamon with their tray, not plain GNOME.
func (b *Bus) TrayAvailable() bool {
	var has bool
	if b.call(time.Second, busName, busPath, busName+".NameHasOwner", watcherName).Store(&has) != nil || !has {
		return false
	}
	var host dbus.Variant
	if b.call(time.Second, watcherName, watcherPath, propsIface+".Get", watcherName, "IsStatusNotifierHostRegistered").Store(&host) != nil {
		return false
	}
	on, _ := host.Value().(bool)
	return on
}

// SetTray shows, changes or (with nil) removes the menu bar item.
func (b *Bus) SetTray(appName string, item *winapi.StatusItem) {
	switch {
	case item == nil && b.tray != nil:
		b.tray.remove()
		b.tray = nil
	case item == nil:
	case b.tray == nil:
		t, err := b.newTray(appName)
		if err != nil {
			return
		}
		b.tray = t
		t.update(appName, item)
		t.register()
	default:
		b.tray.update(appName, item)
	}
}

func (b *Bus) newTray(appName string) (*tray, error) {
	t := &tray{b: b, name: fmt.Sprintf("org.kde.StatusNotifierItem-%d-1", os.Getpid())}
	home, _ := os.UserHomeDir()
	none := []pixmap{}
	props, err := prop.Export(b.conn, itemPath, prop.Map{itemIface: {
		"Category":            {Value: "ApplicationStatus", Emit: prop.EmitConst},
		"Id":                  {Value: b.desktopID, Emit: prop.EmitConst},
		"Title":               {Value: appName, Emit: prop.EmitFalse},
		"Status":              {Value: "Active", Emit: prop.EmitFalse},
		"WindowId":            {Value: int32(0), Emit: prop.EmitConst},
		"IconName":            {Value: b.desktopID, Emit: prop.EmitConst},
		"IconThemePath":       {Value: filepath.Join(htmlfileapps.DataHome(home), "icons"), Emit: prop.EmitConst},
		"IconPixmap":          {Value: none, Emit: prop.EmitConst},
		"OverlayIconName":     {Value: "", Emit: prop.EmitConst},
		"OverlayIconPixmap":   {Value: none, Emit: prop.EmitConst},
		"AttentionIconName":   {Value: "", Emit: prop.EmitConst},
		"AttentionIconPixmap": {Value: none, Emit: prop.EmitConst},
		"AttentionMovieName":  {Value: "", Emit: prop.EmitConst},
		"ToolTip":             {Value: toolTip{Images: none, Title: appName}, Emit: prop.EmitFalse},
		"ItemIsMenu":          {Value: true, Emit: prop.EmitConst},
		"Menu":                {Value: menuPath, Emit: prop.EmitConst},
		"XAyatanaLabel":       {Value: "", Emit: prop.EmitFalse},
		"XAyatanaLabelGuide":  {Value: "", Emit: prop.EmitFalse},
	}})
	if err != nil {
		return nil, err
	}
	t.props = props
	_, err = prop.Export(b.conn, menuPath, prop.Map{menuIface: {
		"Version":       {Value: uint32(3), Emit: prop.EmitConst},
		"TextDirection": {Value: "ltr", Emit: prop.EmitConst},
		"Status":        {Value: "normal", Emit: prop.EmitConst},
		"IconThemePath": {Value: []string{}, Emit: prop.EmitConst},
	}})
	if err == nil {
		err = errors.Join(
			b.conn.Export(sni{t}, itemPath, itemIface),
			b.conn.Export(dbusmenu{t}, menuPath, menuIface),
			b.conn.Export(introspect.Introspectable(itemXML), itemPath, introIface),
			b.conn.Export(introspect.Introspectable(menuXML), menuPath, introIface),
		)
	}
	if err == nil {
		var reply dbus.RequestNameReply
		reply, err = b.conn.RequestName(t.name, dbus.NameFlagDoNotQueue)
		if err == nil && reply != dbus.RequestNameReplyPrimaryOwner {
			err = fmt.Errorf("%s is taken", t.name)
		}
	}
	if err != nil {
		t.unexport()
		return nil, err
	}
	return t, nil
}

// register tells the panel the item exists. The panel watches the name and
// drops the item when it goes.
func (t *tray) register() {
	t.b.call(time.Second, watcherName, watcherPath, watcherName+".RegisterStatusNotifierItem", t.name)
}

// update shows the page's title beside the icon where the panel can
// (Ubuntu's AppIndicator, some KDE themes) and rebuilds the menu.
func (t *tray) update(appName string, s *winapi.StatusItem) {
	items := s.Items
	if len(items) > maxRows {
		items = items[:maxRows]
	}
	t.mu.Lock()
	t.gen = t.gen%0x7fff + 1
	t.rev++
	t.items = append([]winapi.MenuItem(nil), items...)
	rev := t.rev
	t.mu.Unlock()
	t.props.SetMust(itemIface, "Title", appName)
	t.props.SetMust(itemIface, "ToolTip", toolTip{Images: []pixmap{}, Title: appName, Text: s.Tooltip})
	t.props.SetMust(itemIface, "XAyatanaLabel", s.Title)
	t.props.SetMust(itemIface, "XAyatanaLabelGuide", s.Title)
	c := t.b.conn
	c.Emit(menuPath, menuIface+".LayoutUpdated", rev, int32(0))
	c.Emit(itemPath, itemIface+".NewTitle")
	c.Emit(itemPath, itemIface+".NewToolTip")
	c.Emit(itemPath, itemIface+".XAyatanaNewLabel", s.Title, s.Title)
}

func (t *tray) remove() {
	t.unexport()
	t.b.conn.ReleaseName(t.name)
}

func (t *tray) unexport() {
	for _, path := range []dbus.ObjectPath{itemPath, menuPath} {
		for _, iface := range []string{itemIface, menuIface, propsIface, introIface} {
			t.b.conn.Export(nil, path, iface)
		}
	}
}

func (t *tray) row(i int) row {
	it := t.items[i]
	p := map[string]dbus.Variant{}
	if it.Separator {
		p["type"] = dbus.MakeVariant("separator")
	} else {
		p["label"] = dbus.MakeVariant(strings.ReplaceAll(it.Label, "_", "__"))
		if it.Disabled || it.ID == "" {
			p["enabled"] = dbus.MakeVariant(false)
		}
		if it.Checked != nil {
			state := int32(0)
			if *it.Checked {
				state = 1
			}
			p["toggle-type"] = dbus.MakeVariant("checkmark")
			p["toggle-state"] = dbus.MakeVariant(state)
		}
	}
	return row{ID: t.gen<<8 | int32(i+1), Props: p, Children: []dbus.Variant{}}
}

func (t *tray) index(id int32) (int, bool) {
	i := int(id&0xff) - 1
	return i, id>>8 == t.gen && i >= 0 && i < len(t.items)
}

func (t *tray) handlers() (pick func(string), activate func(string)) {
	t.b.mu.Lock()
	defer t.b.mu.Unlock()
	return t.b.onPick, t.b.onActivate
}

// sni is org.kde.StatusNotifierItem. godbus runs its methods on its own
// goroutine, so they lock and hand the UI work to post.
type sni struct{ t *tray }

func (s sni) Activate(x, y int32) *dbus.Error {
	s.t.mu.Lock()
	token := s.t.token
	s.t.token = ""
	s.t.mu.Unlock()
	if _, activate := s.t.handlers(); activate != nil {
		s.t.b.post(func() { activate(token) })
	}
	return nil
}

func (s sni) SecondaryActivate(x, y int32) *dbus.Error      { return s.Activate(x, y) }
func (s sni) ContextMenu(x, y int32) *dbus.Error            { return nil }
func (s sni) Scroll(delta int32, orient string) *dbus.Error { return nil }

// ProvideXdgActivationToken: KDE sends the token Wayland needs to bring the
// window forward just before Activate.
func (s sni) ProvideXdgActivationToken(token string) *dbus.Error {
	s.t.mu.Lock()
	s.t.token = token
	s.t.mu.Unlock()
	return nil
}

// dbusmenu is com.canonical.dbusmenu: one flat menu under root id 0.
type dbusmenu struct{ t *tray }

func (m dbusmenu) GetLayout(parent, depth int32, names []string) (uint32, row, *dbus.Error) {
	t := m.t
	t.mu.Lock()
	defer t.mu.Unlock()
	if parent == 0 {
		root := row{Props: map[string]dbus.Variant{"children-display": dbus.MakeVariant("submenu")}, Children: []dbus.Variant{}}
		if depth != 0 {
			for i := range t.items {
				root.Children = append(root.Children, dbus.MakeVariant(t.row(i)))
			}
		}
		return t.rev, root, nil
	}
	i, ok := t.index(parent)
	if !ok {
		return 0, row{}, dbus.MakeFailedError(errNoRow)
	}
	return t.rev, t.row(i), nil
}

func (m dbusmenu) GetGroupProperties(ids []int32, names []string) ([]rowProps, *dbus.Error) {
	t := m.t
	t.mu.Lock()
	defer t.mu.Unlock()
	out := []rowProps{}
	for i := range t.items {
		r := t.row(i)
		if len(ids) == 0 || containsID(ids, r.ID) {
			out = append(out, rowProps{r.ID, r.Props})
		}
	}
	return out, nil
}

func containsID(ids []int32, id int32) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

func (m dbusmenu) GetProperty(id int32, name string) (dbus.Variant, *dbus.Error) {
	t := m.t
	t.mu.Lock()
	defer t.mu.Unlock()
	if i, ok := t.index(id); ok {
		if v, ok := t.row(i).Props[name]; ok {
			return v, nil
		}
	}
	return dbus.Variant{}, dbus.MakeFailedError(errNoRow)
}

// Event: a row was clicked. Rows without an id, disabled rows and
// separators do nothing.
func (m dbusmenu) Event(id int32, event string, data dbus.Variant, at uint32) *dbus.Error {
	if event != "clicked" {
		return nil
	}
	t := m.t
	t.mu.Lock()
	i, ok := t.index(id)
	var it winapi.MenuItem
	if ok {
		it = t.items[i]
	}
	t.mu.Unlock()
	if !ok || it.Separator || it.Disabled || it.ID == "" {
		return nil
	}
	if pick, _ := t.handlers(); pick != nil {
		t.b.post(func() { pick(it.ID) })
	}
	return nil
}

func (m dbusmenu) EventGroup(events []menuEvent) ([]int32, *dbus.Error) {
	missing := []int32{}
	for _, e := range events {
		m.t.mu.Lock()
		_, ok := m.t.index(e.ID)
		m.t.mu.Unlock()
		if !ok {
			missing = append(missing, e.ID)
			continue
		}
		m.Event(e.ID, e.Event, e.Data, e.Time)
	}
	return missing, nil
}

func (m dbusmenu) AboutToShow(id int32) (bool, *dbus.Error) { return false, nil }

func (m dbusmenu) AboutToShowGroup(ids []int32) ([]int32, []int32, *dbus.Error) {
	return []int32{}, []int32{}, nil
}

const itemXML = `<node>
 <interface name="org.kde.StatusNotifierItem">
  <method name="Activate"><arg name="x" type="i" direction="in"/><arg name="y" type="i" direction="in"/></method>
  <method name="SecondaryActivate"><arg name="x" type="i" direction="in"/><arg name="y" type="i" direction="in"/></method>
  <method name="ContextMenu"><arg name="x" type="i" direction="in"/><arg name="y" type="i" direction="in"/></method>
  <method name="Scroll"><arg name="delta" type="i" direction="in"/><arg name="orientation" type="s" direction="in"/></method>
  <method name="ProvideXdgActivationToken"><arg name="token" type="s" direction="in"/></method>
  <signal name="NewTitle"/><signal name="NewToolTip"/>
  <signal name="XAyatanaNewLabel"><arg name="label" type="s"/><arg name="guide" type="s"/></signal>
  <property name="Category" type="s" access="read"/><property name="Id" type="s" access="read"/>
  <property name="Title" type="s" access="read"/><property name="Status" type="s" access="read"/>
  <property name="WindowId" type="i" access="read"/><property name="IconName" type="s" access="read"/>
  <property name="IconThemePath" type="s" access="read"/><property name="IconPixmap" type="a(iiay)" access="read"/>
  <property name="OverlayIconName" type="s" access="read"/><property name="OverlayIconPixmap" type="a(iiay)" access="read"/>
  <property name="AttentionIconName" type="s" access="read"/><property name="AttentionIconPixmap" type="a(iiay)" access="read"/>
  <property name="AttentionMovieName" type="s" access="read"/><property name="ToolTip" type="(sa(iiay)ss)" access="read"/>
  <property name="ItemIsMenu" type="b" access="read"/><property name="Menu" type="o" access="read"/>
  <property name="XAyatanaLabel" type="s" access="read"/><property name="XAyatanaLabelGuide" type="s" access="read"/>
 </interface>
</node>`

const menuXML = `<node>
 <interface name="com.canonical.dbusmenu">
  <method name="GetLayout"><arg type="i" direction="in"/><arg type="i" direction="in"/><arg type="as" direction="in"/><arg type="u" direction="out"/><arg type="(ia{sv}av)" direction="out"/></method>
  <method name="GetGroupProperties"><arg type="ai" direction="in"/><arg type="as" direction="in"/><arg type="a(ia{sv})" direction="out"/></method>
  <method name="GetProperty"><arg type="i" direction="in"/><arg type="s" direction="in"/><arg type="v" direction="out"/></method>
  <method name="Event"><arg type="i" direction="in"/><arg type="s" direction="in"/><arg type="v" direction="in"/><arg type="u" direction="in"/></method>
  <method name="EventGroup"><arg type="a(isvu)" direction="in"/><arg type="ai" direction="out"/></method>
  <method name="AboutToShow"><arg type="i" direction="in"/><arg type="b" direction="out"/></method>
  <method name="AboutToShowGroup"><arg type="ai" direction="in"/><arg type="ai" direction="out"/><arg type="ai" direction="out"/></method>
  <signal name="ItemsPropertiesUpdated"><arg type="a(ia{sv})"/><arg type="a(ias)"/></signal>
  <signal name="LayoutUpdated"><arg type="u"/><arg type="i"/></signal>
  <signal name="ItemActivationRequested"><arg type="i"/><arg type="u"/></signal>
  <property name="Version" type="u" access="read"/><property name="TextDirection" type="s" access="read"/>
  <property name="Status" type="s" access="read"/><property name="IconThemePath" type="as" access="read"/>
 </interface>
</node>`
