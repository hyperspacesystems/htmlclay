package sessionbind

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	claudeID = "3f2504e0-4f89-41d3-9a0c-0305e82c3301"
	agyID    = "9c858901-8a57-4791-81fe-4c455b099bc9"
)

// TestPutReplacesByPath guards the one-link-per-file rule: a second bind of the
// same file must replace the first, never leave two rows that disagree.
func TestPutReplacesByPath(t *testing.T) {
	dir := t.TempDir()
	store := Open(dir)
	path := filepath.Join(dir, "a.html")
	first, err := store.Put(Binding{Path: path, Kind: "claude", Session: claudeID, Source: "agent-lane"})
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if first.ID == "" || first.CreatedAt == "" {
		t.Fatalf("binding = %+v, want a minted id and creation time", first)
	}
	second, err := store.Put(Binding{Path: path, Kind: "agy", Session: agyID, Source: "cli"})
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if second.ID == first.ID {
		t.Fatalf("the second binding kept the first id %q", second.ID)
	}
	rows := store.List()
	if len(rows) != 1 {
		t.Fatalf("List = %+v, want one row for one path", rows)
	}
	if rows[0].Kind != "agy" || rows[0].Session != agyID {
		t.Fatalf("row = %+v, want the second binding", rows[0])
	}
}

// TestPutValidates guards the three checks that keep a bad binding out of the
// file, since a session id and a command reach a command line.
func TestPutValidates(t *testing.T) {
	dir := t.TempDir()
	store := Open(dir)
	path := filepath.Join(dir, "a.html")
	for _, bad := range []Binding{
		{Path: "relative/a.html", Kind: "claude", Session: claudeID},
		{Path: filepath.Join(dir, "bad\nname.html"), Kind: "claude", Session: claudeID},
		{Path: path, Kind: "codex", Session: claudeID},
		{Path: path, Kind: "claude", Session: "not-a-uuid"},
		{Path: path, Kind: "claude", Session: claudeID, OnNotify: "rm -rf /"},
		{Path: path, Kind: "claude", Session: claudeID, OnNotify: "rm -rf {path}"},
	} {
		if _, err := store.Put(bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("Put(%+v) = %v, want an invalid binding", bad, err)
		}
	}
	if rows := store.List(); len(rows) != 0 {
		t.Fatalf("List = %+v, want nothing stored", rows)
	}
	if ValidOnNotify("htmlfile collect {path}") == false || ValidOnNotify(DefaultOnNotify) == false {
		t.Fatal("ValidOnNotify refused the default command")
	}
	if ValidOnNotify("htmlfile collect {path}; rm -rf /") {
		t.Fatal("ValidOnNotify accepted a second command")
	}
}

// TestStoreReloadsWhenAnotherProcessWrites guards the command line: `htmlclay
// session bind` writes the file while Hyperclay Desktop is open, and the running app
// must answer the link it wrote without a restart.
func TestStoreReloadsWhenAnotherProcessWrites(t *testing.T) {
	dir := t.TempDir()
	store := Open(dir)
	path := filepath.Join(dir, "a.html")
	if _, ok := store.ForPath(path); ok {
		t.Fatal("an empty store answered a binding")
	}
	other := Open(dir)
	if _, err := other.Put(Binding{Path: path, Kind: "claude", Session: claudeID, Source: "cli"}); err != nil {
		t.Fatalf("Put from the second store: %v", err)
	}
	got, ok := store.ForPath(path)
	if !ok || got.Session != claudeID {
		t.Fatalf("ForPath = %+v %v, want the binding the second store wrote", got, ok)
	}
	if _, err := other.DeletePath(path); err != nil {
		t.Fatalf("DeletePath: %v", err)
	}
	if _, ok := store.ForPath(path); ok {
		t.Fatal("ForPath kept answering a binding another process deleted")
	}
}

// TestChangedSeesAnotherProcessWrite guards the host's watch on the file: a bind
// the command line writes is noticed once, even after another read took it in,
// and the store's own writes never.
func TestChangedSeesAnotherProcessWrite(t *testing.T) {
	dir := t.TempDir()
	store := Open(dir)
	if store.Changed() {
		t.Fatal("the first read reported a change")
	}
	path := filepath.Join(dir, "a.html")
	if _, err := Open(dir).Put(Binding{Path: path, Kind: "claude", Session: claudeID, Source: "cli"}); err != nil {
		t.Fatalf("Put from the second store: %v", err)
	}
	if _, ok := store.ForPath(path); !ok {
		t.Fatal("ForPath missed the binding the second store wrote")
	}
	if !store.Changed() {
		t.Fatal("Changed missed a binding another process wrote")
	}
	if store.Changed() {
		t.Fatal("Changed reported the same write twice")
	}
	if _, err := store.Put(Binding{Path: filepath.Join(dir, "b.html"), Kind: "agy", Session: agyID}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if store.Changed() {
		t.Fatal("Changed reported the store's own write")
	}
}

// TestStoreKeepsUnknownKeys guards a file a later Hyperclay Desktop wrote: this build
// rewrites the rows it knows and leaves every key it does not.
func TestStoreKeepsUnknownKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.html")
	other := filepath.Join(dir, "b.html")
	agentDir := filepath.Join(dir, "agent")
	if err := os.MkdirAll(agentDir, 0o700); err != nil {
		t.Fatal(err)
	}
	row, err := json.Marshal(map[string]any{
		"id":      "kept-row",
		"path":    path,
		"kind":    "claude",
		"session": claudeID,
		"future":  map[string]any{"lane": "b"},
	})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal([]json.RawMessage{row})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, "bindings.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	store := Open(dir)
	if _, err := store.Put(Binding{Path: other, Kind: "agy", Session: agyID}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	written, err := os.ReadFile(filepath.Join(agentDir, "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(written), `"future"`) || !strings.Contains(string(written), `"lane": "b"`) {
		t.Fatalf("bindings.json lost a key this build does not know:\n%s", written)
	}
}

// TestRebindFollowsMoves guards both renames a served folder can do: one file,
// and a folder holding bindings.
func TestRebindFollowsMoves(t *testing.T) {
	dir := t.TempDir()
	store := Open(dir)
	file := filepath.Join(dir, "a.html")
	moved := filepath.Join(dir, "b.html")
	if _, err := store.Put(Binding{Path: file, Kind: "claude", Session: claudeID}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := store.Rebind(file, moved); err != nil {
		t.Fatalf("Rebind: %v", err)
	}
	if _, ok := store.ForPath(file); ok {
		t.Fatal("the binding stayed at the old path")
	}
	if got, ok := store.ForPath(moved); !ok || got.Session != claudeID {
		t.Fatalf("ForPath(%s) = %+v %v, want the binding at its new path", moved, got, ok)
	}

	folder := filepath.Join(dir, "notes")
	inside := filepath.Join(folder, "deep", "c.html")
	if _, err := store.Put(Binding{Path: inside, Kind: "agy", Session: agyID}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	renamed := filepath.Join(dir, "archive")
	if err := store.Rebind(folder, renamed); err != nil {
		t.Fatalf("Rebind: %v", err)
	}
	want := filepath.Join(renamed, "deep", "c.html")
	if _, ok := store.ForPath(want); !ok {
		t.Fatalf("ForPath(%s) found nothing after the folder moved; rows = %+v", want, store.List())
	}

	// Collision: renaming a bound file over another bound file drops the
	// overwritten binding instead of leaving duplicate rows.
	oldTarget := filepath.Join(dir, "old.html")
	newSource := filepath.Join(dir, "new.html")
	if _, err := store.Put(Binding{Path: oldTarget, Kind: "claude", Session: claudeID}); err != nil {
		t.Fatalf("Put old: %v", err)
	}
	if _, err := store.Put(Binding{Path: newSource, Kind: "agy", Session: agyID}); err != nil {
		t.Fatalf("Put new: %v", err)
	}
	if err := store.Rebind(newSource, oldTarget); err != nil {
		t.Fatalf("Rebind collision: %v", err)
	}
	got, ok := store.ForPath(oldTarget)
	if !ok || got.Session != agyID {
		t.Fatalf("ForPath(%s) after overwrite = %+v %v, want moved session %s", oldTarget, got, ok, agyID)
	}
	count := 0
	for _, row := range store.List() {
		if row.Path == oldTarget {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("found %d rows for %s after collision rebind, want 1", count, oldTarget)
	}
}

// TestStoreCorruptFileNotWiped guards against silently overwriting bindings.json
// when the file on disk is corrupt JSON.
func TestStoreCorruptFileNotWiped(t *testing.T) {
	dir := t.TempDir()
	agentDir := filepath.Join(dir, "agent")
	if err := os.MkdirAll(agentDir, 0o700); err != nil {
		t.Fatal(err)
	}
	bad := []byte("{not valid json")
	file := filepath.Join(agentDir, "bindings.json")
	if err := os.WriteFile(file, bad, 0o600); err != nil {
		t.Fatal(err)
	}
	store := Open(dir)
	if _, err := store.Put(Binding{Path: filepath.Join(dir, "a.html"), Kind: "claude", Session: claudeID}); err == nil {
		t.Fatal("Put succeeded over a corrupt bindings.json")
	}
	after, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(bad) {
		t.Fatalf("corrupt bindings.json was overwritten: %q", after)
	}
}
