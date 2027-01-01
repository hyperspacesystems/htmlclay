//go:build windows

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/pagecall"
)

// TestANetworkPathIsNotTouchedBeforeTheAnswer gives a tab's calls a path that
// answers as a server does: a named pipe, which sees every program that so much
// as looks at it. Windows signs in to a server a program looks at, so nothing
// may reach the pipe while the question is open, and the call reaches it once
// the person allows it. Bug that fails it: the host reading, resolving or
// searching the path to build the question.
func TestANetworkPathIsNotTouchedBeforeTheAnswer(t *testing.T) {
	for i, c := range []struct {
		method string
		args   func(pipe string) map[string]any
	}{
		{"readText", func(pipe string) map[string]any { return map[string]any{"path": pipe} }},
		{"writeText", func(pipe string) map[string]any { return map[string]any{"path": pipe, "text": "x"} }},
		{"run", func(pipe string) map[string]any {
			return map[string]any{"id": "0000000000000001", "command": pipe}
		}},
	} {
		t.Run(c.method, func(t *testing.T) {
			home := t.TempDir()
			a := buildTestApp(t, home, t.TempDir())
			t.Cleanup(a.closePageCommands)
			page := filepath.Join(home, "page.html")
			if err := os.WriteFile(page, []byte("<p>x</p>"), 0o644); err != nil {
				t.Fatal(err)
			}
			pipe := fmt.Sprintf(`\\.\pipe\htmlclay-test-%d-%d`, os.Getpid(), i)
			looked := pipeServer(t, pipe)
			body, _ := json.Marshal(map[string]any{"method": c.method, "args": c.args(pipe)})
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			done := make(chan []byte, 1)
			go func() {
				_, reply := a.pageCall(ctx, pagecall.Ref{Path: page, DocumentURL: "http://127.0.0.1:1/page.html"}, body)
				done <- reply
			}()
			deadline := time.Now().Add(10 * time.Second)
			for len(a.registry().Pending()) == 0 {
				select {
				case reply := <-done:
					t.Fatalf("the call answered %s without asking", reply)
				default:
				}
				if time.Now().After(deadline) {
					t.Fatal("no question was asked")
				}
				time.Sleep(10 * time.Millisecond)
			}
			ask := a.registry().Pending()[0]
			if ask.Ask.Kind != appcore.RequestAppFullAccess {
				t.Fatalf("the question is %+v, want the one about any command", ask.Ask)
			}
			if looked(500 * time.Millisecond) {
				t.Fatal("Hyperclay Desktop looked at the path before the person answered")
			}
			if err := a.registry().Answer(ask.ID, ask.Revision, "allow", "", ""); err != nil {
				t.Fatal(err)
			}
			if !looked(10 * time.Second) {
				t.Fatalf("the allowed call never reached the path, so this test proves nothing; it answered %s", <-done)
			}
		})
	}
}

// pipeServer makes a named pipe, and reports whether a program opened it within
// wait.
func pipeServer(t *testing.T, name string) (looked func(wait time.Duration) bool) {
	t.Helper()
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateNamedPipe(path, windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_OVERLAPPED,
		windows.PIPE_TYPE_BYTE, 1, 4096, 4096, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	overlapped := &windows.Overlapped{HEvent: event}
	if err := windows.ConnectNamedPipe(h, overlapped); err != nil && err != windows.ERROR_IO_PENDING {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		windows.CancelIoEx(h, overlapped)
		windows.CloseHandle(h)
		windows.CloseHandle(event)
	})
	return func(wait time.Duration) bool {
		result, _ := windows.WaitForSingleObject(event, uint32(wait.Milliseconds()))
		return result == windows.WAIT_OBJECT_0
	}
}
