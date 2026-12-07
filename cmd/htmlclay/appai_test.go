//go:build darwin

package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/aiedit"
	"github.com/panphora/htmlclay/internal/docapps"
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
	for time.Now().Before(deadline) && len(r.a.docApps.runningNow()) == 0 {
		time.Sleep(2 * time.Millisecond)
	}
	if n := len(r.a.docApps.runningNow()); n != 1 {
		t.Fatalf("%d running items, want 1", n)
	}
	r.sess.Frame(docapps.Frame{Type: "cancel", ID: "1.1"})
	if reply := r.reply("1.1"); reply.Code != "stopped" {
		t.Fatalf("a cancelled ask = %+v, want stopped", reply)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(r.a.docApps.runningNow()) > 0 {
		time.Sleep(2 * time.Millisecond)
	}
	if n := len(r.a.docApps.runningNow()); n != 0 {
		t.Fatalf("%d running items after the cancel, want none", n)
	}
	found := false
	for _, act := range docapps.RecentActivity(r.a.rt.configDir, r.rec.ID, 20) {
		if act.Kind == "ai" && act.End == "stopped" {
			found = true
		}
	}
	if !found {
		t.Fatalf("activity = %+v, want an ai record that ended stopped", docapps.RecentActivity(r.a.rt.configDir, r.rec.ID, 20))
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
	if err := r.a.docApps.grants.Put(docapps.Grant{AppID: r.rec.ID, Power: "ai", Answer: docapps.AnswerNever, At: time.Now()}); err != nil {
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
