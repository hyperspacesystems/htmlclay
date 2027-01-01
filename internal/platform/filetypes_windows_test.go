package platform

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows/registry"

	"github.com/panphora/htmlclay/internal/pagename"
)

func setChoice(t *testing.T, path, id string) {
	t.Helper()
	k, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.SET_VALUE)
	if err != nil {
		t.Fatalf("create %s: %v", path, err)
	}
	defer k.Close()
	if err := k.SetStringValue("ProgId", id); err != nil {
		t.Fatalf("set ProgId: %v", err)
	}
}

// It writes the current user's file associations, so it runs only on CI's
// throwaway Windows runner.
func TestStopOpeningClearsOurChoiceAndKeepsAnotherAppsOne(t *testing.T) {
	if os.Getenv("CI") == "" {
		t.Skip("changes this user's file associations; runs on CI only")
	}
	t.Cleanup(func() {
		for _, ending := range pagename.AppEndings {
			for _, path := range choiceKeys(ending) {
				_ = deleteTree(registry.CURRENT_USER, path)
			}
		}
		_ = unregisterFileTypes()
	})
	if err := registerFileTypes(filepath.Join(t.TempDir(), "htmlclay.exe"), FileTypeOptions{HTMLClay: true}); err != nil {
		t.Fatalf("register: %v", err)
	}
	if got := readFileTypes().Default; got != "htmlclay" {
		t.Fatalf("after registering: default = %q, want htmlclay", got)
	}
	if !keyExists(capabilitiesPath + `\FileAssociations`) {
		t.Fatal("registering did not list Hyperclay Desktop for Settings, Default apps")
	}
	ours, theirs := choiceKeys(".hyperclay")[1], choiceKeys(".htmlclay")[0]
	setChoice(t, ours, progID)
	setChoice(t, theirs, "Another.App")

	if err := stopOpening(); err != nil {
		t.Fatalf("stopOpening: %v", err)
	}

	if keyExists(ours) {
		t.Fatal("Stop opening left the choice that names Hyperclay Desktop")
	}
	if !keyExists(theirs) {
		t.Fatal("Stop opening deleted another app's choice; only Make default may")
	}
	for _, ending := range pagename.AppEndings {
		if classDefaultIs(ending, progID) {
			t.Fatalf("Stop opening left Hyperclay Desktop as the class default of %s", ending)
		}
	}
}
