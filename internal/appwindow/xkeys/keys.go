//go:build linux

package xkeys

import (
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// X modifier bits.
const (
	shiftMask   = 1 << 0
	lockMask    = 1 << 1
	controlMask = 1 << 2
	mod1Mask    = 1 << 3 // Alt
	mod2Mask    = 1 << 4 // Num Lock on almost every layout
	mod4Mask    = 1 << 6 // Super
	keyPress    = 2
	grabAsync   = 1
)

// lockVariants: X matches a grab's modifiers exactly, so each combination is
// grabbed with and without Caps Lock and Num Lock.
var lockVariants = []uint32{0, lockMask, mod2Mask, lockMask | mod2Mask}

var (
	loadOnce sync.Once
	loaded   bool

	xInitThreads       func() int32
	xOpenDisplay       func(name uintptr) uintptr
	xDefaultRootWindow func(display uintptr) uintptr
	xConnectionNumber  func(display uintptr) int32
	xKeysymToKeycode   func(display, sym uintptr) uint8
	xGrabKey           func(display uintptr, code int32, mods uint32, window uintptr, ownerEvents, pointerMode, keyboardMode int32) int32
	xUngrabKey         func(display uintptr, code int32, mods uint32, window uintptr) int32
	xSync              func(display uintptr, discard int32) int32
	xPending           func(display uintptr) int32
	xNextEvent         func(display uintptr, event unsafe.Pointer) int32
	xSetErrorHandler   func(handler uintptr) uintptr
)

func load() bool {
	loadOnce.Do(func() {
		lib, err := purego.Dlopen("libX11.so.6", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			return
		}
		for _, s := range []struct {
			fn   any
			name string
		}{
			{&xInitThreads, "XInitThreads"}, {&xOpenDisplay, "XOpenDisplay"}, {&xDefaultRootWindow, "XDefaultRootWindow"},
			{&xConnectionNumber, "XConnectionNumber"}, {&xKeysymToKeycode, "XKeysymToKeycode"}, {&xGrabKey, "XGrabKey"},
			{&xUngrabKey, "XUngrabKey"}, {&xSync, "XSync"}, {&xPending, "XPending"}, {&xNextEvent, "XNextEvent"},
			{&xSetErrorHandler, "XSetErrorHandler"},
		} {
			addr, err := purego.Dlsym(lib, s.name)
			if err != nil {
				return
			}
			purego.RegisterFunc(s.fn, addr)
		}
		loaded = true
	})
	return loaded
}

func onX11() bool { return os.Getenv("WAYLAND_DISPLAY") == "" && os.Getenv("DISPLAY") != "" }

// Prepare makes Xlib safe to use from two threads. It must be Xlib's first
// call in the process, so the driver calls it before GTK starts.
func Prepare() {
	if onX11() && load() {
		xInitThreads()
	}
}

type grab struct{ code, mods uint32 }

type request struct {
	id   string
	a    htmlfileapps.Accelerator
	add  bool
	done chan bool
}

// Keys is one X connection holding the window's global shortcuts.
type Keys struct {
	display uintptr
	post    func(func())
	press   func(id string)
	wake    [2]int
	reqs    chan request
	grabs   map[grab]string // the loop goroutine's own
	byID    map[string]grab
}

// Start opens the connection, or returns nil where an app cannot grab keys:
// Wayland, no display, or no libX11.
func Start(post func(func()), press func(id string)) *Keys {
	if !onX11() || !load() {
		return nil
	}
	k := &Keys{post: post, press: press, reqs: make(chan request, 8), grabs: map[grab]string{}, byID: map[string]grab{}}
	if unix.Pipe2(k.wake[:], unix.O_CLOEXEC|unix.O_NONBLOCK) != nil {
		return nil
	}
	ready := make(chan bool)
	go k.loop(ready)
	if !<-ready {
		unix.Close(k.wake[0])
		unix.Close(k.wake[1])
		return nil
	}
	return k
}

// Register grabs the combination for id, or reports false when another
// program (or another of this window's shortcuts) holds it.
func (k *Keys) Register(id string, a htmlfileapps.Accelerator) bool {
	return k.ask(request{id: id, a: a, add: true})
}

func (k *Keys) Unregister(id string) { k.ask(request{id: id}) }

func (k *Keys) ask(r request) bool {
	r.done = make(chan bool, 1)
	k.reqs <- r
	unix.Write(k.wake[1], []byte{1})
	return <-r.done
}

func (k *Keys) loop(ready chan<- bool) {
	runtime.LockOSThread()
	k.display = xOpenDisplay(0)
	if k.display == 0 {
		ready <- false
		return
	}
	installErrorHandler(k.display)
	fd := xConnectionNumber(k.display)
	ready <- true
	event := make([]byte, 192) // XEvent
	fds := []unix.PollFd{{Fd: fd, Events: unix.POLLIN}, {Fd: int32(k.wake[0]), Events: unix.POLLIN}}
	drain := make([]byte, 64)
	for {
		for xPending(k.display) > 0 {
			xNextEvent(k.display, unsafe.Pointer(&event[0]))
			if *(*int32)(unsafe.Pointer(&event[0])) != keyPress {
				continue
			}
			// XKeyEvent on LP64: state at byte 80, keycode at 84.
			state := *(*uint32)(unsafe.Pointer(&event[80]))
			code := *(*uint32)(unsafe.Pointer(&event[84]))
			if id, ok := k.grabs[grab{code, state & (shiftMask | controlMask | mod1Mask | mod4Mask)}]; ok {
				k.post(func() { k.press(id) })
			}
		}
		for len(k.reqs) > 0 {
			r := <-k.reqs
			r.done <- k.apply(r)
		}
		unix.Poll(fds, -1)
		for {
			if n, err := unix.Read(k.wake[0], drain); n <= 0 || err != nil {
				break
			}
		}
	}
}

func (k *Keys) apply(r request) bool {
	if g, ok := k.byID[r.id]; ok {
		k.ungrab(g)
		delete(k.grabs, g)
		delete(k.byID, r.id)
	}
	if !r.add {
		return true
	}
	sym, _, ok := KeysymOf(r.a.Key)
	if !ok {
		return false
	}
	code := uint32(xKeysymToKeycode(k.display, uintptr(sym)))
	if code == 0 {
		return false
	}
	var mods uint32
	if r.a.Ctrl || r.a.Cmd {
		mods |= controlMask
	}
	if r.a.Alt {
		mods |= mod1Mask
	}
	if r.a.Shift {
		mods |= shiftMask
	}
	g := grab{code, mods}
	if _, taken := k.grabs[g]; taken {
		return false
	}
	failed.Store(0)
	root := xDefaultRootWindow(k.display)
	for _, lock := range lockVariants {
		xGrabKey(k.display, int32(code), mods|lock, root, 0, grabAsync, grabAsync)
	}
	xSync(k.display, 0)
	if failed.Swap(0) != 0 {
		k.ungrab(g)
		failed.Store(0)
		return false
	}
	k.grabs[g] = r.id
	k.byID[r.id] = g
	return true
}

func (k *Keys) ungrab(g grab) {
	root := xDefaultRootWindow(k.display)
	for _, lock := range lockVariants {
		xUngrabKey(k.display, int32(g.code), g.mods|lock, root)
	}
	xSync(k.display, 0)
}

// Xlib has one error handler per process, and its default one exits on the
// BadAccess a taken combination causes. Ours notes errors on the shortcut
// connection and passes every other connection's errors to the handler GDK
// installed before it.
var (
	handlerOnce sync.Once
	ours        atomic.Uintptr
	failed      atomic.Int32
	previous    uintptr
)

func installErrorHandler(display uintptr) {
	ours.Store(display)
	handlerOnce.Do(func() {
		previous = xSetErrorHandler(purego.NewCallback(onXError))
	})
}

func ptr(addr uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&addr)) }

func onXError(display, event uintptr) uintptr {
	if display == ours.Load() {
		failed.Store(int32(*(*uint8)(unsafe.Add(ptr(event), 32)))) // XErrorEvent.error_code
		return 0
	}
	if previous != 0 {
		r, _, _ := purego.SyscallN(previous, display, event)
		return r
	}
	return 0
}
