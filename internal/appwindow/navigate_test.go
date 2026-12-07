package appwindow

import (
	"bytes"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

type navigationCase struct {
	Name         string   `json:"name"`
	Origin       string   `json:"origin"`
	DocumentPath string   `json:"documentPath"`
	Owner        string   `json:"owner"`
	Reach        []string `json:"reach"`
	Target       string   `json:"target"`
	MainFrame    bool     `json:"mainFrame"`
	Gesture      bool     `json:"gesture"`
	Want         string   `json:"want"`
}

// Navigate answers the four actions from the shared navigation-cases.json
// table, and the Swift test copy stays byte-identical to Go's fixture. Bugs
// that fail it: opening an outside address without a click, letting a subframe
// load a sibling on the app's origin or an unlisted origin in an elsewhere app,
// opening an unlisted address in an elsewhere app without asking, failing to
// match history.pushState sub-paths, allowing dot-segment or %2f/%5c traversal
// onto a sibling file, or changing one copy of navigation-cases.json without
// running scripts/export-shell-fixtures.sh.
func TestNavigate(t *testing.T) {
	srcPath := filepath.Join("testdata", "navigation-cases.json")
	raw, err := os.ReadFile(srcPath)
	if err != nil {
		t.Fatal(err)
	}
	swiftPath := filepath.Join("..", "..", "macos", "Tests", "HTMLFileAppTests", "Fixtures", "navigation-cases.json")
	swiftRaw, err := os.ReadFile(swiftPath)
	if err != nil {
		t.Fatalf("read %s: %v (run scripts/export-shell-fixtures.sh)", swiftPath, err)
	}
	if !bytes.Equal(raw, swiftRaw) {
		t.Fatalf("%s differs from %s — run scripts/export-shell-fixtures.sh", swiftPath, srcPath)
	}

	var cases []navigationCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("navigation-cases.json has no cases")
	}
	for _, c := range cases {
		var target *url.URL
		if c.Target != "" {
			u, err := url.Parse(c.Target)
			if err == nil {
				target = u
			}
		}
		got := Navigate(NavRequest{
			Origin:       c.Origin,
			DocumentPath: c.DocumentPath,
			Owner:        c.Owner,
			Reach:        c.Reach,
			Target:       target,
			MainFrame:    c.MainFrame,
			Gesture:      c.Gesture,
		}).String()
		if got != c.Want {
			t.Errorf("%s (%q): got %s, want %s", c.Name, c.Target, got, c.Want)
		}
	}
	if got := Navigate(NavRequest{Origin: "http://htmlclay-fig.localhost:1212", DocumentPath: "/notes.html", MainFrame: true}); got != Cancel {
		t.Fatalf("nil Target = %s, want Cancel", got)
	}
}
