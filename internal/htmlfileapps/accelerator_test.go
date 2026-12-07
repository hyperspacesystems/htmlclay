package htmlfileapps

import "testing"

func TestAcceleratorsParseToOneNameAndKeepReservedKeys(t *testing.T) {
	tests := []struct {
		input  string
		ok     bool
		name   string
		global bool
		menu   bool
	}{
		{"CmdOrCtrl+Shift+J", true, "⇧⌘J", true, true},
		{"shift+cmd+j", true, "⇧⌘J", true, true},
		{"Cmd+C", true, "⌘C", false, true},
		{"Shift+J", true, "⇧J", false, false},
		{"Ctrl+Alt+Space", true, "⌃⌥Space", true, true},
		{"Cmd+Alt+Esc", true, "⌥⌘⎋", false, true},
		{"Cmd+Shift+Q", true, "⇧⌘Q", false, true},
		{"Ctrl+Cmd+Q", true, "⌃⌘Q", false, true},
		{"Cmd+Q", true, "⌘Q", false, false},
		{"Cmd+Shift+F5", true, "⇧⌘F5", true, true},
		{"Cmd+Cmd+J", false, "", false, false},
		{"Hyper+J", false, "", false, false},
		{"Cmd+", false, "", false, false},
		{"", false, "", false, false},
		{"Cmd+Shift+JJ", false, "", false, false},
	}
	for _, tt := range tests {
		a, ok := ParseAccelerator(tt.input)
		if ok != tt.ok {
			t.Errorf("%q: ParseAccelerator ok = %v, want %v", tt.input, ok, tt.ok)
			continue
		}
		if !ok {
			continue
		}
		if got := a.String(); got != tt.name {
			t.Errorf("%q: String() = %q, want %q", tt.input, got, tt.name)
		}
		if got := a.GlobalAllowed(); got != tt.global {
			t.Errorf("%q: GlobalAllowed() = %v, want %v", tt.input, got, tt.global)
		}
		if got := a.MenuAllowed(); got != tt.menu {
			t.Errorf("%q: MenuAllowed() = %v, want %v", tt.input, got, tt.menu)
		}
	}
}
