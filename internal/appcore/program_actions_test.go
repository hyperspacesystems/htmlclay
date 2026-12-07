package appcore

import (
	"encoding/json"
	"testing"
)

// programFactsForPlan is the one program the Settings pane still acts on, AI
// editing, and one open HTML file.
func programFactsForPlan() Facts {
	return Facts{
		Programs: []Program{{ID: AIEditProgram, Name: AIEditProgram, Builtin: true}},
		Documents: []DocumentFact{{
			ID:   "d1",
			Name: "one.htmlclay",
			Path: "/Users/x/docs/one.htmlclay",
		}},
	}
}

func planOne(t *testing.T, f Facts, typ, args string) (Effect, *Refusal) {
	t.Helper()
	effects, refusal := Plan(f, Action{Type: typ, Args: json.RawMessage(args)})
	if refusal != nil {
		return Effect{}, refusal
	}
	if len(effects) != 1 {
		t.Fatalf("%s planned %d effects, want one", typ, len(effects))
	}
	return effects[0], nil
}

// TestM3ProgramPlan is step 7.10's pure half for the program actions left where
// apps replaced programs: ask again for the HTML file warning clears one stored
// Don't allow, and taking AI editing back is a revoke. Every other program action
// is gone, so Plan refuses it outright.
func TestM3ProgramPlan(t *testing.T) {
	t.Run("the classes keep the dashboard from granting", func(t *testing.T) {
		cases := map[string]Class{
			"program.askAgain":        ClassGrant,
			"program.removeAccess":    ClassRevoke,
			"program.removeAllAccess": ClassRevoke,
		}
		for typ, want := range cases {
			if got := ClassOf(Action{Type: typ, Args: json.RawMessage(`{"on":true}`)}); got != want {
				t.Errorf("%s = %v, want %v", typ, got, want)
			}
		}
	})

	t.Run("the removed program actions are refused", func(t *testing.T) {
		for _, typ := range []string{
			"program.add",
			"program.relink",
			"program.remove",
			"program.reveal",
			"program.setAllTrusted",
			"program.setOn",
			"program.openExample",
		} {
			if _, refusal := Plan(programFactsForPlan(), Action{Type: typ, Args: json.RawMessage(`{"programID":"p1","path":"/x","name":"p1","on":true}`)}); refusal == nil || refusal.Code != RefuseUnknownAction {
				t.Errorf("%s = %+v, want %s", typ, refusal, RefuseUnknownAction)
			}
		}
	})

	t.Run("remove access names one document and remove all access names none", func(t *testing.T) {
		one, refusal := planOne(t, programFactsForPlan(), "program.removeAccess", `{"programID":"ai-edit","documentID":"/Users/x/docs/one.htmlclay"}`)
		if refusal != nil || one.DocumentID != "/Users/x/docs/one.htmlclay" || one.ProgramID != AIEditProgram {
			t.Fatalf("one document = %+v, %+v", one, refusal)
		}
		if _, refusal := Plan(programFactsForPlan(), Action{Type: "program.removeAccess", Args: json.RawMessage(`{"programID":"ai-edit","documentID":""}`)}); refusal == nil || refusal.Code != RefuseBadArguments || refusal.Field != "documentID" {
			t.Fatalf("remove access with an empty document = %+v, want bad-arguments on documentID", refusal)
		}
		all, refusal := planOne(t, programFactsForPlan(), "program.removeAllAccess", `{"programID":"ai-edit"}`)
		if refusal != nil || all.Type != "program.removeAllAccess" || all.ProgramID != AIEditProgram {
			t.Fatalf("every document = %+v, %+v", all, refusal)
		}
		for _, typ := range []string{"program.removeAccess", "program.removeAllAccess"} {
			if _, refusal := Plan(programFactsForPlan(), Action{Type: typ, Args: json.RawMessage(`{"programID":"p1","documentID":"/Users/x/docs/one.htmlclay"}`)}); refusal == nil || refusal.Code != RefuseUnknownAction {
				t.Fatalf("%s for another program = %+v, want %s", typ, refusal, RefuseUnknownAction)
			}
		}
	})

	t.Run("ask again is only for the HTML file warning", func(t *testing.T) {
		facts := programFactsForPlan()
		facts.DeniedDocuments = []string{"/Users/Sam/Downloads/Stranger.html"}
		if _, refusal := Plan(facts, Action{Type: "program.askAgain", Args: json.RawMessage(`{"programID":"ai-edit","documentID":"/Users/Sam/Downloads/Stranger.html"}`)}); refusal == nil || refusal.Code != RefuseUnknownAction {
			t.Fatalf("ask again for AI editing = %+v, want %s", refusal, RefuseUnknownAction)
		}
	})
}

func TestAskDocumentAgainPlansDocumentTrustClear(t *testing.T) {
	facts := programFactsForPlan()
	facts.DeniedDocuments = []string{"/Users/Sam/Downloads/Stranger.html"}

	effect, refusal := planOne(t, facts, "program.askAgain", `{"programID":"document-trust","documentID":"/Users/Sam/Downloads/Stranger.html"}`)
	if refusal != nil {
		t.Fatalf("Plan refused denied document askAgain: %+v", refusal)
	}
	if effect.ProgramID != DocumentTrustProgram || effect.DocumentID != "/Users/Sam/Downloads/Stranger.html" {
		t.Fatalf("effect = %+v, want document-trust + Stranger.html", effect)
	}
	if _, refusal := Plan(facts, Action{Type: "program.askAgain", Args: json.RawMessage(`{"programID":"document-trust","documentID":"/Users/Sam/Downloads/NotDenied.html"}`)}); refusal == nil || refusal.Code != RefuseNoSuchDocument {
		t.Fatalf("askAgain on non-denied document = %+v, want no-such-document", refusal)
	}
}
