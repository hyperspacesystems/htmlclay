package gtkwin

import "testing"

func TestAcceleratorsMatchAsLinuxPressesThem(t *testing.T) {
	accels := map[accel]string{}
	for text, id := range map[string]string{"CmdOrCtrl+Q": "quit", "CmdOrCtrl+Shift+=": "zoom-in", "CmdOrCtrl+Shift+G": "find-previous", "Ctrl+F5": "page:refresh", "Ctrl+Alt+F5": "page:alt-refresh", "Ctrl+Shift+1": "page:one"} {
		k, _, ok := accelOf(text)
		if !ok {
			t.Fatalf("%s did not parse", text)
		}
		accels[k] = id
	}
	for _, c := range []struct {
		name          string
		keyval, state uint32
		want          string
	}{
		{"Ctrl+q", 'q', modCtrl, "quit"},
		{"Ctrl+Q with Caps Lock on", 'Q', modCtrl | modLock, "quit"},
		{"Ctrl+Shift+= reports plus", '+', modCtrl | modShift, "zoom-in"},
		{"Ctrl+Shift+g reports G", 'G', modCtrl | modShift, "find-previous"},
		{"Ctrl+Shift+1 reports !", '!', modCtrl | modShift, "page:one"},
		{"Ctrl+F5", 0xffc2, modCtrl, "page:refresh"},
		{"Ctrl+F5 with Num Lock on", 0xffc2, modCtrl | 1<<4, "page:refresh"},
		{"Ctrl+Alt+F5 with GTK 3 Meta bit", 0xffc2, modCtrl | modAlt | modMeta, "page:alt-refresh"},
		{"plain q is typing", 'q', 0, ""},
		{"Shift+= is typing", '+', modShift, ""},
		{"Ctrl+Alt+q is another key", 'q', modCtrl | modAlt, ""},
		{"Super+Ctrl+q is another key", 'q', modCtrl | modSuper, ""},
		{"Meta+Ctrl+q without Alt is another key", 'q', modCtrl | modMeta, ""},
		{"Ctrl+= is not Ctrl+Shift+=", '=', modCtrl, ""},
	} {
		if got, _ := match(accels, c.keyval, c.state); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
	for text, want := range map[string]string{"CmdOrCtrl+Shift+=": "<Control><Shift>equal", "Alt+Ctrl+F5": "<Control><Alt>F5", "Cmd+Return": "<Control>Return"} {
		if _, label, _ := accelOf(text); label != want {
			t.Errorf("label of %s = %q, want %q", text, label, want)
		}
	}
	if _, _, ok := accelOf("Ctrl+Nope"); ok {
		t.Error("an unknown key parsed")
	}
}
