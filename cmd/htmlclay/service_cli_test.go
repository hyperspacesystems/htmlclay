//go:build darwin || linux

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/panphora/htmlclay/internal/appcore"
)

func newServiceCLITest(t *testing.T) (*app, *appSI, string) {
	t.Helper()
	a, doc, _ := htmlFileAppsTestApp(t)
	svc := filepath.Join(filepath.Dir(doc), "search.htmlclay")
	if err := os.WriteFile(svc, []byte(serviceDoc(searchDeclaration, searchCode)), 0o644); err != nil {
		t.Fatal(err)
	}
	return a, &appSI{app: a}, svc
}

// A script that still installs a background service gets exit 3 and what to use
// instead, and nothing is asked. Bug that fails it: the command leading to an
// install question.
func TestServiceInstallCommandRefusesANewService(t *testing.T) {
	a, si, svc := newServiceCLITest(t)
	var out, errOut bytes.Buffer
	if code := runService(si, []string{"install", svc}, &out, &errOut); code != serveExitRefused {
		t.Fatalf("exit = %d, stdout %q, stderr %q", code, &out, &errOut)
	}
	if want := appcore.RefusalText[appcore.RefuseServicesRetired]; !strings.Contains(out.String(), want) {
		t.Fatalf("stdout %q, want %q", &out, want)
	}
	if pending := a.registry().Pending(); len(pending) != 0 {
		t.Fatalf("a refused service asked %+v", pending)
	}
	if n := len(a.htmlFileApps.store.List()); n != 0 {
		t.Fatalf("%d records, want none", n)
	}
}

// A setup script that runs again for a service the person already has still
// succeeds. Bug that fails it: refusing every service file, installed or not.
func TestServiceInstallCommandAcceptsAnInstalledService(t *testing.T) {
	a, si, svc := newServiceCLITest(t)
	installServiceAsBefore(t, a, svc)
	var out, errOut bytes.Buffer
	if code := runService(si, []string{"install", svc}, &out, &errOut); code != serveExitOK {
		t.Fatalf("exit = %d, stdout %q, stderr %q", code, &out, &errOut)
	}
	if want := "Local Search is installed as the background service \"local-search\"."; !strings.Contains(out.String(), want) {
		t.Fatalf("stdout %q, want %q", &out, want)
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
