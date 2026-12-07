//go:build linux

package xkeys

import (
	"os"
	"testing"
	"time"

	"github.com/ebitengine/purego"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

func inline(fn func()) { fn() }

// fakePress types a combination through the XTEST extension, which Xvfb has,
// so the X server runs its grabs as for a real key.
func fakePress(t *testing.T, syms ...uintptr) {
	t.Helper()
	lib, err := purego.Dlopen("libXtst.so.6", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		t.Fatalf("libXtst is missing (the box fetch list has libxtst6): %v", err)
	}
	var fake func(display uintptr, code uint32, down int32, delay uint64) int32
	addr, err := purego.Dlsym(lib, "XTestFakeKeyEvent")
	if err != nil {
		t.Fatal(err)
	}
	purego.RegisterFunc(&fake, addr)
	display := xOpenDisplay(0)
	if display == 0 {
		t.Fatal("no X display for the fake keyboard")
	}
	codes := make([]uint32, len(syms))
	for i, s := range syms {
		codes[i] = uint32(xKeysymToKeycode(display, s))
		fake(display, codes[i], 1, 0)
	}
	for i := len(codes) - 1; i >= 0; i-- {
		fake(display, codes[i], 0, 0)
	}
	xSync(display, 0)
}

func TestGrabsConflictsAndPresses(t *testing.T) {
	if os.Getenv("DISPLAY") == "" {
		t.Skip("needs an X server; the box runs this under Xvfb and checks it passed")
	}
	t.Setenv("WAYLAND_DISPLAY", "")
	Prepare()
	a := Start(inline, func(string) {})
	pressed := make(chan string, 4)
	b := Start(inline, func(id string) { pressed <- id })
	if a == nil || b == nil {
		t.Fatal("Start opened no X connection")
	}
	combo := htmlfileapps.Accelerator{Ctrl: true, Alt: true, Key: "K"}
	if !a.Register("one", combo) {
		t.Fatal("a free combination was refused")
	}
	if b.Register("two", combo) {
		t.Fatal("a combination another program holds was granted")
	}
	a.Unregister("one")
	if !b.Register("two", combo) {
		t.Fatal("a released combination stayed taken")
	}
	if !b.Register("three", htmlfileapps.Accelerator{Cmd: true, Shift: true, Key: "J"}) {
		t.Fatal("Cmd+Shift+J (Ctrl+Shift+J on Linux) was refused")
	}
	fakePress(t, 0xffe3, 0xffe1, 'j') // Control_L, Shift_L, j
	select {
	case id := <-pressed:
		if id != "three" {
			t.Fatalf("pressed %q, want three", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a grabbed combination pressed nothing")
	}
}
