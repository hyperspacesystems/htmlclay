//go:build darwin || linux

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/aiedit"
	"github.com/panphora/htmlclay/internal/aitools"
	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// fakeAsk replaces the engine for one test and puts the real one back.
func fakeAsk(t *testing.T, run func(context.Context, aiedit.AskRequest, aiedit.AskOptions, func(string)) (aiedit.AskResult, error)) {
	t.Helper()
	saved := askAIWith
	askAIWith = run
	t.Cleanup(func() { askAIWith = saved })
	t.Setenv("MOCK_MODEL", "1")
}

// aiRig is an app window that has loaded the app's code, ready for an ask.
func aiRig(t *testing.T) *bridgeRig {
	t.Helper()
	r := newBridgeRig(t, appBridgeHTML)
	r.freshLoad()
	return r
}

// textEvents reads the streamed text of one call.
func (r *bridgeRig) textEvents(id string) []string {
	var out []string
	for _, f := range r.sent() {
		if f.Type == "event" && f.ID == id && f.Name == "text" {
			var text string
			if jsonUnmarshalString(f.Data, &text) {
				out = append(out, text)
			}
		}
	}
	return out
}

func jsonUnmarshalString(raw []byte, out *string) bool {
	return len(raw) > 0 && json.Unmarshal(raw, out) == nil
}

// TestAskStreamsWithNoQuestion: an installed app asks AI and the answer
// streams, with no question in between. Bug that fails it: the gate asking for ai.
func TestAskStreamsWithNoQuestion(t *testing.T) {
	r := aiRig(t)
	fakeAsk(t, func(ctx context.Context, q aiedit.AskRequest, o aiedit.AskOptions, onText func(string)) (aiedit.AskResult, error) {
		onText("Hel")
		onText("lo")
		return aiedit.AskResult{Text: "Hello", Engine: "claude", Model: "m"}, nil
	})
	r.call("1.1", "ai", "ask", map[string]string{"prompt": "write a line"})
	reply := r.reply("1.1")
	if !reply.OK {
		t.Fatalf("ask = %+v", reply)
	}
	var got askReply
	if err := json.Unmarshal(reply.Value, &got); err != nil {
		t.Fatal(err)
	}
	if got.Text != "Hello" || got.Engine != "claude" || got.Model != "m" {
		t.Fatalf("reply = %+v", got)
	}
	parts := r.textEvents("1.1")
	if len(parts) != 2 || strings.Join(parts, "") != "Hello" {
		t.Fatalf("streamed %v", parts)
	}
	if n := len(r.a.registry().Pending()); n != 0 {
		t.Fatalf("%d questions for an ask", n)
	}
}

// TestAskLimits: one ask per app, two across apps, sixty an hour, and a prompt
// past the 4 MiB memory guard. Bug that fails it: take counting asks across
// apps for the hourly limit.
func TestAskLimits(t *testing.T) {
	var q askSlots
	now := time.Now()
	release, code := q.take("a", now)
	if code != "" || release == nil {
		t.Fatalf("first ask = %q", code)
	}
	if _, code := q.take("a", now); code != "busy" {
		t.Fatalf("a second ask from one app = %q, want busy", code)
	}
	if _, code := q.take("b", now); code != "" {
		t.Fatalf("a second app's ask = %q", code)
	}
	if _, code := q.take("c", now); code != "busy" {
		t.Fatalf("a third app's ask = %q, want busy", code)
	}
	release()
	q2 := &askSlots{}
	for i := 0; i < askPerHour; i++ {
		done, code := q2.take("d", now.Add(time.Duration(i)*time.Second))
		if code != "" {
			t.Fatalf("ask %d = %q", i+1, code)
		}
		done()
	}
	if _, code := q2.take("d", now.Add(askPerHour*time.Second)); code != "hourly" {
		t.Fatalf("the ask past the hourly cap = %q, want the hourly question", code)
	}

	r := aiRig(t)
	ran := false
	fakeAsk(t, func(context.Context, aiedit.AskRequest, aiedit.AskOptions, func(string)) (aiedit.AskResult, error) {
		ran = true
		return aiedit.AskResult{Text: "x", Engine: "claude"}, nil
	})
	r.call("1.1", "ai", "ask", map[string]string{"prompt": strings.Repeat("a", askMaxSend+1)})
	if reply := r.reply("1.1"); reply.Code != "too_large" || ran {
		t.Fatalf("an oversized prompt = %+v, engine ran %v", reply, ran)
	}
}

// TestAskThatStreamsTooMuchStops: an answer past the cap stops streaming and
// answers too_large. Bug that fails it: the cap checked only on the final text.
func TestAskThatStreamsTooMuchStops(t *testing.T) {
	r := aiRig(t)
	sawCancel := make(chan struct{}, 1)
	fakeAsk(t, func(ctx context.Context, q aiedit.AskRequest, o aiedit.AskOptions, onText func(string)) (aiedit.AskResult, error) {
		chunk := strings.Repeat("b", 1<<20)
		for i := 0; i < 5; i++ {
			onText(chunk)
			select {
			case <-ctx.Done():
				sawCancel <- struct{}{}
				return aiedit.AskResult{}, ctx.Err()
			default:
			}
		}
		return aiedit.AskResult{Text: chunk}, nil
	})
	r.call("1.1", "ai", "ask", map[string]string{"prompt": "long"})
	if reply := r.reply("1.1"); reply.Code != "too_large" {
		t.Fatalf("a stream past the cap = %+v, want too_large", reply)
	}
	select {
	case <-sawCancel:
	case <-time.After(5 * time.Second):
		t.Fatal("the engine was never cancelled")
	}
	sent := 0
	for _, part := range r.textEvents("1.1") {
		sent += len(part)
	}
	if sent > askMaxOut {
		t.Fatalf("streamed %d bytes, past the cap %d", sent, askMaxOut)
	}
}

// TestAskStopsWhenThePageCancels: a cancel frame stops the engine, the Running
// now entry goes, and the activity says how it ended. Bug that fails it: askAI
// passing context.Background() to the engine.
func TestAskStopsWhenThePageCancels(t *testing.T) {
	r := aiRig(t)
	fakeAsk(t, func(ctx context.Context, q aiedit.AskRequest, o aiedit.AskOptions, onText func(string)) (aiedit.AskResult, error) {
		<-ctx.Done()
		return aiedit.AskResult{}, ctx.Err()
	})
	r.call("1.1", "ai", "ask", map[string]string{"prompt": "think"})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(r.a.htmlFileApps.runningNow()) == 0 {
		time.Sleep(2 * time.Millisecond)
	}
	if n := len(r.a.htmlFileApps.runningNow()); n != 1 {
		t.Fatalf("%d running items, want 1", n)
	}
	r.sess.Frame(htmlfileapps.Frame{Type: "cancel", ID: "1.1"})
	if reply := r.reply("1.1"); reply.Code != "stopped" {
		t.Fatalf("a cancelled ask = %+v, want stopped", reply)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(r.a.htmlFileApps.runningNow()) > 0 {
		time.Sleep(2 * time.Millisecond)
	}
	if n := len(r.a.htmlFileApps.runningNow()); n != 0 {
		t.Fatalf("%d running items after the cancel, want none", n)
	}
	found := false
	for _, act := range htmlfileapps.RecentActivity(r.a.rt.configDir, r.rec.ID, 20) {
		if act.Kind == "ai" && act.End == "stopped" {
			found = true
		}
	}
	if !found {
		t.Fatalf("activity = %+v, want an ai record that ended stopped", htmlfileapps.RecentActivity(r.a.rt.configDir, r.rec.ID, 20))
	}
}

// TestAskJSON: a json ask answers the parsed value, and text that is not JSON
// answers bad_json.
func TestAskJSON(t *testing.T) {
	r := aiRig(t)
	fakeAsk(t, func(context.Context, aiedit.AskRequest, aiedit.AskOptions, func(string)) (aiedit.AskResult, error) {
		return aiedit.AskResult{Text: `{"a":1}`, Engine: "claude"}, nil
	})
	r.call("1.1", "ai", "ask", map[string]any{"prompt": "give json", "json": true})
	var got askReply
	if reply := r.reply("1.1"); !reply.OK || json.Unmarshal(reply.Value, &got) != nil {
		t.Fatalf("json ask = %+v", reply)
	}
	value, ok := got.Value.(map[string]any)
	if !ok || value["a"] != float64(1) {
		t.Fatalf("value = %#v", got.Value)
	}
	fakeAsk(t, func(context.Context, aiedit.AskRequest, aiedit.AskOptions, func(string)) (aiedit.AskResult, error) {
		return aiedit.AskResult{Text: "not json", Engine: "claude"}, nil
	})
	r.call("1.2", "ai", "ask", map[string]any{"prompt": "give json", "json": true})
	if reply := r.reply("1.2"); reply.Code != "bad_json" {
		t.Fatalf("a reply that is not JSON = %+v, want bad_json", reply)
	}
}

// TestAskWithTheSwitchOffIsNever: a never row for ai answers never and the
// engine never runs. Bug that fails it: the gate skipping Decide.
func TestAskWithTheSwitchOffIsNever(t *testing.T) {
	r := aiRig(t)
	if err := r.a.htmlFileApps.grants.Put(htmlfileapps.Grant{AppID: r.rec.ID, Power: "ai", Answer: htmlfileapps.AnswerNever, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	ran := false
	fakeAsk(t, func(context.Context, aiedit.AskRequest, aiedit.AskOptions, func(string)) (aiedit.AskResult, error) {
		ran = true
		return aiedit.AskResult{Text: "x", Engine: "claude"}, nil
	})
	r.call("1.1", "ai", "ask", map[string]string{"prompt": "hi"})
	if reply := r.reply("1.1"); reply.Code != "never" || ran {
		t.Fatalf("an ask under Never = %+v, engine ran %v", reply, ran)
	}
}

// TestAskAttachesTheDocumentAndAPickedFile: a files read puts the app's own
// file and each picked file's text in the prompt. Bug that fails it: attaching
// handle ids instead of the files' text, or leaving out the app's own file.
func TestAskAttachesTheDocumentAndAPickedFile(t *testing.T) {
	r := newBridgeRig(t, appBridgeHTML)
	r.startWorker()
	r.freshLoad()
	picked := filepath.Join(t.TempDir(), "note.txt")
	if err := os.WriteFile(picked, []byte("alpha-123"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.call("1.1", "files", "chooseFile", nil)
	r.answerPick("1.1", picked)
	h := r.handleOf("1.1")
	var got aiedit.AskRequest
	fakeAsk(t, func(_ context.Context, q aiedit.AskRequest, _ aiedit.AskOptions, onText func(string)) (aiedit.AskResult, error) {
		got = q
		return aiedit.AskResult{Text: "done", Engine: "claude"}, nil
	})
	r.call("1.2", "ai", "ask", map[string]any{"prompt": "Sum up", "read": map[string]any{"files": []string{"document", h.ID}}})
	if reply := r.reply("1.2"); !reply.OK {
		t.Fatalf("ask = %+v", reply)
	}
	for _, want := range []string{"Sum up", "<title>Journal</title>", "alpha-123", filepath.Base(r.doc), "note.txt"} {
		if !strings.Contains(got.Prompt, want) {
			t.Fatalf("prompt does not hold %q:\n%s", want, got.Prompt)
		}
	}
	if !strings.Contains(got.System, "The files the app attached") {
		t.Fatalf("system = %q, want the attached-files preamble", got.System)
	}
	// The ask answers the page before it logs, so the record can land a moment after the reply.
	var records []htmlfileapps.Activity
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		records = htmlfileapps.RecentActivity(r.a.rt.configDir, r.rec.ID, 20)
		if len(records) > 0 && records[0].Kind == "ai" || time.Now().After(deadline) {
			break
		}
	}
	if len(records) == 0 || records[0].Kind != "ai" || records[0].Files != 2 {
		t.Fatalf("activity = %+v, want the newest ai record with 2 files", records)
	}
}

// TestAskReadRefusesWhatTheAppDoesNotHold: a read names only what the app
// holds, one thing at a time. Bug that fails it: a path read without full
// access, or two read kinds at once.
func TestAskReadRefusesWhatTheAppDoesNotHold(t *testing.T) {
	r := newBridgeRig(t, appBridgeHTML)
	r.startWorker()
	r.freshLoad()
	file := filepath.Join(t.TempDir(), "note.txt")
	if err := os.WriteFile(file, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.call("1.1", "files", "chooseFile", nil)
	r.answerPick("1.1", file)
	h := r.handleOf("1.1")
	fakeAsk(t, func(context.Context, aiedit.AskRequest, aiedit.AskOptions, func(string)) (aiedit.AskResult, error) {
		return aiedit.AskResult{Text: "done", Engine: "claude"}, nil
	})
	cases := []struct {
		id   string
		read map[string]any
		want string
	}{
		{"1.2", map[string]any{"files": []string{"nope"}}, "invalid"},
		{"1.3", map[string]any{"folder": h.ID}, "invalid"},
		{"1.4", map[string]any{"path": "/tmp"}, "permission_denied"},
		{"1.5", map[string]any{"files": []string{"document"}, "path": "/tmp"}, "invalid"},
	}
	for _, c := range cases {
		r.call(c.id, "ai", "ask", map[string]any{"prompt": "Sum up", "read": c.read})
		if reply := r.reply(c.id); reply.Code != c.want {
			t.Fatalf("%+v = %+v, want %s", c.read, reply, c.want)
		}
	}
}

// TestAskReadsAPickedFolderThroughAITools: a folder read goes to aitools with
// the folder's real path, not through aiedit. Bug that fails it: folder asks
// sent through aiedit with no read tools, or with the handle id as the folder.
func TestAskReadsAPickedFolderThroughAITools(t *testing.T) {
	t.Setenv("MOCK_MODEL", "1")
	r := newBridgeRig(t, appBridgeHTML)
	r.startWorker()
	r.freshLoad()
	folder := t.TempDir()
	r.call("1.1", "files", "chooseFolder", nil)
	r.answerPick("1.1", folder)
	h := r.handleOf("1.1")
	var got aitools.AskJob
	asked := false
	saved := askFolderWith
	askFolderWith = func(_ context.Context, _ *app, job aitools.AskJob) (aitools.AskResult, error) {
		got, asked = job, true
		return aitools.AskResult{Text: "three notes", Engine: "claude"}, nil
	}
	t.Cleanup(func() { askFolderWith = saved })
	r.call("1.2", "ai", "ask", map[string]any{"prompt": "What is here?", "read": map[string]any{"folder": h.ID}})
	reply := r.reply("1.2")
	if !asked {
		t.Fatal("the folder ask never reached aitools")
	}
	if got.Folder != real(t, folder) || got.Prompt != "What is here?" || got.App != r.rec.Name || got.Agent == "" {
		t.Fatalf("job = %+v, want the picked folder, the page's question and the chosen agent", got)
	}
	var answered askReply
	if !reply.OK || json.Unmarshal(reply.Value, &answered) != nil || answered.Text != "three notes" {
		t.Fatalf("ask = %+v (%q)", reply, answered.Text)
	}
	if parts := r.textEvents("1.2"); len(parts) != 1 || parts[0] != "three notes" {
		t.Fatalf("streamed %v, want three notes", parts)
	}
	records := htmlfileapps.RecentActivity(r.a.rt.configDir, r.rec.ID, 20)
	if len(records) == 0 || records[0].Kind != "ai" || records[0].Root != real(t, folder) {
		t.Fatalf("activity = %+v, want the newest ai record rooted at the folder", records)
	}

	// The picked folder replaced by a link to the folder that holds Hyperclay
	// Desktop's config: the agent would follow it, so the ask is refused.
	if err := os.Remove(folder); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(r.a.rt.configDir), folder); err != nil {
		t.Fatal(err)
	}
	asked = false
	r.call("1.3", "ai", "ask", map[string]any{"prompt": "What is here?", "read": map[string]any{"folder": h.ID}})
	if reply := r.reply("1.3"); reply.OK || asked {
		t.Fatalf("a folder ask through a link to the config folder = %+v (asked %v), want a refusal", reply, asked)
	}
}

// TestAFolderAskNeverCoversHTMLClaysConfig: with full access, a folder ask on a
// folder that holds Hyperclay Desktop's own config folder is refused, while another
// folder still works. Bug that fails it: the agent reading the sync key and
// grants through a parent folder that file calls would refuse.
func TestAFolderAskNeverCoversHTMLClaysConfig(t *testing.T) {
	t.Setenv("MOCK_MODEL", "1")
	r := fullRig(t)
	r.freshLoad()
	r.call("1.1", "full-access", "stat", map[string]any{"path": t.TempDir()})
	r.answer(appcore.RequestAppFullAccess, "allow")
	r.reply("1.1")
	saved := askFolderWith
	askFolderWith = func(context.Context, *app, aitools.AskJob) (aitools.AskResult, error) {
		return aitools.AskResult{Text: "an answer", Engine: "claude"}, nil
	}
	t.Cleanup(func() { askFolderWith = saved })
	r.call("1.2", "ai", "ask", map[string]any{"prompt": "What is here?", "read": map[string]any{"path": filepath.Dir(r.a.rt.configDir)}})
	if reply := r.reply("1.2"); reply.OK || reply.Code != "permission_denied" {
		t.Fatalf("a folder ask over the config folder = %+v, want permission_denied", reply)
	}
	r.call("1.3", "ai", "ask", map[string]any{"prompt": "What is here?", "read": map[string]any{"path": t.TempDir()}})
	if reply := r.reply("1.3"); !reply.OK {
		t.Fatalf("a folder ask over a plain folder = %+v, want an answer", reply)
	}
}

// TestRevokeStopsAnAskReadingAFolder: Revoke All stops an Ask AI call that is
// reading a picked folder, as it stops file calls. Bug that fails it: an ask
// that keeps reading and answers after the person took the folder back.
func TestRevokeStopsAnAskReadingAFolder(t *testing.T) {
	t.Setenv("MOCK_MODEL", "1")
	r := newBridgeRig(t, appBridgeHTML)
	r.startWorker()
	r.freshLoad()
	r.call("1.1", "files", "chooseFolder", nil)
	r.answerPick("1.1", t.TempDir())
	h := r.handleOf("1.1")
	started := make(chan struct{})
	saved := askFolderWith
	askFolderWith = func(ctx context.Context, _ *app, _ aitools.AskJob) (aitools.AskResult, error) {
		close(started)
		<-ctx.Done()
		return aitools.AskResult{}, ctx.Err()
	}
	t.Cleanup(func() { askFolderWith = saved })
	r.call("1.2", "ai", "ask", map[string]any{"prompt": "What is here?", "read": map[string]any{"folder": h.ID}})
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the folder ask never started")
	}
	r.sess.revoke([]string{"files"}, true, nil)
	if reply := r.reply("1.2"); reply.OK || reply.Code != "revoked" {
		t.Fatalf("ask after Revoke All = %+v, want revoked", reply)
	}
}

// TestEngineTooLongReachesThePageAsTooLarge: an engine that says the prompt is
// too long, and agy's own size cap, both reach the page as too_large, while an
// engine that cannot run is still no_engine. Guards: both ask paths. Bug that
// fails it: an engine_failed answer mapped to unavailable, and agy's cap mapped
// to no_engine.
func TestEngineTooLongReachesThePageAsTooLarge(t *testing.T) {
	r := aiRig(t)
	fakeAsk(t, func(context.Context, aiedit.AskRequest, aiedit.AskOptions, func(string)) (aiedit.AskResult, error) {
		return aiedit.AskResult{}, &aiedit.Error{Code: "engine_failed", Message: "Prompt is too long"}
	})
	r.call("1.1", "ai", "ask", map[string]string{"prompt": "a long question"})
	if reply := r.reply("1.1"); reply.Code != "too_large" {
		t.Fatalf("an engine that says the prompt is too long = %+v, want too_large", reply)
	}

	fakeAsk(t, func(context.Context, aiedit.AskRequest, aiedit.AskOptions, func(string)) (aiedit.AskResult, error) {
		return aiedit.AskResult{}, &aiedit.Error{Code: "engine_failed", Message: "reply too large"}
	})
	r.call("1.5", "ai", "ask", map[string]string{"prompt": "a long question"})
	if reply := r.reply("1.5"); reply.Code != "too_large" {
		t.Fatalf("an engine that says the reply is too large = %+v, want too_large", reply)
	}

	r.startWorker()
	r.call("1.2", "files", "chooseFolder", nil)
	r.answerPick("1.2", t.TempDir())
	folder := r.handleOf("1.2")
	saved := askFolderWith
	askFolderWith = func(context.Context, *app, aitools.AskJob) (aitools.AskResult, error) {
		return aitools.AskResult{}, &aitools.Error{Code: aitools.CodeTooLarge, Message: "too long"}
	}
	t.Cleanup(func() { askFolderWith = saved })
	r.call("1.3", "ai", "ask", map[string]any{"prompt": "What is here?", "read": map[string]any{"folder": folder.ID}})
	if reply := r.reply("1.3"); reply.Code != "too_large" {
		t.Fatalf("agy's own size cap = %+v, want too_large", reply)
	}

	askFolderWith = func(context.Context, *app, aitools.AskJob) (aitools.AskResult, error) {
		return aitools.AskResult{}, &aitools.Error{Code: aitools.CodeEngineUnsupported, Message: "no"}
	}
	r.call("1.4", "ai", "ask", map[string]any{"prompt": "What is here?", "read": map[string]any{"folder": folder.ID}})
	if reply := r.reply("1.4"); reply.Code != "no_engine" {
		t.Fatalf("an engine that cannot run = %+v, want no_engine", reply)
	}

	fakeAsk(t, func(context.Context, aiedit.AskRequest, aiedit.AskOptions, func(string)) (aiedit.AskResult, error) {
		return aiedit.AskResult{}, &aiedit.Error{Code: "engine_failed", Message: "codex exited (1): Error: Not logged in. Run codex login"}
	})
	r.call("1.6", "ai", "ask", map[string]string{"prompt": "hello"})
	if reply := r.reply("1.6"); reply.Code != "no_engine" {
		t.Fatalf("a signed-out engine on aiedit = %+v, want no_engine", reply)
	}

	askFolderWith = func(context.Context, *app, aitools.AskJob) (aitools.AskResult, error) {
		return aitools.AskResult{}, &aitools.Error{Code: aitools.CodeEngineFailed, Message: "Codex is not signed in on this computer. Run codex in Terminal once to sign in, then try again."}
	}
	r.call("1.7", "ai", "ask", map[string]any{"prompt": "What is here?", "read": map[string]any{"folder": folder.ID}})
	if reply := r.reply("1.7"); reply.Code != "no_engine" {
		t.Fatalf("a signed-out engine on aitools = %+v, want no_engine", reply)
	}
}

// TestAskSendsUpToFourMiB: a 3 MiB prompt, a 900 KiB picked file and the app's
// own 100 KiB file go to the engine whole, because the sizes only guard Hyperclay
// Desktop's memory, while one byte past 4 MiB is refused before any question or
// engine. Guards: the new total. Bug that fails it: a leftover 256 KiB or 1 MiB
// check.
func TestAskSendsUpToFourMiB(t *testing.T) {
	own := strings.Replace(appBridgeHTML, "</body>", "<p>"+strings.Repeat("o", (100<<10)-10)+"</p></body>", 1)
	r := newBridgeRig(t, own)
	r.startWorker()
	r.freshLoad()
	picked := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(picked, []byte(strings.Repeat("p", 900<<10)), 0o644); err != nil {
		t.Fatal(err)
	}
	r.call("1.1", "files", "chooseFile", nil)
	r.answerPick("1.1", picked)
	h := r.handleOf("1.1")
	var got aiedit.AskRequest
	ran := 0
	fakeAsk(t, func(_ context.Context, q aiedit.AskRequest, _ aiedit.AskOptions, _ func(string)) (aiedit.AskResult, error) {
		ran++
		got = q
		return aiedit.AskResult{Text: "done", Engine: "claude"}, nil
	})
	prompt := strings.Repeat("q", 3<<20)
	r.call("1.2", "ai", "ask", map[string]any{"prompt": prompt, "read": map[string]any{"files": []string{"document", h.ID}}})
	if reply := r.reply("1.2"); !reply.OK {
		t.Fatalf("an ask that fits in 4 MiB = %+v, want an answer", reply)
	}
	if ran != 1 || !strings.Contains(got.Prompt, strings.Repeat("p", 900<<10)) || !strings.Contains(got.Prompt, strings.Repeat("o", 100<<10-10)) {
		t.Fatalf("the engine ran %d times and got %d bytes, want the question, the picked file and the app's own file", ran, len(got.Prompt))
	}

	ran = 0
	r.call("1.3", "ai", "ask", map[string]any{"prompt": strings.Repeat("q", askMaxSend+1), "read": map[string]any{"files": []string{h.ID}}})
	if reply := r.reply("1.3"); reply.Code != "too_large" || ran != 0 {
		t.Fatalf("an ask past 4 MiB = %+v (engine ran %d times), want too_large", reply, ran)
	}
}

// TestAskReplyStopsPastFourMiB: an engine that streams 4 MiB plus one byte is
// stopped and the page gets too_large, while exactly 4 MiB passes. Guards:
// askMaxOut. Bug that fails it: >= where the cap needs >.
func TestAskReplyStopsPastFourMiB(t *testing.T) {
	stream := func(chunks []string) func(context.Context, aiedit.AskRequest, aiedit.AskOptions, func(string)) (aiedit.AskResult, error) {
		return func(_ context.Context, _ aiedit.AskRequest, _ aiedit.AskOptions, onText func(string)) (aiedit.AskResult, error) {
			for _, chunk := range chunks {
				onText(chunk)
			}
			return aiedit.AskResult{Text: strings.Join(chunks, ""), Engine: "claude"}, nil
		}
	}
	four := strings.Repeat("x", 1<<20)
	r := aiRig(t)
	fakeAsk(t, stream([]string{four, four, four, four}))
	r.call("1.1", "ai", "ask", map[string]string{"prompt": "say it"})
	if reply := r.reply("1.1"); !reply.OK {
		t.Fatalf("an answer of exactly 4 MiB = %+v, want an answer", reply)
	}

	fakeAsk(t, stream([]string{four, four, four, four, "y"}))
	r.call("1.2", "ai", "ask", map[string]string{"prompt": "say it"})
	if reply := r.reply("1.2"); reply.Code != "too_large" {
		t.Fatalf("an answer one byte past 4 MiB = %+v, want too_large", reply)
	}
}

// fillHourly puts asks for the app started howAgo back, so the next ask meets
// the hourly limit.
func fillHourly(t *testing.T, r *bridgeRig, howAgo time.Duration) {
	t.Helper()
	asks := &r.a.htmlFileApps.asks
	asks.mu.Lock()
	defer asks.mu.Unlock()
	start := time.Now().Add(-howAgo)
	var recent []time.Time
	for i := 0; i < askPerHour; i++ {
		recent = append(recent, start.Add(time.Duration(i)*time.Second))
	}
	asks.running, asks.allowed = map[string]bool{}, map[string]time.Time{}
	asks.recent = map[string][]time.Time{r.rec.ID: recent}
}

// TestAskSlotsAllowTodayEndsAtMidnight: sixty asks in an hour stop the app with
// hourly, Allow today lets it past until the next midnight, and the hourly
// refusal never holds a slot. Guards: "today" and the slot rule. Bug that fails
// it: the allowance stored as now+24h, or hourly reserving a slot.
func TestAskSlotsAllowTodayEndsAtMidnight(t *testing.T) {
	var q askSlots
	base := time.Date(2026, 11, 28, 23, 0, 0, 0, time.Local)
	for i := 0; i < askPerHour; i++ {
		release, code := q.take("a", base.Add(time.Duration(i)*time.Second))
		if code != "" {
			t.Fatalf("ask %d = %q", i+1, code)
		}
		release()
	}
	one := base.Add(time.Minute)
	if _, code := q.take("a", one); code != "hourly" {
		t.Fatalf("the ask past the hourly limit = %q, want hourly", code)
	}
	if release, code := q.take("b", one); code != "" {
		t.Fatalf("another app's ask = %q", code)
	} else {
		release()
	}
	if release, code := q.take("c", one); code != "" {
		t.Fatalf("a third app's ask = %q, want a slot: the hourly refusal reserved one", code)
	} else {
		release()
	}

	q.allowToday("a", base.Add(30*time.Minute)) // 23:30
	now := base.Add(31 * time.Minute)
	for i := 0; i < 2; i++ {
		release, code := q.take("a", now)
		if code != "" {
			t.Fatalf("ask %d after Allow today = %q", i+61, code)
		}
		release()
	}
	if _, code := q.take("a", time.Date(2026, 11, 29, 0, 0, 1, 0, time.Local)); code != "hourly" {
		t.Fatalf("the ask after midnight = %q, want hourly", code)
	}
}

// TestAskPastTheHourlyLimitAsksThePerson: at 60 asks in an hour the app's 61st
// opens one ai-hourly question, and each answer does what the plan says: Allow
// runs the asks until midnight, Never keeps the limit for good with no question
// while Ask AI stays on, and Not Now stays quiet until the app is under the
// limit again, and turning Ask AI off and on, or Allow Asking on Ask AI, keeps
// it. Guards: the hourly question's rules. Bugs that fail it: Never written as
// an ai never row with no scope (Ask AI off), the switch or Allow Asking
// deleting the hourly Never, the question losing the ai-hourly name the Mac
// and Settings show it by, or Not Now's quiet left at one minute.
func TestAskPastTheHourlyLimitAsksThePerson(t *testing.T) {
	t.Run("allow", func(t *testing.T) {
		r := aiRig(t)
		fillHourly(t, r, 59*time.Minute)
		ran := 0
		fakeAsk(t, func(context.Context, aiedit.AskRequest, aiedit.AskOptions, func(string)) (aiedit.AskResult, error) {
			ran++
			return aiedit.AskResult{Text: "ok", Engine: "claude"}, nil
		})
		r.call("1.1", "ai", "ask", map[string]string{"prompt": "hello"})
		q := r.answer(appcore.RequestAppPower, "allow")
		if q.Power != htmlfileapps.KeyAIHourly || q.Scope != htmlfileapps.KeyAIHourly {
			t.Fatalf("the hourly question = %+v, want the ai-hourly question the dashboard and the Mac app name", q)
		}
		if slices.Contains(q.Answers, "allow-follow") {
			t.Fatalf("the hourly question offers %v, want no follow box", q.Answers)
		}
		if reply := r.reply("1.1"); !reply.OK || ran != 1 {
			t.Fatalf("the ask after Allow today = %+v (engine ran %d times)", reply, ran)
		}
		r.call("1.2", "ai", "ask", map[string]string{"prompt": "hello again"})
		if reply := r.reply("1.2"); !reply.OK || ran != 2 {
			t.Fatalf("the next ask = %+v (engine ran %d times), want no question", reply, ran)
		}
		if n := len(r.a.registry().Pending()); n != 0 {
			t.Fatalf("%d questions still open", n)
		}
	})

	t.Run("never", func(t *testing.T) {
		r := aiRig(t)
		fillHourly(t, r, 59*time.Minute)
		ran := 0
		fakeAsk(t, func(context.Context, aiedit.AskRequest, aiedit.AskOptions, func(string)) (aiedit.AskResult, error) {
			ran++
			return aiedit.AskResult{Text: "ok", Engine: "claude"}, nil
		})
		r.call("1.1", "ai", "ask", map[string]string{"prompt": "hello"})
		r.answer(appcore.RequestAppPower, "never")
		if reply := r.reply("1.1"); reply.Code != "rate_limited" || ran != 0 {
			t.Fatalf("Never on the hourly question = %+v (engine ran %d times), want rate_limited", reply, ran)
		}
		never := false
		for _, row := range r.rows() {
			if row.Power == "ai" && row.Scope == htmlfileapps.ScopeAIHourly && row.Answer == htmlfileapps.AnswerNever {
				never = true
			}
			if row.Power == "ai" && row.Scope == "" && row.Answer == htmlfileapps.AnswerNever {
				t.Fatalf("Never turned Ask AI off (%+v)", row)
			}
		}
		if !never {
			t.Fatalf("rows = %+v, want a never row for ai scoped to hourly", r.rows())
		}
		r.call("1.2", "ai", "ask", map[string]string{"prompt": "hello"})
		if reply := r.reply("1.2"); reply.Code != "rate_limited" || ran != 0 {
			t.Fatalf("the next ask under Never = %+v (engine ran %d times), want rate_limited with no question", reply, ran)
		}
		if n := len(r.a.registry().Pending()); n != 0 {
			t.Fatalf("%d questions for the second ask, want none", n)
		}
		r.call("1.3", "ai", "available", nil)
		if reply := r.reply("1.3"); !reply.OK || !strings.Contains(string(reply.Value), `"ready":true`) {
			t.Fatalf("available under Never = %+v, want ready", reply)
		}
		for _, step := range []func() error{
			func() error { return r.a.setAppAskAI(r.rec.ID, false) },
			func() error { return r.a.setAppAskAI(r.rec.ID, true) },
			func() error { return r.a.allowAppAsking(r.rec.ID, "ai") },
		} {
			if err := step(); err != nil {
				t.Fatal(err)
			}
		}
		if facts := r.a.installedAppFacts(); len(facts) != 1 || !slices.Equal(facts[0].Never, []string{htmlfileapps.KeyAIHourly}) {
			t.Fatalf("installed facts = %+v, want only the hourly question's Never after Ask AI went off and on", facts)
		}
	})

	t.Run("two asks at once, allow", func(t *testing.T) {
		r := aiRig(t)
		fillHourly(t, r, 59*time.Minute)
		ran := 0
		fakeAsk(t, func(context.Context, aiedit.AskRequest, aiedit.AskOptions, func(string)) (aiedit.AskResult, error) {
			ran++
			return aiedit.AskResult{Text: "ok", Engine: "claude"}, nil
		})
		r.call("1.1", "ai", "ask", map[string]string{"prompt": "hello"})
		r.call("1.2", "ai", "ask", map[string]string{"prompt": "hello again"})
		deadline := time.Now().Add(5 * time.Second)
		for len(r.a.registry().Pending()) == 0 && time.Now().Before(deadline) {
			time.Sleep(2 * time.Millisecond)
		}
		time.Sleep(100 * time.Millisecond)
		if n := len(r.a.registry().Pending()); n != 1 {
			t.Fatalf("%d hourly questions open at once, want 1", n)
		}
		q := r.answer(appcore.RequestAppPower, "allow")
		if q.Power != htmlfileapps.KeyAIHourly || q.Scope != htmlfileapps.KeyAIHourly {
			t.Fatalf("the question = %+v, want the hourly one", q)
		}
		first, second := r.reply("1.1"), r.reply("1.2")
		if !first.OK && first.Code != "busy" {
			t.Fatalf("the first ask = %+v, want a reply", first)
		}
		if !second.OK && second.Code != "busy" {
			t.Fatalf("the second ask = %+v, want a reply", second)
		}
		if !first.OK && !second.OK {
			t.Fatalf("neither ask ran: %+v and %+v", first, second)
		}
		if ran < 1 {
			t.Fatalf("the engine ran %d times, want the allowed ask to run", ran)
		}
		if n := len(r.a.registry().Pending()); n != 0 {
			t.Fatalf("%d questions for the second ask, want the first answer to cover it", n)
		}
	})

	t.Run("two asks at once, never", func(t *testing.T) {
		r := aiRig(t)
		fillHourly(t, r, 59*time.Minute)
		ran := 0
		fakeAsk(t, func(context.Context, aiedit.AskRequest, aiedit.AskOptions, func(string)) (aiedit.AskResult, error) {
			ran++
			return aiedit.AskResult{Text: "ok", Engine: "claude"}, nil
		})
		r.call("1.1", "ai", "ask", map[string]string{"prompt": "hello"})
		r.call("1.2", "ai", "ask", map[string]string{"prompt": "hello again"})
		deadline := time.Now().Add(5 * time.Second)
		for len(r.a.registry().Pending()) == 0 && time.Now().Before(deadline) {
			time.Sleep(2 * time.Millisecond)
		}
		time.Sleep(100 * time.Millisecond)
		if n := len(r.a.registry().Pending()); n != 1 {
			t.Fatalf("%d hourly questions open at once, want 1", n)
		}
		q := r.answer(appcore.RequestAppPower, "never")
		if q.Power != htmlfileapps.KeyAIHourly || q.Scope != htmlfileapps.KeyAIHourly {
			t.Fatalf("the question = %+v, want the hourly one", q)
		}
		if reply := r.reply("1.1"); reply.Code != "rate_limited" {
			t.Fatalf("the first ask = %+v, want rate_limited", reply)
		}
		if reply := r.reply("1.2"); reply.Code != "rate_limited" {
			t.Fatalf("the second ask = %+v, want rate_limited", reply)
		}
		if ran != 0 {
			t.Fatalf("the engine ran %d times, want 0", ran)
		}
		if n := len(r.a.registry().Pending()); n != 0 {
			t.Fatalf("%d questions for the second ask, want the first answer to cover it", n)
		}
	})

	t.Run("not now", func(t *testing.T) {
		r := aiRig(t)
		fillHourly(t, r, 30*time.Minute)
		ran := 0
		fakeAsk(t, func(context.Context, aiedit.AskRequest, aiedit.AskOptions, func(string)) (aiedit.AskResult, error) {
			ran++
			return aiedit.AskResult{Text: "ok", Engine: "claude"}, nil
		})
		r.call("1.1", "ai", "ask", map[string]string{"prompt": "hello"})
		r.answer(appcore.RequestAppPower, "deny")
		if reply := r.reply("1.1"); reply.Code != "rate_limited" || ran != 0 {
			t.Fatalf("Not Now on the hourly question = %+v (engine ran %d times), want rate_limited", reply, ran)
		}
		r.a.htmlFileApps.quietMu.Lock()
		until := r.a.htmlFileApps.quiet[r.rec.ID+"\x00"+htmlfileapps.KeyAIHourly]
		r.a.htmlFileApps.quietMu.Unlock()
		if !until.After(time.Now().Add(2 * time.Minute)) {
			t.Fatalf("the quiet after Not Now ends at %v, want until the app is under the limit", until)
		}
		r.call("1.2", "ai", "ask", map[string]string{"prompt": "hello"})
		if reply := r.reply("1.2"); reply.Code != "rate_limited" || ran != 0 {
			t.Fatalf("a second ask at once = %+v (engine ran %d times), want rate_limited", reply, ran)
		}
		if n := len(r.a.registry().Pending()); n != 0 {
			t.Fatalf("%d questions for the second ask, want none", n)
		}
	})
}

// TestAFolderAskPassesTheWorkerStarter: a folder ask's job carries the app's
// own worker as its starter, so the agent never runs in Hyperclay Desktop's process.
// Guards: the app path. Bug that fails it: the job built without Start.
func TestAFolderAskPassesTheWorkerStarter(t *testing.T) {
	t.Setenv("MOCK_MODEL", "1")
	r := newBridgeRig(t, appBridgeHTML)
	r.startWorker()
	r.freshLoad()
	r.call("1.1", "files", "chooseFolder", nil)
	r.answerPick("1.1", t.TempDir())
	h := r.handleOf("1.1")
	var got aitools.AskJob
	saved := askFolderWith
	askFolderWith = func(_ context.Context, _ *app, job aitools.AskJob) (aitools.AskResult, error) {
		got = job
		return aitools.AskResult{Text: "an answer", Engine: "claude"}, nil
	}
	t.Cleanup(func() { askFolderWith = saved })
	r.call("1.2", "ai", "ask", map[string]any{"prompt": "What is here?", "read": map[string]any{"folder": h.ID}})
	if reply := r.reply("1.2"); !reply.OK {
		t.Fatalf("the folder ask = %+v, want an answer", reply)
	}
	start, ok := got.Start.(workerAgent)
	if !ok || start.s != r.sess {
		t.Fatalf("the job's starter = %#v, want this session's worker", got.Start)
	}
}

// TestAppAI guards Ask AI under v2: an app from elsewhere asks once before its
// first AI call, Settings lists the allow so it can be revoked, and the allow
// holds across own saves of new code, while your own app asks nothing; Never
// answers the ask never with no engine run. Bugs that fail it: askAI not
// calling askSmallPower on StepAskPower, Decide treating Ask AI as
// unconditionally free on OwnerElsewhere, Settings leaving the allow out, or
// Never revoking the very call it answered.
func TestAppAI(t *testing.T) {
	ran := 0
	fakeAsk(t, func(context.Context, aiedit.AskRequest, aiedit.AskOptions, func(string)) (aiedit.AskResult, error) {
		ran++
		return aiedit.AskResult{Text: "hello", Engine: "claude"}, nil
	})
	elsewhere := newElsewhereRig(t, appBridgeHTML)
	elsewhere.freshLoad()
	elsewhere.call("1.1", "ai", "ask", map[string]string{"prompt": "first"})
	q := elsewhere.answer(appcore.RequestAppPower, "allow")
	if q.Power != "ai" || !slices.Equal(q.Answers, []string{"deny", "never", "allow"}) {
		t.Fatalf("elsewhere Ask AI question = %+v, want Power ai with deny/never/allow", q)
	}
	if reply := elsewhere.reply("1.1"); !reply.OK || ran != 1 {
		t.Fatalf("elsewhere first ask = %+v (ran=%d)", reply, ran)
	}
	if facts := elsewhere.a.installedAppFacts(); len(facts) != 1 || !slices.Contains(facts[0].Allowed, appcore.AllowedPower{Power: "ai"}) {
		t.Fatalf("installed facts = %+v, want Ask AI among the allowed powers", facts)
	}
	elsewhere.ownSave(appBridgeHTML2)
	elsewhere.freshLoad()
	elsewhere.call("1.2", "ai", "ask", map[string]string{"prompt": "second"})
	elsewhere.noQuestion(appcore.RequestAppPower, 150*time.Millisecond)
	elsewhere.noQuestion(appcore.RequestAppCodeChange, 50*time.Millisecond)
	if reply := elsewhere.reply("1.2"); !reply.OK || ran != 2 {
		t.Fatalf("elsewhere second ask after own save = %+v (ran=%d), want no question", reply, ran)
	}

	other := newElsewhereRig(t, appBridgeHTML)
	other.freshLoad()
	other.call("1.1", "ai", "ask", map[string]string{"prompt": "hello"})
	other.answer(appcore.RequestAppPower, "never")
	if reply := other.reply("1.1"); reply.Code != "never" || ran != 2 {
		t.Fatalf("the ask answered Never = %+v (ran=%d), want never with no engine run", reply, ran)
	}
}
