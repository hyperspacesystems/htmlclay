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

func TestGlobalShortcutsOutsideTheMacNeedTwoModifiers(t *testing.T) {
	for text, want := range map[string]bool{
		"Ctrl+C": false, "Cmd+S": false, "Alt+F": false, "Shift+A": false, "Ctrl+Space": false,
		"Ctrl+Shift+K": true, "Cmd+Alt+J": true, "Alt+Shift+M": true, "Ctrl+Shift+F2": true,
		"Ctrl+Alt+F2": false, "Cmd+Alt+F12": false,
	} {
		a, ok := ParseAccelerator(text)
		if !ok {
			t.Fatalf("%s did not parse", text)
		}
		if got := a.GlobalAllowedOn("linux"); got != want {
			t.Errorf("GlobalAllowedOn(linux) for %s = %v, want %v", text, got, want)
		}
	}
	for _, text := range []string{"Ctrl+C", "Cmd+C", "Ctrl+Alt+F2"} {
		a, _ := ParseAccelerator(text)
		if a.GlobalAllowedOn("darwin") != a.GlobalAllowed() {
			t.Errorf("the Mac's rule changed for %s", text)
		}
	}
}

func TestMenuShortcutsOutsideTheMacRefuseCtrlReservedKeys(t *testing.T) {
	for text, want := range map[string]bool{
		"Ctrl+Q": false, "Ctrl+W": false, "Ctrl+H": false, "Ctrl+M": false,
		"Cmd+Q": false, "CmdOrCtrl+W": false, "Alt+S": false, "Shift+S": false,
		"Ctrl+S": true, "Ctrl+Shift+Q": true, "Ctrl+Alt+W": true,
	} {
		a, ok := ParseAccelerator(text)
		if !ok {
			t.Fatalf("%s did not parse", text)
		}
		if got := a.MenuAllowedOn("linux"); got != want {
			t.Errorf("MenuAllowedOn(linux) for %s = %v, want %v", text, got, want)
		}
	}
	for _, text := range []string{"Ctrl+Q", "Cmd+Q", "Ctrl+S"} {
		a, _ := ParseAccelerator(text)
		if a.MenuAllowedOn("darwin") != a.MenuAllowed() {
			t.Errorf("the Mac's menu rule changed for %s", text)
		}
	}
}
