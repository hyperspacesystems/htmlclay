package xkeys

import "strconv"

var namedKeys = map[string]struct {
	sym  uint32
	name string
}{
	"Space": {0x20, "space"}, "Return": {0xff0d, "Return"}, "Escape": {0xff1b, "Escape"},
	"Up": {0xff52, "Up"}, "Down": {0xff54, "Down"}, "Left": {0xff51, "Left"}, "Right": {0xff53, "Right"},
	"-": {0x2d, "minus"}, "=": {0x3d, "equal"}, "[": {0x5b, "bracketleft"}, "]": {0x5d, "bracketright"},
	";": {0x3b, "semicolon"}, "'": {0x27, "apostrophe"}, ",": {0x2c, "comma"}, ".": {0x2e, "period"},
	"/": {0x2f, "slash"}, "\\": {0x5c, "backslash"}, "`": {0x60, "grave"},
}

// KeysymOf is the X keysym of an accelerator key as
// htmlfileapps.ParseAccelerator spells it ("Q", "5", "F5", "Return", "="),
// with GTK's name for it in accelerator text. Letters are their lower-case
// keysyms, which is what X and GDK report without Shift.
func KeysymOf(key string) (uint32, string, bool) {
	if k, ok := namedKeys[key]; ok {
		return k.sym, k.name, true
	}
	if len(key) == 1 {
		switch c := key[0]; {
		case c >= 'A' && c <= 'Z':
			lower := c + 'a' - 'A'
			return uint32(lower), string(rune(lower)), true
		case c >= '0' && c <= '9':
			return uint32(c), key, true
		}
	}
	if len(key) > 1 && key[0] == 'F' {
		if n, err := strconv.Atoi(key[1:]); err == nil && n >= 1 && n <= 12 {
			return 0xffbe + uint32(n-1), key, true
		}
	}
	return 0, "", false
}
