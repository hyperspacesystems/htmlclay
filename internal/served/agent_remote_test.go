package served

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestAgentRemoteRoutes guards the two doors the service's half of Send from
// hyperclay.com takes into Go: only the attached service, with the bearer and
// both epochs, reaches the sinks, and a host with no sinks leaves every Send
// waiting.
func TestAgentRemoteRoutes(t *testing.T) {
	root := controlTestRoot(t, "root-0")
	link := newServiceLink(root.events, servicePeer{URL: "http://127.0.0.1:9", Secret: strings.Repeat("ab", 32), Epoch: "aaaaaaaaaaaaaaaa"})
	host := &Host{cfg: config{service: link}}
	server := httptest.NewServer(newControlHandler(controlSecret, testControlRoots{root}, root.events, link))
	t.Cleanup(server.Close)

	post := func(route, bearer, epoch, body string) (int, map[string]any) {
		t.Helper()
		request, err := http.NewRequest(http.MethodPost, server.URL+route, bytes.NewBufferString(body))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Authorization", controlScheme+bearer)
		request.Header.Set("X-Trial-Epoch", epoch)
		request.Header.Set("X-Trial-Peer-Epoch", link.selfEpoch)
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		answer := map[string]any{}
		if err := json.NewDecoder(response.Body).Decode(&answer); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return response.StatusCode, answer
	}
	const send, wanted = "/v1/agent/remote-send", "/v1/agent/remote-wanted"
	body := `{"v":1,"sendId":"6f1c2a3b-4d5e-4f60-8a1b-2c3d4e5f6a7b","rootId":"a1a2a3a4a5a6a7a8","rel":"forms/q.html","binding":"0123456789abcdef0123456789abcdef","action":"answers","contentSha256":"` + strings.Repeat("c", 64) + `"}`
	epoch := link.currentPeer().Epoch

	// Bug it catches: answering 200 with no sinks, which the service would read as an answer.
	t.Run("no sinks leave the Send waiting", func(t *testing.T) {
		for _, route := range []string{send, wanted} {
			status, answer := post(route, controlSecret, epoch, body)
			if status != http.StatusServiceUnavailable || answer["error"] != "not-ready" {
				t.Fatalf("%s answer = %d %v, want 503 not-ready", route, status, answer)
			}
		}
	})

	var got []AgentRemoteSend
	asked := 0
	host.SetAgentRemote(AgentRemoteSinks{
		Wanted: func() AgentRemoteWanted {
			asked++
			return AgentRemoteWanted{SessionID: "s1", RootID: "a1a2a3a4a5a6a7a8", Folders: []AgentRemoteFolder{{Rel: "forms", On: true}},
				Links: []AgentRemoteLink{{Folder: "forms", Rel: "forms/q.html", Binding: "0123456789abcdef0123456789abcdef"}}}
		},
		Deliver: func(ctx context.Context, req AgentRemoteSend) AgentRemoteAnswer {
			got = append(got, req)
			return AgentRemoteAnswer{Outcome: AgentRemoteDelivered, Via: "resume"}
		},
	})

	// Bug it catches: a route mounted outside the bearer check.
	t.Run("a wrong bearer never reaches a sink", func(t *testing.T) {
		for _, route := range []string{send, wanted} {
			status, _ := post(route, strings.Repeat("0", len(controlSecret)), epoch, body)
			if status != http.StatusUnauthorized || len(got) != 0 || asked != 0 {
				t.Fatalf("%s status = %d with %d sends and %d asks, want 401 and none", route, status, len(got), asked)
			}
		}
	})

	// Bug it catches: a process other than the attached service relaying a Send.
	t.Run("a stale epoch never reaches a sink", func(t *testing.T) {
		for _, route := range []string{send, wanted} {
			status, answer := post(route, controlSecret, "bbbbbbbbbbbbbbbb", body)
			if status != http.StatusConflict || answer["error"] != "epoch" || len(got) != 0 || asked != 0 {
				t.Fatalf("%s answer = %d %v with %d sends and %d asks, want 409 epoch and none", route, status, answer, len(got), asked)
			}
		}
	})

	// Bug it catches: a field the sink needs dropped on the way in, or the answer reshaped.
	t.Run("the send sink gets the request and its answer goes back", func(t *testing.T) {
		status, answer := post(send, controlSecret, epoch, body)
		if status != http.StatusOK || answer["outcome"] != "delivered" || answer["via"] != "resume" {
			t.Fatalf("answer = %d %v, want 200 delivered via resume", status, answer)
		}
		if len(got) != 1 || asked != 0 {
			t.Fatalf("the send sink got %d requests and the wanted sink %d, want 1 and 0", len(got), asked)
		}
		req := got[0]
		if req.V != 1 || req.RootID != "a1a2a3a4a5a6a7a8" || req.Rel != "forms/q.html" || req.Binding != "0123456789abcdef0123456789abcdef" || req.Action != "answers" || len(req.ContentSha256) != 64 {
			t.Fatalf("request = %+v, want every field", req)
		}
	})

	// Bug it catches: the wanted route answering through the send sink, or a link reshaped.
	t.Run("the wanted sink answers the folders and links", func(t *testing.T) {
		status, answer := post(wanted, controlSecret, epoch, `{"v":1}`)
		if status != http.StatusOK || asked != 1 || len(got) != 1 {
			t.Fatalf("answer = %d %v with %d asks and %d sends, want 200, one ask, no new send", status, answer, asked, len(got))
		}
		links, _ := answer["links"].([]any)
		if answer["sessionId"] != "s1" || len(links) != 1 || links[0].(map[string]any)["binding"] != "0123456789abcdef0123456789abcdef" {
			t.Fatalf("answer = %v, want the session and its one link", answer)
		}
	})
}
