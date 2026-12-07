//go:build darwin

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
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

// TestAskLimits: one ask per app, two across apps, sixty an hour, and a
// quarter-megabyte prompt. Bug that fails it: take counting asks across apps
// for the hourly limit.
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
	if _, code := q2.take("d", now.Add(askPerHour*time.Second)); code != "rate_limited" {
		t.Fatalf("the ask past the hourly cap = %q, want rate_limited", code)
	}

	r := aiRig(t)
	ran := false
	fakeAsk(t, func(context.Context, aiedit.AskRequest, aiedit.AskOptions, func(string)) (aiedit.AskResult, error) {
		ran = true
		return aiedit.AskResult{Text: "x", Engine: "claude"}, nil
	})
	r.call("1.1", "ai", "ask", map[string]string{"prompt": strings.Repeat("a", askMaxIn+1)})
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
		chunk := strings.Repeat("b", 1024)
		for i := 0; i < 300; i++ {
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
	records := htmlfileapps.RecentActivity(r.a.rt.configDir, r.rec.ID, 20)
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

	// The picked folder replaced by a link to the folder that holds HTML
	// Clay's config: the agent would follow it, so the ask is refused.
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
// folder that holds HTML Clay's own config folder is refused, while another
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
