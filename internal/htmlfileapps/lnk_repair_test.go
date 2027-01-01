package htmlfileapps

import (
	"os"
	"path/filepath"
	"testing"
)

// A shortcut that starts the right program with arguments an older Hyperclay Desktop
// wrote is rewritten as well, and one that already matches is left alone.
// Bug that fails it: comparing only the target (deferred W2 item), which keeps
// a shortcut whose arguments no longer open the app.
func TestRepairLNKFixesStaleArguments(t *testing.T) {
	target := `C:\Users\tester\AppData\Local\Programs\Hyperclay Desktop\htmlclay.exe`
	want := LNKSpec{Target: target, Arguments: "--app " + lnkTestID, WorkingDir: filepath.Dir(target), Name: "Notes", AppUserModel: WindowsAppID(lnkTestID)}
	stale := want
	stale.Arguments = "--app-window " + lnkTestID
	path := filepath.Join(t.TempDir(), "Notes.lnk")
	data, err := BuildLNK(stale)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, err := RepairLNK(path, want, lnkTestID); err != nil || !changed {
		t.Fatalf("repair of stale arguments = %v, %v, want a rewrite", changed, err)
	}
	fixed, _ := os.ReadFile(path)
	back, err := ParseLNK(fixed)
	if err != nil {
		t.Fatal(err)
	}
	if back.Arguments != want.Arguments || back.Target != target {
		t.Fatalf("repaired shortcut = %+v", back)
	}
	if changed, err := RepairLNK(path, want, lnkTestID); err != nil || changed {
		t.Fatalf("a matching shortcut = %v, %v, want nothing to do", changed, err)
	}
}
