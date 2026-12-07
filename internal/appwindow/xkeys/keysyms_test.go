package xkeys

import (
	"strconv"
	"testing"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

func TestEveryAcceleratorKeyHasAKeysym(t *testing.T) {
	keys := []string{"Space", "Return", "Escape", "Up", "Down", "Left", "Right", "-", "=", "[", "]", ";", "'", ",", ".", "/", "\\", "`"}
	for c := 'A'; c <= 'Z'; c++ {
		keys = append(keys, string(c))
	}
	for c := '0'; c <= '9'; c++ {
		keys = append(keys, string(c))
	}
	for n := 1; n <= 12; n++ {
		keys = append(keys, "F"+strconv.Itoa(n))
	}
	for _, k := range keys {
		a, ok := htmlfileapps.ParseAccelerator("Ctrl+" + k)
		if !ok || a.Key != k {
			t.Fatalf("Ctrl+%s parsed as %+v, %v", k, a, ok)
		}
		if _, _, ok := KeysymOf(a.Key); !ok {
			t.Errorf("%s has no keysym", k)
		}
	}
	for key, want := range map[string]uint32{"Q": 'q', "7": '7', "F1": 0xffbe, "F12": 0xffc9, "=": 0x3d, "Return": 0xff0d, "Space": 0x20} {
		if got, _, _ := KeysymOf(key); got != want {
			t.Errorf("KeysymOf(%q) = %#x, want %#x", key, got, want)
		}
	}
	if _, _, ok := KeysymOf("F13"); ok {
		t.Error("F13 is not an accelerator key")
	}
}
