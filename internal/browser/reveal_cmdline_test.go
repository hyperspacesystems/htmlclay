package browser

import "testing"

// Guards Reveal on Windows for a path with a space: Explorer selects the file
// only when the quotes wrap the path alone (found in the Windows VM pass,
// where "My Projects" opened Documents instead). Fails when the switch and the
// path are quoted together, as Go's argument quoting does.
func TestRevealCommandLineQuotesOnlyThePath(t *testing.T) {
	got := revealCommandLine(`C:\Users\me\My Projects\notes.html`)
	want := `explorer /select,"C:\Users\me\My Projects\notes.html"`
	if got != want {
		t.Fatalf("revealCommandLine = %s, want %s", got, want)
	}
}
