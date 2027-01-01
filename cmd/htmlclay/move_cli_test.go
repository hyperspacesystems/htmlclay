package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/localimport"
)

// fakeLocal writes a stand-in Hyperclay Local data folder: a plain folder, a
// synced one, and a receipt saying an earlier run moved a third.
func fakeLocal(t *testing.T) (configDir, userData, plain, studio string) {
	t.Helper()
	scratch := t.TempDir()
	configDir, userData = filepath.Join(scratch, "config"), filepath.Join(scratch, "Hyperclay Local")
	plain, studio = filepath.Join(scratch, "Recipes"), filepath.Join(scratch, "Studio")
	done := filepath.Join(scratch, "Moved")
	for _, dir := range []string{configDir, plain, studio, done} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeTestFile(t, filepath.Join(userData, "settings.json"), fmt.Sprintf(`{"settingsVersion":2,"deviceId":"d","roots":[`+
		`{"id":"r-plain","kind":"plain","path":%q,"port":4321},{"id":"r-studio","kind":"team","path":%q,"port":4322},{"id":"r-done","kind":"plain","path":%q,"port":4323}],`+
		`"syncSessions":[{"id":"s-studio","rootId":"r-studio","accountId":40,"kind":"team","legacyMetaDir":null}]}`, plain, studio, done))
	writeTestFile(t, filepath.Join(configDir, "local-import.json"), fmt.Sprintf(`{"v":1,"source":%q,"roots":[{"localRootId":"r-done","path":%q,"folderId":"f1","sessionId":"","localPort":4323,"state":"done"}]}`, userData, done))
	return configDir, userData, plain, studio
}

// treeSums is every file under dirs with its bytes' hash, to prove a command wrote nothing.
func treeSums(t *testing.T, dirs ...string) map[string][32]byte {
	t.Helper()
	sums := map[string][32]byte{}
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			data, err := os.ReadFile(path)
			sums[path] = sha256.Sum256(data)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return sums
}

// TestMoveStatusShowsAndChangesNothing guards hyperclay move status: it names
// every Hyperclay Local folder with what a move would do, asks for the sync key
// a synced folder needs, and writes nothing and sends nothing to Hyperclay Desktop.
// Bug it catches: status saving the receipt, or reaching the running app.
func TestMoveStatusShowsAndChangesNothing(t *testing.T) {
	configDir, userData, plain, studio := fakeLocal(t)
	before := treeSums(t, configDir, userData)
	si := &fakeInstance{}
	var stdout, stderr bytes.Buffer
	if code := runMove(si, configDir, userData, []string{"status"}, strings.NewReader(""), &stdout, &stderr); code != serveExitOK {
		t.Fatalf("status exit %d: %s%s", code, stdout.String(), stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{
		appcore.TextMoveHeader,
		fmt.Sprintf("  Recipes (%s, port 4321): %s", plain, appcore.TextMoveWillMove),
		fmt.Sprintf("  Studio (%s, port 4322%s): %s", studio, appcore.TextMoveSynced, appcore.TextMoveWillMove),
		"  Moved (",
		appcore.TextMoveMoved,
		appcore.TextMoveNeedsKey,
		appcore.TextMoveWhatChanges,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("status printed %q, want %q in it", out, want)
		}
	}
	if len(si.frames) != 0 {
		t.Fatalf("status sent %q to Hyperclay Desktop", si.frames)
	}
	after := treeSums(t, configDir, userData)
	if fmt.Sprint(before) != fmt.Sprint(after) {
		t.Fatalf("status changed files: before %d, after %d", len(before), len(after))
	}

	stdout.Reset()
	empty := t.TempDir()
	if code := runMove(si, configDir, empty, []string{"status"}, strings.NewReader(""), &stdout, &stderr); code != serveExitOK || !strings.Contains(stdout.String(), appcore.TextMoveNothing) {
		t.Fatalf("with no Hyperclay Local status = %d %q", code, stdout.String())
	}
}

// TestMoveStatusSaysWhyItCannotRead guards what move status and move start
// say when Hyperclay Local's settings are there but unusable: settings from
// before Local's version 2 ask the person to open Hyperclay Local once, and
// settings that cannot be read fail with the reason on stderr. Bug it catches:
// both printing "Hyperclay Local has no folders to move" to a person whose
// folders are all still there.
func TestMoveStatusSaysWhyItCannotRead(t *testing.T) {
	configDir, userData, _, _ := fakeLocal(t)
	settings := filepath.Join(userData, "settings.json")
	si := &fakeInstance{}
	var stdout, stderr bytes.Buffer

	writeTestFile(t, settings, `{"settingsVersion":1,"roots":[]}`)
	if code := runMove(si, configDir, userData, []string{"status"}, strings.NewReader(""), &stdout, &stderr); code != serveExitOK ||
		!strings.Contains(stdout.String(), appcore.TextMoveOldSettings) || strings.Contains(stdout.String(), appcore.TextMoveNothing) {
		t.Fatalf("status with old settings = %d %q", code, stdout.String())
	}
	if code := runMove(si, configDir, userData, []string{"start"}, strings.NewReader("y\n"), &stdout, &stderr); code != serveExitRefused || len(si.frames) != 0 {
		t.Fatalf("start with old settings = %d with frames %q, want refused and none", code, si.frames)
	}

	stdout.Reset()
	stderr.Reset()
	writeTestFile(t, settings, `{"settingsVersion":2,"roots":[`)
	for _, args := range [][]string{{"status"}, {"start"}} {
		if code := runMove(si, configDir, userData, args, strings.NewReader("y\n"), &stdout, &stderr); code != serveExitFailed ||
			strings.Contains(stdout.String(), appcore.TextMoveNothing) || !strings.Contains(stderr.String(), "reading Hyperclay Local's settings") {
			t.Fatalf("%s with unreadable settings = %d, stdout %q, stderr %q", args[0], code, stdout.String(), stderr.String())
		}
	}
	if len(si.frames) != 0 {
		t.Fatalf("unreadable settings sent %q to Hyperclay Desktop", si.frames)
	}
}

// TestMoveStartAsksBeforeItMoves guards hyperclay move start: it prints what
// will change, sends nothing until the person answers yes, names the one
// folder --folder chose, and refuses a folder Hyperclay Local does not have.
// Bug it catches: a start that moves before asking, or moves every folder
// when one was named.
func TestMoveStartAsksBeforeItMoves(t *testing.T) {
	configDir, userData, _, studio := fakeLocal(t)
	si := &fakeInstance{answers: []string{"done " + appcore.TextMoveStarted, "done " + appcore.TextMoveLocalQuit}}
	var stdout, stderr bytes.Buffer
	if code := runMove(si, configDir, userData, []string{"start", "--folder", studio}, strings.NewReader("n\n"), &stdout, &stderr); code != serveExitRefused || len(si.frames) != 0 {
		t.Fatalf("no: exit %d with frames %q, want refused and none", code, si.frames)
	}
	if !strings.Contains(stdout.String(), appcore.TextMoveWhatChanges) || strings.Contains(stdout.String(), "Recipes") {
		t.Fatalf("start printed %q, want only Studio and what changes", stdout.String())
	}
	if code := runMove(si, configDir, userData, []string{"start", "--folder", studio}, strings.NewReader("y\n"), &stdout, &stderr); code != serveExitOK {
		t.Fatalf("yes: exit %d: %s", code, stderr.String())
	}
	if want := "move-start " + base64.RawURLEncoding.EncodeToString([]byte(studio)); len(si.frames) != 1 || si.frames[0] != want {
		t.Fatalf("frames = %q, want %q", si.frames, want)
	}
	stderr.Reset()
	if code := runMove(si, configDir, userData, []string{"start", "--folder", filepath.Join(t.TempDir(), "elsewhere")}, strings.NewReader("y\n"), &stdout, &stderr); code != serveExitUsage || len(si.frames) != 1 {
		t.Fatalf("unknown folder: exit %d with %d frames", code, len(si.frames))
	}
	if code := runMove(si, configDir, userData, []string{"quit-local"}, strings.NewReader(""), &stdout, &stderr); code != serveExitOK || si.frames[1] != "move-quit-local" {
		t.Fatalf("quit-local: exit %d with frames %q", code, si.frames)
	}
	if code := runMove(si, configDir, userData, []string{"start", "--everything"}, strings.NewReader(""), &stdout, &stderr); code != serveExitUsage {
		t.Fatalf("a bad flag: exit %d, want usage", code)
	}
}

// TestMoveStartFrameMovesOnlyTheNamedFolder guards the running app's half: a
// start frame naming one folder moves that folder and leaves the other with
// Hyperclay Local. Bug it catches: the frame's path ignored, so every offered
// folder moves.
func TestMoveStartFrameMovesOnlyTheNamedFolder(t *testing.T) {
	a, userData, _ := moveReviewApp(t)
	first, second := filepath.Join(a.rt.home, "Recipes"), filepath.Join(a.rt.home, "Notes")
	writeTestFile(t, filepath.Join(first, "index.html"), "<p>r</p>")
	writeTestFile(t, filepath.Join(second, "index.html"), "<p>n</p>")
	writeTestFile(t, filepath.Join(userData, "settings.json"), fmt.Sprintf(`{"settingsVersion":2,"deviceId":"d","roots":[`+
		`{"id":"r-first","kind":"plain","path":%q,"port":%d},{"id":"r-second","kind":"plain","path":%q,"port":%d}],"syncSessions":[]}`,
		first, freeLoopbackPort(t), second, freeLoopbackPort(t)))
	answer := a.handleMoveCommand("move-start", []string{base64.RawURLEncoding.EncodeToString([]byte(first))})
	if !strings.HasPrefix(answer, "done ") {
		t.Fatalf("answer = %q, want done", answer)
	}
	receipt, err := localimport.LoadReceipt(a.moveReceiptFile(), userData)
	if err != nil {
		t.Fatal(err)
	}
	if r := receipt.Root("r-first"); r == nil || r.State != localimport.StateDone {
		t.Fatalf("first folder receipt = %+v, want done", r)
	}
	if r := receipt.Root("r-second"); r != nil {
		t.Fatalf("second folder receipt = %+v, want untouched", r)
	}
	if answer := a.handleMoveCommand("move-start", []string{base64.RawURLEncoding.EncodeToString([]byte(filepath.Join(a.rt.home, "Elsewhere")))}); !strings.HasPrefix(answer, "refused "+appcore.RefuseNoSuchFolder) {
		t.Fatalf("an unknown folder answered %q", answer)
	}
}
