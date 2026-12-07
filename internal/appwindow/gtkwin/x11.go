//go:build linux

package gtkwin

import (
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

// xlib is the little of libX11 GTK 4 needs here: GTK 4 dropped keep-above
// and the urgency hint, and an X11 window manager still takes both as a
// _NET_WM_STATE message. It loads only when asked, on GTK 4 under X11.
var xlib struct {
	once        sync.Once
	ok          bool
	internAtom  func(display uintptr, name string, onlyIfExists int32) uintptr
	defaultRoot func(display uintptr) uintptr
	sendEvent   func(display, window uintptr, propagate int32, mask int64, event unsafe.Pointer) int32
	flush       func(display uintptr) int32
}

func loadXlib() bool {
	xlib.once.Do(func() {
		x, err := purego.Dlopen("libX11.so.6", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			return
		}
		gtk, err := purego.Dlopen("libgtk-4.so.1", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			return
		}
		xlib.ok = bind(x, []symbol{
			{&xlib.internAtom, "XInternAtom"}, {&xlib.defaultRoot, "XDefaultRootWindow"},
			{&xlib.sendEvent, "XSendEvent"}, {&xlib.flush, "XFlush"},
		}) == nil && bind(gtk, []symbol{
			{&gdkX11SurfaceGetXid, "gdk_x11_surface_get_xid"}, {&gdkX11DisplayGetXdisplay, "gdk_x11_display_get_xdisplay"},
		}) == nil
	})
	return xlib.ok
}

// netWMState asks the window manager to add or remove one state of the
// window (an EWMH ClientMessage to the root window). It needs the window on
// screen; onMapped sends always-on-top again each time GTK maps it.
func (d *Driver) netWMState(add bool, state string) {
	netWMStateWindow(d.win, add, state)
}

func netWMStateWindow(win uintptr, add bool, state string) {
	if win == 0 || !gtk4 || !loadXlib() {
		return
	}
	surface := gtkNativeGetSurface(win)
	if surface == 0 {
		return
	}
	display := gdkX11DisplayGetXdisplay(gdkDisplayGetDefault())
	var ev [24]uint64 // XEvent; XClientMessageEvent's fields at their LP64 offsets
	ev[0] = 33        // ClientMessage
	ev[3] = uint64(display)
	ev[4] = uint64(gdkX11SurfaceGetXid(surface))
	ev[5] = uint64(xlib.internAtom(display, "_NET_WM_STATE", 0))
	ev[6] = 32 // format
	if add {
		ev[7] = 1 // _NET_WM_STATE_ADD; 0 removes
	}
	ev[8] = uint64(xlib.internAtom(display, state, 0))
	ev[10] = 1 // the request comes from an application
	const substructure = 1<<20 | 1<<19
	xlib.sendEvent(display, xlib.defaultRoot(display), 0, substructure, unsafe.Pointer(&ev[0]))
	xlib.flush(display)
}

func onMapped(win, data uintptr) uintptr {
	if d := cur; d.above {
		netWMStateWindow(win, true, "_NET_WM_STATE_ABOVE")
	}
	return 0
}
