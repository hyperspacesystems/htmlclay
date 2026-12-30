package served

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Catches: a folder is listed with os.ReadDir, which on Windows refuses to have the folder renamed meanwhile.
func TestFoldersAreListedWithReadDir(t *testing.T) {
	sources, err := filepath.Glob("*.go")
	if err == nil && len(sources) == 0 {
		t.Skip("the source is not here, as on a virtual machine that only runs the tests")
	}
	if err != nil || len(sources) < 50 {
		t.Fatalf("%d source files, %v", len(sources), err)
	}
	for _, name := range sources {
		source, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(name, "_test.go") && strings.Contains(string(source), "os.ReadDir(") {
			t.Errorf("%s calls os.ReadDir; readDir lets the folder be renamed meanwhile", name)
		}
	}
}
