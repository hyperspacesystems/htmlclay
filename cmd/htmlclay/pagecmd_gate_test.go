//go:build darwin || linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/appworker"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/runner"
)

// writeTool is a program that prints its name and arguments.
func writeTool(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho \"$0 $*\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func writePage(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("<p>x</p>"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// runWith is a run call with any arguments a page may send.
func runWith(t *testing.T, a *app, page, root, id string, args map[string]any) map[string]any {
	t.Helper()
	args["id"] = id
	body, err := json.Marshal(map[string]any{"method": "run", "args": args})
	if err != nil {
		t.Fatal(err)
	}
	return callPage(t, a, pageRef(page, root), string(body))
}

func clearQuiet(a *app) {
	p := a.pageCommands()
	p.mu.Lock()
	p.quiet = map[string]time.Time{}
	p.mu.Unlock()
}

// TestAPageAllowedOneCommandCannotRunAnother allows one exact command and then
// tries every way a page has to run something else under that answer. Each one
// asks, and the person's No holds. Bug that fails it: an answer matched by the
// program alone, by the words the page wrote, or without its folder or
// environment.
func TestAPageAllowedOneCommandCannotRunAnother(t *testing.T) {
	a, page := pageTestApp(t)
	home := a.rt.home
	tool := writeTool(t, filepath.Join(home, "bin", "search"))
	other := writeTool(t, filepath.Join(home, "site", "sub", "search"))
	link := filepath.Join(home, "bin", "alias")
	if err := os.Symlink(tool, link); err != nil {
		t.Fatal(err)
	}
	asked := answerAsks(t, a, askStep{appcore.RequestRunCommand, "allow-file", ""})
	if reply := runWith(t, a, page, "", "0000000000000001", map[string]any{"command": "~/bin/search", "args": []string{"todo"}}); reply["ok"] != true {
		t.Fatalf("run = %v, want ok", reply)
	}
	if q := <-asked; q.Action != commandText([]string{tool, "todo"}) {
		t.Fatalf("the question shows %q, want the program's full path", q.Action)
	}
	// The same program by another way of writing it, and what the page may choose.
	for i, args := range []map[string]any{
		{"command": tool, "args": []string{"todo"}},
		{"command": "../bin/search", "args": []string{"todo"}},
		{"command": tool, "args": []string{"todo"}, "stdin": "words", "timeoutMs": 5000, "cwd": filepath.Dir(page)},
	} {
		if reply := runWith(t, a, page, "", "000000000000010"+string(rune('0'+i)), args); reply["ok"] != true {
			t.Fatalf("%v = %v, want it to run on the answer", args, reply)
		}
	}
	noQuestion(t, a)

	for i, c := range []struct {
		name, kind string
		args       map[string]any
	}{
		{"other arguments", appcore.RequestRunCommand, map[string]any{"command": tool, "args": []string{"done"}}},
		{"no arguments", appcore.RequestRunCommand, map[string]any{"command": tool}},
		{"arguments run together", appcore.RequestRunCommand, map[string]any{"command": tool, "args": []string{"to", "do"}}},
		{"a program of the same name", appcore.RequestRunCommand, map[string]any{"command": other, "args": []string{"todo"}}},
		{"a program of the same name, by a relative path", appcore.RequestRunCommand, map[string]any{"command": "sub/search", "args": []string{"todo"}}},
		{"a link to the program", appcore.RequestRunCommand, map[string]any{"command": link, "args": []string{"todo"}}},
		{"an environment variable", appcore.RequestAppFullAccess, map[string]any{"command": tool, "args": []string{"todo"}, "env": map[string]string{"BASH_ENV": other}}},
		{"another folder", appcore.RequestRunCommand, map[string]any{"command": tool, "args": []string{"todo"}, "cwd": filepath.Join(home, "site", "sub")}},
	} {
		clearQuiet(a)
		answerAsks(t, a, askStep{c.kind, "deny", ""})
		if reply := runWith(t, a, page, "", "000000000000020"+string(rune('0'+i)), c.args); reply["code"] != "dismissed" {
			t.Fatalf("%s = %v, want it to ask and the No to hold", c.name, reply)
		}
	}
}

// TestAProgramIsFoundBeforeTheQuestion looks on the login PATH first: a missing
// program is refused with no question, one installed since the last look is
// found, and another program that takes its place on the PATH asks again. Bug that
// fails it: asking about a name, so the answer follows whatever has that name, or
// a page that keeps calling a missing program starting a login shell each time.
func TestAProgramIsFoundBeforeTheQuestion(t *testing.T) {
	a, page := pageTestApp(t)
	first, second := filepath.Join(a.rt.home, "first"), filepath.Join(a.rt.home, "second")
	loginPath := "/usr/bin:/bin"
	t.Cleanup(runner.SetLoginPathForTest(func() string { return loginPath }))

	if reply := runPage(t, a, page, "", "0000000000000001", "clay-search"); reply["code"] != "invalid" || reply["message"] != commandNotFoundText() {
		t.Fatalf("a missing program = %v, want invalid with how to fix it", reply)
	}
	noQuestion(t, a)

	loginPath = first + ":" + second + ":/usr/bin:/bin"
	tool := writeTool(t, filepath.Join(second, "clay-search"))
	if reply := runPage(t, a, page, "", "0000000000000005", "clay-search"); reply["code"] != "invalid" {
		t.Fatalf("a second look right after the first = %v, want invalid without starting the login shell again", reply)
	}
	a.pageCommands().looked = time.Time{}
	asked := answerAsks(t, a, askStep{appcore.RequestRunCommand, "allow-file", ""})
	if reply := runPage(t, a, page, "", "0000000000000002", "clay-search"); reply["ok"] != true {
		t.Fatalf("run = %v, want ok", reply)
	}
	if q := <-asked; q.Action != tool || q.Target != "clay-search" {
		t.Fatalf("the question names %q as %q, want %s", q.Action, q.Target, tool)
	}

	shadow := writeTool(t, filepath.Join(first, "clay-search"))
	asked = answerAsks(t, a, askStep{appcore.RequestRunCommand, "deny", ""})
	if reply := runPage(t, a, page, "", "0000000000000003", "clay-search"); reply["code"] != "dismissed" {
		t.Fatalf("run = %v, want it to ask about the program now found first", reply)
	}
	if q := <-asked; q.Action != shadow {
		t.Fatalf("the question names %q, want %s", q.Action, shadow)
	}
	if reply := runPage(t, a, page, "", "0000000000000004", "not-installed"); reply["code"] != "dismissed" {
		t.Fatalf("a missing program in the quiet minute = %v, want dismissed, so a page learns nothing", reply)
	}
}

// TestACommandReadsItsHTMLFile gives the command the real path of the HTML file
// that asked, whatever path the page was opened by. Bug that fails it: a tool
// shared by a folder's pages not knowing which one called it.
func TestACommandReadsItsHTMLFile(t *testing.T) {
	a, page := pageTestApp(t)
	link := filepath.Join(a.rt.home, "link.html")
	if err := os.Symlink(page, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HTMLCLAY_FILE", "/stale.html")
	lines, stop := pageEventsFor(t, a, page)
	defer stop()
	answerAsks(t, a, askStep{appcore.RequestRunCommand, "allow-file", ""})
	if reply := runPage(t, a, link, "", "0000000000000001", "/bin/sh", "-c", `printf %s "$HTMLCLAY_FILE"`); reply["ok"] != true {
		t.Fatalf("run = %v, want ok", reply)
	}
	if out := nextEvent(t, lines, "stdout"); out.Data != page {
		t.Fatalf("HTMLCLAY_FILE is %q, want %q", out.Data, page)
	}
}

// TestAFolderAnswerCoversTheFolderThePageIsIn allows a command for a folder and
// runs it from other HTML files. A served folder covers its subfolders; a file
// opened by itself covers only the files beside it. A file someone else made
// still asks for itself, and cannot answer for the folder. Bug that fails it: the
// answer kept for the page's own folder inside a served one, or reaching a
// download.
func TestAFolderAnswerCoversTheFolderThePageIsIn(t *testing.T) {
	for _, served := range []bool{true, false} {
		a, _ := pageTestApp(t)
		folder := filepath.Join(a.rt.home, "kit")
		page := writePage(t, filepath.Join(folder, "pages", "a.html"))
		beside := writePage(t, filepath.Join(folder, "pages", "b.html"))
		below := writePage(t, filepath.Join(folder, "pages", "sub", "c.html"))
		above := writePage(t, filepath.Join(folder, "d.html"))
		root, want := "", "pages"
		if served {
			root, want = folder, "kit"
		}
		asked := answerAsks(t, a, askStep{appcore.RequestRunCommand, "allow-folder", ""})
		if reply := runPage(t, a, page, root, "0000000000000001", "printf", "hi"); reply["ok"] != true {
			t.Fatalf("served %v: run = %v, want ok", served, reply)
		}
		if q := <-asked; q.Folder != want {
			t.Fatalf("served %v: the question offers folder %q, want %q", served, q.Folder, want)
		}
		if reply := runPage(t, a, beside, root, "0000000000000002", "printf", "hi"); reply["ok"] != true {
			t.Fatalf("served %v: the file beside = %v, want it to run on the folder's answer", served, reply)
		}
		noQuestion(t, a)
		for i, other := range []string{below, above} {
			if !served {
				answerAsks(t, a, askStep{appcore.RequestRunCommand, "deny", ""})
			}
			reply := runWith(t, a, other, root, "000000000000001"+string(rune('0'+i)), map[string]any{"command": "printf", "args": []string{"hi"}, "cwd": filepath.Dir(page)})
			if served && reply["ok"] != true || !served && reply["code"] != "dismissed" {
				t.Fatalf("served %v: %s = %v", served, filepath.Base(other), reply)
			}
		}
		if served {
			continue
		}
		markDownloaded(t, beside)
		asked = answerAsks(t, a, askStep{appcore.RequestRunCommand, "allow-file", confirm.TypedPhrase})
		if reply := runPage(t, a, beside, root, "0000000000000003", "printf", "hi"); reply["ok"] != true {
			t.Fatalf("a download in the folder = %v, want ok once the phrase is typed", reply)
		}
		if q := <-asked; !q.Typed || q.Folder != "" || slices.Contains(q.Answers, "allow-folder") {
			t.Fatalf("the question for a download is %+v, want it typed and with no folder to allow", q)
		}
	}
}

// TestAnAllowedCommandNeverWaitsOnAQuestion runs an allowed command while the
// page's question about another one is open. Bug that fails it: a dashboard's
// allowed tools hanging until the person answers about a new one.
func TestAnAllowedCommandNeverWaitsOnAQuestion(t *testing.T) {
	a, page := pageTestApp(t)
	answerAsks(t, a, askStep{appcore.RequestRunCommand, "allow-file", ""})
	if reply := runPage(t, a, page, "", "0000000000000001", "printf", "hi"); reply["ok"] != true {
		t.Fatalf("run = %v, want ok", reply)
	}
	open := make(chan map[string]any, 1)
	go func() { open <- runPage(t, a, page, "", "0000000000000002", "printf", "new") }()
	waitFor(t, "the question about the new command", func() bool { return len(a.registry().Pending()) == 1 })
	allowed := make(chan map[string]any, 1)
	go func() { allowed <- runPage(t, a, page, "", "0000000000000003", "printf", "hi") }()
	select {
	case reply := <-allowed:
		if reply["ok"] != true {
			t.Fatalf("the allowed command = %v, want ok", reply)
		}
	case <-time.After(5 * time.Second):
		t.Error("the allowed command waited on a question about another one")
	}
	answerAsks(t, a, askStep{appcore.RequestRunCommand, "deny", ""})
	<-open
}

// TestAnyCommandIsAskedOnItsOwn goes from the one-command question to the one
// about any command, and keeps that wider answer only from the second. Bug that
// fails it: the link in the first question already allowing everything.
func TestAnyCommandIsAskedOnItsOwn(t *testing.T) {
	a, page := pageTestApp(t)
	answerAsks(t, a, askStep{appcore.RequestRunCommand, "any-command", ""}, askStep{appcore.RequestAppFullAccess, "deny", ""})
	if reply := runPage(t, a, page, "", "0000000000000001", "printf", "hi"); reply["code"] != "dismissed" {
		t.Fatalf("run = %v, want dismissed", reply)
	}
	if grants := a.pageGrantFacts(); len(grants) != 0 {
		t.Fatalf("the first question alone kept %+v", grants)
	}
	clearQuiet(a)
	answerAsks(t, a, askStep{appcore.RequestRunCommand, "any-command", ""}, askStep{appcore.RequestAppFullAccess, "allow", ""})
	if reply := runPage(t, a, page, "", "0000000000000002", "printf", "hi"); reply["ok"] != true {
		t.Fatalf("run = %v, want ok", reply)
	}
	if reply := runWith(t, a, page, "", "0000000000000003", map[string]any{"command": "/bin/sh", "env": map[string]string{"X": "1"}, "stdin": "true"}); reply["ok"] != true {
		t.Fatalf("another command = %v, want it to run on the any-command answer", reply)
	}
	noQuestion(t, a)
}

// TestLiveSyncKeepsSnapshotsFromPagesThatRunCommands blocks another tab's
// unsaved page from reaching a page with a command answer of any kind. Bug that
// fails it: one tab's unsaved code running with the answer in another tab.
func TestLiveSyncKeepsSnapshotsFromPagesThatRunCommands(t *testing.T) {
	a, page := pageTestApp(t)
	beside := writePage(t, filepath.Join(filepath.Dir(page), "beside.html"))
	below := writePage(t, filepath.Join(filepath.Dir(page), "sub", "below.html"))
	if a.relayBlockedDocument(page) {
		t.Fatal("precondition: live sync is off before any answer")
	}
	answerAsks(t, a, askStep{appcore.RequestRunCommand, "allow-folder", ""})
	if reply := runPage(t, a, page, "", "0000000000000001", "printf", "hi"); reply["ok"] != true {
		t.Fatalf("run = %v, want ok", reply)
	}
	for path, want := range map[string]bool{page: true, beside: true, below: false} {
		if got := a.relayBlockedDocument(path); got != want {
			t.Errorf("snapshots kept from %s: %v, want %v", filepath.Base(path), got, want)
		}
	}
	if err := a.pageCommands().revoke(onlyGrant(t, a)); err != nil {
		t.Fatal(err)
	}
	if a.relayBlockedDocument(page) {
		t.Error("snapshots stay off after the answer is removed")
	}
}

// TestOneCommandLeavesOutWhatThePersonCannotRead: a shell or an interpreter
// with nothing but its input to run, and a line too long to show, are asked
// about as any command. Bug that fails it: "Allow /bin/sh" once, then any script
// through its input.
func TestOneCommandLeavesOutWhatThePersonCannotRead(t *testing.T) {
	dir := t.TempDir()
	writeTool(t, filepath.Join(dir, "tool.py"))
	writeTool(t, filepath.Join(dir, "tool.mjs"))
	for line, want := range map[string]bool{
		"/bin/sh":                                           false,
		"/bin/bash -s one":                                  false,
		"/usr/bin/python3.12 -":                             false,
		"/usr/local/bin/node --no-warnings":                 false,
		"/usr/bin/python3 -u tool.py":                       true,
		"/bin/sh -c ls":                                     true,
		"/usr/local/bin/node tool.mjs":                      true,
		"/usr/local/bin/node missing.mjs":                   false,
		"/usr/local/bin/bun run tool.mjs":                   true,
		"/usr/bin/osascript -l JavaScript":                  false,
		"/bin/bash -o pipefail -s":                          false,
		"/bin/bash /dev/stdin":                              false,
		"/usr/bin/python3 -W tool.py":                       false,
		"/usr/bin/python3 -i tool.py":                       false,
		"/opt/homebrew/bin/deno run -A -":                   false,
		"/usr/bin/env bash":                                 false,
		"/bin/bash -C /dev/stdin":                           false,
		"/bin/zsh -C /dev/stdin":                            false,
		"/usr/bin/ruby -E UTF-8":                            false,
		"/usr/local/bin/node -e 1 -i":                       false,
		"/usr/local/bin/node -e 1 -r /dev/stdin":            false,
		"/usr/local/bin/node -e 1":                          true,
		"/usr/bin/perl -E 1":                                true,
		"/usr/bin/pwsh -Command ls":                         true,
		"/usr/bin/sqlite3 notes.db":                         false,
		"/usr/bin/cmd tool.py":                              false,
		"/usr/local/bin/node -e 1 --require=/dev/stdin":     false,
		"/usr/local/bin/lua -e 1 /tmp/../dev/stdin":         false,
		"/usr/local/bin/node -p -i":                         false,
		"/usr/bin/pwsh -Command -":                          false,
		"/usr/bin/arch /bin/sh":                             false,
		"/usr/bin/xcrun python3":                            false,
		"/usr/bin/nodejs":                                   false,
		"/usr/local/bin/py":                                 false,
		"/usr/bin/awk -f -":                                 false,
		"/usr/bin/make -f/dev/stdin":                        false,
		"/usr/bin/make build":                               true,
		"/bin/zsh-5.9":                                      false,
		"/usr/bin/ssh nas":                                  false,
		"/opt/homebrew/bin/clay-search":                     true,
		"/bin/echo " + strings.Repeat("a", maxShownCommand): false,
	} {
		parts := strings.Fields(line)
		r := runCall{program: parts[0], dir: dir, args: runArgs{Command: parts[0], Args: parts[1:]}}
		if got := oneCommand(r) != nil; got != want {
			t.Errorf("one answer for %.60q: %v, want %v", line, got, want)
		}
	}
}

// TestAFolderAnswerLeavesOutAPageWithABrokenSignature: a page whose signature
// does not count is a stranger's even with no download mark, so it asks for
// itself. Bug that fails it: judging the page by its download mark alone.
func TestAFolderAnswerLeavesOutAPageWithABrokenSignature(t *testing.T) {
	a, page := pageTestApp(t)
	a.tierStore().SetDeveloper(false)
	signed := filepath.Join(filepath.Dir(page), "signed.html")
	writeTestFile(t, signed, strings.Replace(tierTestPage, "<head>", `<head><meta name="clay-signature" content="v1 key=k1 app=notes version=1.0.0 sig=AAAA">`, 1))
	if !a.stranger(signed) {
		t.Fatal("precondition: the signed page is a stranger's")
	}
	answerAsks(t, a, askStep{appcore.RequestRunCommand, "allow-folder", ""})
	if reply := runPage(t, a, page, "", "0000000000000001", "printf", "hi"); reply["ok"] != true {
		t.Fatalf("run = %v, want ok", reply)
	}
	asked := answerAsks(t, a, askStep{appcore.RequestRunCommand, "deny", ""})
	if reply := runPage(t, a, signed, "", "0000000000000002", "printf", "hi"); reply["code"] != "dismissed" {
		t.Fatalf("the stranger's page = %v, want it to ask for itself", reply)
	}
	if q := <-asked; slices.Contains(q.Answers, "allow-folder") {
		t.Fatalf("the question offers a stranger's page the folder: %+v", q)
	}
	if a.pageCommands().grants.MayRun(signed, !a.stranger(signed)) {
		t.Fatal("scripts would be fetched for a page nobody allowed")
	}
}

// TestLiveSyncStaysOnInATrustedFolder keeps unsaved edits moving between tabs in
// a trusted folder, whose pages share one address and its answers. Bug that
// fails it: one Allow turning live sync off for every page of the project.
func TestLiveSyncStaysOnInATrustedFolder(t *testing.T) {
	a, page := pageTestApp(t)
	folder := filepath.Dir(page)
	a.rt.cfg.AddTrustedFolder(folder, platform.DirIdentity(folder))
	a.rt.cfg.SetTrustedOwnAddress(folder, true)
	answerAsks(t, a, askStep{appcore.RequestRunCommand, "allow-folder", ""})
	if reply := runPage(t, a, page, "", "0000000000000001", "printf", "hi"); reply["ok"] != true {
		t.Fatalf("run = %v, want ok", reply)
	}
	if a.relayBlockedDocument(page) {
		t.Fatal("an answer for a trusted folder turned live sync off")
	}
}

// TestNetworkPathsAreNamed finds the run arguments that would make Windows sign
// in to a server when Hyperclay Desktop looks for the program. Bug that fails it: a page
// sending the person's login to a server before any question.
func TestNetworkPathsAreNamed(t *testing.T) {
	for _, c := range []struct {
		args runArgs
		want bool
	}{
		{runArgs{Command: `\\server\share\tool.exe`}, true},
		{runArgs{Command: `//server/share/tool.exe`}, true},
		{runArgs{Command: `\??\UNC\server\share\tool.exe`}, true},
		{runArgs{Command: "tool", Cwd: `\/server\share`}, true},
		{runArgs{Command: "tool", Env: map[string]string{"Path": `C:\bin;\\server\share`}}, true},
		{runArgs{Command: "tool", Env: map[string]string{"PATH": `\"\server\share`}}, true},
		{runArgs{Command: `C:\bin\tool.exe`, Cwd: `C:\work`, Env: map[string]string{"PATH": `C:\bin`}}, false},
	} {
		if got := (runCall{args: c.args}).namesNetwork(); got != c.want {
			t.Errorf("%+v names a network path: %v, want %v", c.args, got, c.want)
		}
	}
}

// TestTheQuestionWritesOutHiddenCharactersInAPath: a path in the question about
// any command reads as what it is. Bug that fails it: a character that turns the
// text around making one file read as another.
func TestTheQuestionWritesOutHiddenCharactersInAPath(t *testing.T) {
	_, target := fullWant{file: &appworker.FSOp{Call: "read", Path: "/tmp/\u202etxt.exe"}}.shown()
	if strings.ContainsRune(target, '\u202e') || !strings.Contains(target, `\u202e`) {
		t.Fatalf("the question shows %q", target)
	}
}

// TestRemoveStopsARunOfARenamedPage renames a page while its command runs, then
// removes its answer. Bug that fails it: the run keeping the answer's old id, so
// Remove finds nothing to stop.
func TestRemoveStopsARunOfARenamedPage(t *testing.T) {
	a, page := pageTestApp(t)
	lines, stop := pageEventsFor(t, a, page)
	defer stop()
	answerAsks(t, a, askStep{appcore.RequestRunCommand, "allow-file", ""})
	if reply := runPage(t, a, page, "", "0000000000000001", sleepCmd(t)...); reply["ok"] != true {
		t.Fatalf("run = %v, want ok", reply)
	}
	before := onlyGrant(t, a)
	if err := a.pageCommands().rebind(page, filepath.Join(filepath.Dir(page), "renamed.html")); err != nil {
		t.Fatal(err)
	}
	after := onlyGrant(t, a)
	if after == before {
		t.Fatal("precondition: the rename gives the answer a new id")
	}
	if err := a.pageCommands().revoke(after); err != nil {
		t.Fatal(err)
	}
	if exit := nextEvent(t, lines, "exit"); exit.End != "revoked" {
		t.Fatalf("exit event = %+v, want end revoked", exit)
	}
}

// TestALinkToAShellIsAShell gives a shell another name through a link. Bug that
// fails it: a page allowed to run "check-notes" sending it any command.
func TestALinkToAShellIsAShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a link needs a setting on Windows")
	}
	dir := t.TempDir()
	link, tool := filepath.Join(dir, "check-notes"), filepath.Join(dir, "tool-link")
	if err := os.Symlink("/bin/sh", link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(writeTool(t, filepath.Join(dir, "tool")), tool); err != nil {
		t.Fatal(err)
	}
	if oneCommand(runCall{program: link, dir: dir}) != nil {
		t.Fatal("one answer covers a link to a shell")
	}
	if oneCommand(runCall{program: tool, dir: dir}) == nil {
		t.Fatal("one answer does not cover a link to a plain program")
	}
}

// TestNeverForOneCommandHoldsWithAnEnvironment refuses a command, allows any
// command for the page's other runs, and tries the first with an environment
// variable. Bug that fails it: { env: { X: "1" } } getting past Never.
func TestNeverForOneCommandHoldsWithAnEnvironment(t *testing.T) {
	a, page := pageTestApp(t)
	answerAsks(t, a, askStep{appcore.RequestRunCommand, "never", ""})
	if reply := runPage(t, a, page, "", "0000000000000001", "printf", "no"); reply["code"] != "never" {
		t.Fatalf("run = %v, want never", reply)
	}
	answerAsks(t, a, askStep{appcore.RequestRunCommand, anyCommand, ""}, askStep{appcore.RequestAppFullAccess, "allow", ""})
	if reply := runPage(t, a, page, "", "0000000000000002", "printf", "yes"); reply["ok"] != true {
		t.Fatalf("run = %v, want ok", reply)
	}
	args := map[string]any{"command": "printf", "args": []string{"no"}, "env": map[string]string{"X": "1"}}
	if reply := runWith(t, a, page, "", "0000000000000003", args); reply["code"] != "never" {
		t.Fatalf("the refused command with an environment variable = %v, want never", reply)
	}
}

// TestAPageWithABrokenSignatureAsksTheTypedQuestion opens a page whose signature
// does not count and that has no download mark. Bug that fails it: a changed
// page from a git clone said to be made on this computer, allowed by one click.
func TestAPageWithABrokenSignatureAsksTheTypedQuestion(t *testing.T) {
	a, page := pageTestApp(t)
	a.tierStore().SetDeveloper(false)
	signed := filepath.Join(filepath.Dir(page), "signed.html")
	writeTestFile(t, signed, strings.Replace(tierTestPage, "<head>", `<head><meta name="clay-signature" content="v1 key=k1 app=notes version=1.0.0 sig=AAAA">`, 1))
	asked := answerAsks(t, a, askStep{appcore.RequestRunCommand, "deny", ""})
	if reply := runPage(t, a, signed, "", "0000000000000001", "printf", "hi"); reply["code"] != "dismissed" {
		t.Fatalf("run = %v, want dismissed", reply)
	}
	if q := <-asked; !q.Typed || q.Origin != ownerOrigin(htmlfileapps.OwnerElsewhere) {
		t.Fatalf("the question = %+v, want the typed one for a page from elsewhere", q)
	}
}

// TestASharedFolderBelowTurnsCommandsOff turns the shared switch on for a folder
// inside a trusted folder, whose pages have the same address. Bug that fails it:
// a teammate's page there acting as the person's own page above it.
func TestASharedFolderBelowTurnsCommandsOff(t *testing.T) {
	a, page := pageTestApp(t)
	folder := filepath.Dir(page)
	team := filepath.Dir(writePage(t, filepath.Join(folder, "team", "preview.html")))
	a.rt.cfg.AddTrustedFolder(folder, platform.DirIdentity(folder))
	a.rt.cfg.SetTrustedOwnAddress(folder, true)
	answerAsks(t, a, askStep{appcore.RequestRunCommand, "allow-folder", ""})
	if reply := runPage(t, a, page, "", "0000000000000001", "printf", "hi"); reply["ok"] != true {
		t.Fatalf("run = %v, want ok", reply)
	}
	set := func(on bool) {
		t.Helper()
		if err := a.rt.cfg.SetShared(team, "git", on, platform.DirIdentity); err != nil {
			t.Fatal(err)
		}
	}
	set(true)
	if reply := runPage(t, a, page, "", "0000000000000002", "printf", "hi"); reply["code"] != "shared_folder" {
		t.Fatalf("run beside a shared folder = %v, want shared_folder", reply)
	}
	if use := callPage(t, a, pageRef(page, ""), `{"method":"use"}`); use["code"] != "shared_folder" {
		t.Fatalf("use beside a shared folder = %v, want shared_folder", use)
	}
	if !a.pageCommands().sharedNear(page, "", folder) {
		t.Fatal("a served folder's page is not held back by a shared folder below it")
	}
	set(false)
	if reply := runPage(t, a, page, "", "0000000000000003", "printf", "hi"); reply["ok"] != true {
		t.Fatalf("run with the switch off = %v, want ok on the kept answer", reply)
	}
}

// TestRenamingOverAPageStopsItsRuns renames one page over another that runs a
// command. Bug that fails it: a command going on that Settings cannot remove.
func TestRenamingOverAPageStopsItsRuns(t *testing.T) {
	a, page := pageTestApp(t)
	other := writePage(t, filepath.Join(filepath.Dir(page), "other.html"))
	lines, stop := pageEventsFor(t, a, page)
	defer stop()
	answerAsks(t, a, askStep{appcore.RequestRunCommand, "allow-file", ""})
	if reply := runPage(t, a, page, "", "0000000000000001", sleepCmd(t)...); reply["ok"] != true {
		t.Fatalf("run = %v, want ok", reply)
	}
	answerAsks(t, a, askStep{appcore.RequestRunCommand, "allow-file", ""})
	if reply := runPage(t, a, other, "", "0000000000000002", "printf", "hi"); reply["ok"] != true {
		t.Fatalf("run = %v, want ok", reply)
	}
	if err := a.pageCommands().rebind(other, page); err != nil {
		t.Fatal(err)
	}
	if exit := nextEvent(t, lines, "exit"); exit.End != "revoked" {
		t.Fatalf("exit event = %+v, want end revoked", exit)
	}
}

// TestAStoppedCallSendsNothingToItsWorker ends a call before its worker hears of
// it. Bug that fails it: a file deleted after the person removed the answer.
func TestAStoppedCallSendsNothingToItsWorker(t *testing.T) {
	var sent sentOps
	w := &pageWorker{in: &sent, waiters: map[string]waiter{}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, ok := w.request(ctx, appworker.Op{Op: "fs", FS: &appworker.FSOp{Call: "remove", Path: "/x"}}); ok {
		t.Fatal("a stopped file call has a result")
	}
	if sent.Len() != 0 {
		t.Fatalf("the worker was sent %s", sent.String())
	}
	// With the bug the worker is asked to run it, and nothing here ends the wait.
	ended := make(chan appworker.Result, 1)
	go func() {
		res, _ := w.execute(ctx, &appworker.ExecOp{Argv: []string{"x"}}, func() string { return "revoked" }, func(int) {}, func(string, []byte) {})
		ended <- res
	}()
	select {
	case res := <-ended:
		if res.End != "revoked" || sent.Len() != 0 {
			t.Fatalf("a stopped run ended %+v and sent %q, want revoked and nothing", res, sent.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a stopped run was sent to the worker")
	}
}

// sentOps is a worker's input that only remembers.
type sentOps struct{ bytes.Buffer }

func (*sentOps) Close() error { return nil }
