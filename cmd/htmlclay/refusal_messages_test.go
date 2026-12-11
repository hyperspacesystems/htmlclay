package main

import (
	"encoding/json"
	"testing"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/svcrun"
)

// Every refusal a page can meet carries a developer sentence, so a developer
// whose clay.use or call came back refused reads why in the console. Bugs that
// fail it: a code with no case in appErrorMessage (no_root, shared_folder,
// caller_untrusted and caller_denied reached pages with no sentence before
// A1), or failWith or pageFail sending an empty sentence on as empty.
func TestEveryRefusalCodeCarriesADeveloperSentence(t *testing.T) {
	codes := []string{"not_declared", "dismissed", "never", "permission_denied", "code_changed", "unpinned_script",
		"revoked", "stopped", "busy", "rate_limited", "no_engine", "bad_json", "too_large", "invalid", "unavailable",
		"io_error", "host_gone", "service_not_installed", "unknown_op", "invalid_args",
		"no_root", "shared_folder", "caller_untrusted", "caller_denied", "folder_downloads",
		svcrun.CodeHostStopped, svcrun.CodeFailed}
	for _, code := range codes {
		if appErrorMessage(code) == "" {
			t.Errorf("%s has no developer sentence", code)
		}
	}
	var frames []htmlfileapps.Frame
	s := &appSession{send: func(f htmlfileapps.Frame) bool { frames = append(frames, f); return true }}
	s.failWith("1", "caller_denied", "")
	s.failWith("2", "invalid", "its own sentence")
	if len(frames) != 2 || frames[0].Message == "" || frames[1].Message != "its own sentence" {
		t.Fatalf("failWith sent %+v, want the code's sentence when none is given and the caller's own otherwise", frames)
	}
	var reply struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(pageFail("caller_untrusted", ""), &reply); err != nil || reply.Code != "caller_untrusted" || reply.Message == "" {
		t.Fatalf("pageFail sent %+v (%v), want caller_untrusted with a sentence", reply, err)
	}
}
