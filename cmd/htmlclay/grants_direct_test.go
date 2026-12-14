package main

import (
	"encoding/json"
	"testing"

	"github.com/panphora/htmlclay/internal/appcore"
)

// TestOwnScreenGrantsNeedNoSecondDialog: on Windows and Linux a click in the
// dashboard runs these grants; only grants that need a picker, the sync key or
// a command keep a host dialog. Bug that fails it: one of them back in
// grantFields, which asks a second time for a click the person just made.
func TestOwnScreenGrantsNeedNoSecondDialog(t *testing.T) {
	for _, typ := range []string{"app.new", "app.allowAsking", "app.setAskAI", "app.setShared", "folder.setShared", "folder.setSynced", "folder.setRemoteSend", "folder.setRemotePasskey", "folder.merge", "program.askAgain", "move.start"} {
		if grantOffered(typ) {
			t.Errorf("%s still shows a host dialog", typ)
		}
		if _, ok := directGrantFields[typ]; !ok {
			t.Errorf("%s does not run at once", typ)
		}
	}
	for _, typ := range []string{"aiEdit.setCustom", "sync.connect", "file.open", "folder.trust", "app.install", "app.locate", "folder.relink", "folder.setUpTeam", "folder.serve"} {
		if !grantOffered(typ) {
			t.Errorf("%s lost its host dialog", typ)
		}
	}
}

// TestADirectGrantNeverTakesAPath: a direct grant's arguments are checked by
// exact name. Bug that fails it: a page sending a path the person never chose.
func TestADirectGrantNeverTakesAPath(t *testing.T) {
	a := &app{nativeGrants: true}
	direct, refusal := a.dashboardDirectGrant(appcore.Action{Type: "folder.merge", Args: json.RawMessage(`{"id":"f1","path":"/etc"}`)})
	if !direct || refusal == nil || refusal.Field != "path" {
		t.Fatalf("folder.merge with a path = %v %+v, want refused on path", direct, refusal)
	}
	direct, refusal = a.dashboardDirectGrant(appcore.Action{Type: "folder.merge", Args: json.RawMessage(`{"id":"f1"}`)})
	if !direct || refusal != nil {
		t.Fatalf("folder.merge = %v %+v, want run at once", direct, refusal)
	}
	if direct, _ = a.dashboardDirectGrant(appcore.Action{Type: "folder.serve", Args: json.RawMessage(`{}`)}); direct {
		t.Fatal("folder.serve with no id ran at once, want its folder picker")
	}
	if direct, _ = a.dashboardDirectGrant(appcore.Action{Type: "folder.serve", Args: json.RawMessage(`{"id":""}`)}); direct {
		t.Fatal("folder.serve with an empty id ran at once, want its folder picker")
	}
}
