//go:build !windows

package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
)

// filePage is one file call from the page's tab, decoded.
func filePage(t *testing.T, a *app, page, root, method string, args map[string]any) map[string]any {
	t.Helper()
	body, err := json.Marshal(map[string]any{"method": method, "args": args})
	if err != nil {
		t.Fatal(err)
	}
	return callPage(t, a, pageRef(page, root), string(body))
}

// TestATabWithTheAnyCommandAnswerGetsTheFileMethods asks once, naming the call
// and its file, and then answers every method as an app window does. Bugs that
// fail it: a file call answered as a run, a question that does not say what the
// page wants, or a worker with no Trash.
func TestATabWithTheAnyCommandAnswerGetsTheFileMethods(t *testing.T) {
	a, page := pageTestApp(t)
	dir := filepath.Join(a.rt.home, "notes")
	note := filepath.Join(dir, "a.txt")
	if use := callPage(t, a, pageRef(page, ""), `{"method":"use"}`); use["ok"] != true || use["value"].(map[string]any)["files"] != true {
		t.Fatalf("use = %v, want it to say the file methods are here", use)
	}
	asked := answerAsks(t, a, askStep{appcore.RequestAppFullAccess, "allow", ""})
	if reply := filePage(t, a, page, "", "mkdir", map[string]any{"path": dir}); reply["ok"] != true {
		t.Fatalf("mkdir = %v, want ok", reply)
	}
	if q := <-asked; q.Action != "mkdir" || q.Target != dir || q.Detail != filepath.Base(page) {
		t.Fatalf("the question is %+v, want it to name mkdir, the folder and the page", q)
	}
	call := func(method string, args map[string]any) any {
		t.Helper()
		reply := filePage(t, a, page, "", method, args)
		if reply["ok"] != true {
			t.Fatalf("%s = %v, want ok", method, reply)
		}
		return reply["value"]
	}
	call("writeText", map[string]any{"path": note, "text": "one"})
	if data, _ := os.ReadFile(note); string(data) != "one" {
		t.Fatalf("the file holds %q, want one", data)
	}
	if got := call("readText", map[string]any{"path": note}); got != "one" {
		t.Fatalf("readText = %v, want one", got)
	}
	bytes := base64.StdEncoding.EncodeToString([]byte{0, 255, 7})
	call("writeBytes", map[string]any{"path": note, "bytes": bytes})
	if got := call("readBytes", map[string]any{"path": note}); got != bytes {
		t.Fatalf("readBytes = %v, want %s", got, bytes)
	}
	if got := call("stat", map[string]any{"path": note}).(map[string]any); got["name"] != "a.txt" || got["size"] != 3.0 {
		t.Fatalf("stat = %v, want a.txt of 3 bytes", got)
	}
	if got := call("list", map[string]any{"path": dir}).([]any); len(got) != 1 {
		t.Fatalf("list = %v, want one file", got)
	}
	if got := filePage(t, a, page, "", "remove", map[string]any{"path": filepath.Join(dir, "gone.txt")}); got["code"] != "io_error" {
		t.Fatalf("removing a missing file = %v, want io_error: unavailable means a worker with no Trash", got)
	}
	for _, c := range []struct{ path, code string }{
		{"notes/a.txt", "invalid"},
		{"~/notes/a.txt", "invalid"},
		{filepath.Join(a.rt.configDir, "settings.json"), "permission_denied"},
	} {
		if got := filePage(t, a, page, "", "readText", map[string]any{"path": c.path}); got["code"] != c.code {
			t.Fatalf("reading %s = %v, want %s", c.path, got, c.code)
		}
	}
	noQuestion(t, a)
}

// TestAOneCommandAnswerReachesNoFileMethod allows one command, for the page and
// then for its folder, and tries every file method at the page's own address and
// at its folder's. Each asks about any command, and a No leaves the file alone.
// Bug that fails it: a file call covered by an answer about one command.
func TestAOneCommandAnswerReachesNoFileMethod(t *testing.T) {
	a, page := pageTestApp(t)
	folder := filepath.Dir(page)
	note := filepath.Join(folder, "note.txt")
	if err := os.WriteFile(note, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"path": note, "text": "changed", "bytes": "AAAA"}
	for i, c := range []struct{ choice, root string }{{"allow-file", ""}, {"allow-folder", folder}} {
		clearQuiet(a)
		answerAsks(t, a, askStep{appcore.RequestRunCommand, c.choice, ""})
		id := "000000000000000" + string(rune('1'+i))
		if reply := runPage(t, a, page, c.root, id, "printf", c.choice); reply["ok"] != true {
			t.Fatalf("run = %v, want ok", reply)
		}
		for _, root := range []string{"", folder} {
			for _, method := range slices.Sorted(maps.Keys(fullAccessMethods)) {
				clearQuiet(a)
				answerAsks(t, a, askStep{appcore.RequestAppFullAccess, "deny", ""})
				if reply := filePage(t, a, page, root, method, args); reply["code"] != "dismissed" {
					t.Fatalf("%s with %s = %v, want it to ask about any command", method, c.choice, reply)
				}
			}
		}
	}
	if data, _ := os.ReadFile(note); string(data) != "mine" {
		t.Fatalf("the file holds %q, want it untouched", data)
	}
}

// TestRemovingAnAnswerEndsAFileCall removes the answer while a call waits on a
// file that never opens, and then lets a call through that its gate allowed just
// before. Bug that fails it: Remove ending only commands, or a call that starts
// after it.
func TestRemovingAnAnswerEndsAFileCall(t *testing.T) {
	a, page := pageTestApp(t)
	note := filepath.Join(filepath.Dir(page), "note.txt")
	pipe := filepath.Join(filepath.Dir(page), "pipe")
	if err := syscall.Mkfifo(pipe, 0o644); err != nil {
		t.Fatal(err)
	}
	answerAsks(t, a, askStep{appcore.RequestAppFullAccess, "allow", ""})
	if reply := filePage(t, a, page, "", "writeText", map[string]any{"path": note, "text": "one"}); reply["ok"] != true {
		t.Fatalf("writeText = %v, want ok", reply)
	}
	grant := onlyGrant(t, a)
	reading := make(chan map[string]any, 1)
	go func() { reading <- filePage(t, a, page, "", "readText", map[string]any{"path": pipe}) }()
	time.Sleep(300 * time.Millisecond)
	select {
	case reply := <-reading:
		t.Fatalf("the call on a file that never opens answered %v", reply)
	default:
	}
	if err := a.pageCommands().revoke(grant); err != nil {
		t.Fatal(err)
	}
	select {
	case reply := <-reading:
		if reply["code"] != "revoked" {
			t.Fatalf("the call = %v, want revoked", reply)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the call went on after its answer was removed")
	}
	op, _ := checkFile("writeText", json.RawMessage(`{"path":"`+note+`","text":"two"}`), a.rt.configDir)
	if _, code := a.pageCommands().fileOp(t.Context(), page, grant, op); code != "revoked" {
		t.Fatalf("a call let through before Remove answered %q, want revoked", code)
	}
	if data, _ := os.ReadFile(note); string(data) != "one" {
		t.Fatalf("the file holds %q, want one", data)
	}
	answerAsks(t, a, askStep{appcore.RequestAppFullAccess, "deny", ""})
	if reply := filePage(t, a, page, "", "readText", map[string]any{"path": note}); reply["code"] != "dismissed" {
		t.Fatalf("readText after Remove = %v, want it to ask again", reply)
	}
}

// TestAReloadLeavesAStuckFileCallBehind ends a call on a file that never opens
// by closing its tab, and reads another file at once. Remove still ends the
// stuck worker. Bug that fails it: the next call waiting behind the stuck one.
func TestAReloadLeavesAStuckFileCallBehind(t *testing.T) {
	a, page := pageTestApp(t)
	note := filepath.Join(filepath.Dir(page), "note.txt")
	pipe := filepath.Join(filepath.Dir(page), "pipe")
	if err := syscall.Mkfifo(pipe, 0o644); err != nil {
		t.Fatal(err)
	}
	answerAsks(t, a, askStep{appcore.RequestAppFullAccess, "allow", ""})
	if reply := filePage(t, a, page, "", "writeText", map[string]any{"path": note, "text": "one"}); reply["ok"] != true {
		t.Fatalf("writeText = %v, want ok", reply)
	}
	p, grant := a.pageCommands(), onlyGrant(t, a)
	stuck, _ := checkFile("readText", json.RawMessage(`{"path":"`+pipe+`"}`), a.rt.configDir)
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if _, code := p.fileOp(ctx, page, grant, stuck); code != "stopped" {
		t.Fatalf("the closed tab's call answered %q, want stopped", code)
	}
	p.mu.Lock()
	var left *pageFiles
	for _, f := range p.files {
		left = f
	}
	p.mu.Unlock()
	if left == nil {
		t.Fatal("Remove and quit have lost the stuck worker")
	}
	next, cancelNext := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancelNext()
	read, _ := checkFile("readText", json.RawMessage(`{"path":"`+note+`"}`), a.rt.configDir)
	if _, code := p.fileOp(next, page, grant, read); code != "" {
		t.Fatalf("the next call answered %q, want the file", code)
	}
	if err := p.revoke(grant); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the stuck worker to end", left.worker.gone)
}
