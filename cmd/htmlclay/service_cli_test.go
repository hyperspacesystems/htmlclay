//go:build darwin || linux

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newServiceCLITest(t *testing.T) (*app, *appSI, string) {
	t.Helper()
	a, doc, _ := htmlFileAppsTestApp(t)
	savedPoll, savedWait := serviceInstallPoll, serviceInstallWait
	serviceInstallPoll, serviceInstallWait = 10*time.Millisecond, 3*time.Second
	t.Cleanup(func() { serviceInstallPoll, serviceInstallWait = savedPoll, savedWait })
	svc := filepath.Join(filepath.Dir(doc), "search.htmlclay")
	if err := os.WriteFile(svc, []byte(serviceDoc(searchDeclaration, searchCode)), 0o644); err != nil {
		t.Fatal(err)
	}
	return a, &appSI{app: a}, svc
}

// runServiceAsync runs the command while the test answers its question.
func runServiceAsync(si *appSI, args ...string) (<-chan int, *bytes.Buffer, *bytes.Buffer) {
	var out, errOut bytes.Buffer
	done := make(chan int, 1)
	go func() { done <- runService(si, args, &out, &errOut) }()
	return done, &out, &errOut
}

func waitCode(t *testing.T, done <-chan int) int {
	t.Helper()
	select {
	case code := <-done:
		return code
	case <-time.After(10 * time.Second):
		t.Fatal("htmlclay service install did not finish")
		return -1
	}
}

// htmlclay service install asks the usual install question, waits for the
// answer and installs the service. Bugs that fail it: the command installing
// without the question, or returning before the person answers.
func TestServiceInstallCommandAsksThenInstalls(t *testing.T) {
	a, si, svc := newServiceCLITest(t)
	done, out, errOut := runServiceAsync(si, "install", svc)
	answerInstallOffers(t, a, installAnswerInstall)
	if code := waitCode(t, done); code != serveExitOK {
		t.Fatalf("exit = %d, stdout %q, stderr %q", code, out, errOut)
	}
	if !strings.Contains(out.String(), "HTML Clay is asking whether to install search.htmlclay") {
		t.Fatalf("stdout %q, want the asking line first", out)
	}
	if want := "Installed Local Search as the background service \"local-search\"."; !strings.Contains(out.String(), want) {
		t.Fatalf("stdout %q, want %q", out, want)
	}
	if rec := installedFor(t, a, svc); !rec.Windowless || rec.ServiceName != "local-search" {
		t.Fatalf("installed %+v, want the local-search service", rec)
	}
}

// Cancel on the question installs nothing and exits 3.
func TestServiceInstallCommandDeclined(t *testing.T) {
	a, si, svc := newServiceCLITest(t)
	done, out, errOut := runServiceAsync(si, "install", svc)
	answerInstallOffers(t, a, installAnswerDeny)
	if code := waitCode(t, done); code != serveExitRefused {
		t.Fatalf("exit = %d, stdout %q, stderr %q", code, out, errOut)
	}
	if !strings.Contains(out.String(), textInstallDeclined) {
		t.Fatalf("stdout %q, want %q", out, textInstallDeclined)
	}
	if _, ok := a.htmlFileApps.store.ForDocument(canonicalPath(svc)); ok {
		t.Fatal("a declined install wrote a record")
	}
}

// A file with no service declaration is refused before any question, so the
// command can never install an ordinary app with a launcher. Bug that fails
// it: passing the path straight to app.install.
func TestServiceInstallCommandRefusesAnOrdinaryFile(t *testing.T) {
	a, si, _ := newServiceCLITest(t)
	plain := filepath.Join(a.rt.home, "plain.htmlclay")
	if err := os.WriteFile(plain, []byte("<!DOCTYPE html><title>Plain</title>"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := runService(si, []string{"install", plain}, &out, &errOut); code != serveExitRefused {
		t.Fatalf("exit = %d, stdout %q, stderr %q", code, &out, &errOut)
	}
	if !strings.Contains(out.String(), "plain.htmlclay is not a background service") {
		t.Fatalf("stdout %q", &out)
	}
	if pending := a.registry().Pending(); len(pending) != 0 {
		t.Fatalf("an ordinary file asked %+v", pending)
	}
}

func TestServiceCommandUsage(t *testing.T) {
	_, si, svc := newServiceCLITest(t)
	for _, args := range [][]string{nil, {"install"}, {"remove", svc}, {"install", svc, "extra"}} {
		var out, errOut bytes.Buffer
		if code := runService(si, args, &out, &errOut); code != serveExitUsage || !strings.Contains(errOut.String(), serviceInstallUsage) {
			t.Fatalf("args %q: exit %d, stderr %q", args, code, &errOut)
		}
	}
}
