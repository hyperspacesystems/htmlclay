package wire

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/panphora/htmlclay/internal/builtin"
)

// wantRefusal reads a refusal's source and code out of an envelope.
func wantRefusal(t *testing.T, env Envelope) (source, code string) {
	t.Helper()
	var payload struct {
		Source string `json:"source"`
		Code   string `json:"code"`
	}
	if err := json.Unmarshal(env.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	return payload.Source, payload.Code
}

func discoveryNames(meta []HelperMeta) []string {
	names := make([]string, 0, len(meta))
	for _, m := range meta {
		names = append(names, m.Name)
	}
	return names
}

func TestRetiredHelpersSayWhatToUseInstead(t *testing.T) {
	t.Run("a carried program request is refused", func(t *testing.T) {
		core, _, policy, file := newFakeCore(t)
		policy.aiOffered = true
		srv := httptest.NewServer(core.WireMux())
		t.Cleanup(srv.Close)

		sub := observer(t, core, file)
		body := fmt.Sprintf(`{"type":"wire/request","id":"p1","helper":%q,"payload":{"program":"count"}}`, carriedHelperName)
		if resp := sendFrame(t, srv, body, "doc.htmlclay"); resp.StatusCode != http.StatusOK {
			t.Fatalf("page request refused: %d", resp.StatusCode)
		}
		refusal := receiveHelperType(t, sub, "wire/error", "p1")
		if source, code := wantRefusal(t, refusal); source != "host" || code != "programs_unavailable" {
			t.Fatalf("refusal = %s/%s, want host/programs_unavailable", source, code)
		}
		if refusal.Text != programsUnavailableText {
			t.Fatalf("refusal text = %q, want the programs unavailable text", refusal.Text)
		}
	})

	t.Run("every built in program is absent and refused", func(t *testing.T) {
		core, _, policy, file := newFakeCore(t)
		policy.aiOffered = true
		srv := httptest.NewServer(core.WireMux())
		t.Cleanup(srv.Close)

		if _, meta := core.HelperDiscovery(file); containsAny(discoveryNames(meta), builtin.IDs) {
			t.Fatalf("discovery still lists a built in program: %v", discoveryNames(meta))
		}
		sub := observer(t, core, file)
		for i, name := range builtin.IDs {
			id := fmt.Sprintf("b%d", i)
			body := fmt.Sprintf(`{"type":"wire/request","id":%q,"helper":%q,"payload":{}}`, id, name)
			if resp := sendFrame(t, srv, body, "doc.htmlclay"); resp.StatusCode != http.StatusOK {
				t.Fatalf("%s request refused: %d", name, resp.StatusCode)
			}
			refusal := receiveHelperType(t, sub, "wire/error", id)
			if source, code := wantRefusal(t, refusal); source != "host" || code != "programs_unavailable" {
				t.Fatalf("%s refusal = %s/%s, want host/programs_unavailable", name, source, code)
			}
			if refusal.Text != programsUnavailableText {
				t.Fatalf("%s refusal text = %q, want the programs unavailable text", name, refusal.Text)
			}
		}
	})

	t.Run("ai tools is absent and refused", func(t *testing.T) {
		core, _, policy, file := newFakeCore(t)
		policy.aiOffered = true
		srv := httptest.NewServer(core.WireMux())
		t.Cleanup(srv.Close)

		if _, meta := core.HelperDiscovery(file); containsAny(discoveryNames(meta), []string{"ai-tools"}) {
			t.Fatalf("discovery still lists ai-tools: %v", discoveryNames(meta))
		}
		sub := observer(t, core, file)
		body := `{"type":"wire/request","id":"t1","helper":"ai-tools","payload":{}}`
		if resp := sendFrame(t, srv, body, "doc.htmlclay"); resp.StatusCode != http.StatusOK {
			t.Fatalf("ai-tools request refused: %d", resp.StatusCode)
		}
		refusal := receiveHelperType(t, sub, "wire/error", "t1")
		if source, code := wantRefusal(t, refusal); source != "host" || code != "ai_unavailable" {
			t.Fatalf("refusal = %s/%s, want host/ai_unavailable", source, code)
		}
		if refusal.Text != aiToolsUnavailableText {
			t.Fatalf("refusal text = %q, want the AI tools unavailable text", refusal.Text)
		}
	})
}

func containsAny(have, want []string) bool {
	for _, w := range want {
		for _, h := range have {
			if h == w {
				return true
			}
		}
	}
	return false
}

func TestUnattachedDeclaredHelperSaysWhy(t *testing.T) {
	core, _, _, file := newFakeCore(t)
	writeHelperDocument(t, file, "search")
	srv := httptest.NewServer(core.WireMux())
	t.Cleanup(srv.Close)

	body := `{"type":"wire/request","id":"s1","helper":"search","payload":{}}`
	resp := sendFrame(t, srv, body, "doc.htmlclay")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("page request refused: %d", resp.StatusCode)
	}
	var reply struct {
		Delivered int `json:"delivered"`
		Refused   struct {
			Source  string `json:"source"`
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"refused"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&reply); err != nil {
		t.Fatal(err)
	}
	if reply.Delivered != 0 {
		t.Fatalf("delivered = %d, want 0", reply.Delivered)
	}
	if reply.Refused.Code != "programs_unavailable" || reply.Refused.Message != programsUnavailableText {
		t.Fatalf("refused = %+v, want the programs unavailable text", reply.Refused)
	}

	q := url.Values{"role": {"handler"}, "file": {file}, "mode": {"jsonl"}}
	handlerResp, err := http.Get(srv.URL + "/_/wire/subscribe?" + q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handlerResp.Body.Close() })
	if handlerResp.StatusCode != http.StatusOK {
		t.Fatalf("handler subscription refused: %d", handlerResp.StatusCode)
	}
	handler := streamFrames(t, handlerResp.Body)
	waitSubscribers(t, core, file, 1)
	sendFrame(t, srv, body, "doc.htmlclay")
	request := handler.waitFor(t, "wire/request", "s1")
	if request.Helper != "search" {
		t.Fatalf("handler received helper %q, want search", request.Helper)
	}
}

func TestRelayBlockedWhereAnHTMLFileRunsPrograms(t *testing.T) {
	core, _, policy, file := newFakeCore(t)
	root := filepath.Dir(file)
	write := func(name, html string) string {
		t.Helper()
		p := filepath.Join(root, name)
		if err := os.WriteFile(p, []byte(html), 0644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	carried := write("carried.htmlclay", `<!doctype html><html><head><script type="text/x-clay-program" name="count">export default async () => 1</script></head><body></body></html>`)
	aiPlugin := write("ai.htmlclay", `<!doctype html><html><head><script src="/clay.js?plugins=ai"></script></head><body></body></html>`)
	appDecl := write("app-decl.htmlclay", `<!doctype html><html><head><script src="/clay.js?plugins=sync"></script><script type="text/x-clay-app">{"can":["full-access"]}</script></head><body></body></html>`)
	zeroDeclInstalled := write("installed.htmlclay", `<!doctype html><html><head><script src="/clay.js?plugins=sync"></script></head><body><p>Timer</p></body></html>`)
	policy.appInstalled = map[string]bool{zeroDeclInstalled: true}
	plain := write("plain.htmlclay", `<!doctype html><html><head><title>Notes</title></head><body><p>A note.</p></body></html>`)
	policyBlocked := write("agent-bound.htmlclay", `<!doctype html><html><head><title>Notes</title></head><body><p>A note.</p></body></html>`)
	policy.relayBlocked = map[string]bool{policyBlocked: true}

	if !core.RelayBlocked(carried) {
		t.Fatal("live sync is allowed into an HTML file that carries a program")
	}
	if !core.RelayBlocked(aiPlugin) {
		t.Fatal("live sync is allowed into an HTML file that runs AI with tools")
	}
	if !core.RelayBlocked(appDecl) {
		t.Fatal("live sync relay is allowed into an HTML file declaring text/x-clay-app")
	}
	if !core.RelayBlocked(zeroDeclInstalled) {
		t.Fatal("live sync relay is allowed into an installed zero-declaration HTML file app")
	}
	bound := write("bound.htmlclay", `<!doctype html><html><body><p>A note.</p></body></html>`)
	core.BindHelpers(bound)
	if !core.RelayBlocked(bound) {
		t.Fatal("live sync is allowed into an HTML file with helpers bound")
	}
	if !core.RelayBlocked(policyBlocked) {
		t.Fatal("live sync relay is allowed into an HTML file the relay policy blocks")
	}
	if !core.RelayBlockedFor(policyBlocked, []byte(`<!doctype html><html><body><p>A note.</p></body></html>`)) {
		t.Fatal("live sync relay is allowed for a save of an HTML file the relay policy blocks")
	}
	if core.WhileRelayAllowed(policyBlocked, func() { t.Fatal("relayed a snapshot into an HTML file the relay policy blocks") }) {
		t.Fatal("WhileRelayAllowed reported it relayed into an HTML file the relay policy blocks")
	}
	if core.RelayBlocked(plain) {
		t.Fatal("live sync is refused for a plain Block Editor page")
	}
	if core.RelayBlockedFor(plain, []byte(`<!doctype html><html><body><p>A note.</p></body></html>`)) {
		t.Fatal("live sync relay is refused for a save of a plain Block Editor page")
	}
	if core.WhileRelayAllowed(carried, func() { t.Fatal("relayed a snapshot into an HTML file that carries a program") }) {
		t.Fatal("WhileRelayAllowed reported it relayed into an HTML file that carries a program")
	}
	if core.WhileRelayAllowed(appDecl, func() { t.Fatal("relayed a snapshot into an HTML file declaring text/x-clay-app") }) {
		t.Fatal("WhileRelayAllowed reported it relayed into an HTML file declaring text/x-clay-app")
	}
	if core.WhileRelayAllowed(zeroDeclInstalled, func() { t.Fatal("relayed a snapshot into an installed HTML file app") }) {
		t.Fatal("WhileRelayAllowed reported it relayed into an installed HTML file app")
	}
	if !core.WhileRelayAllowed(plain, func() {}) {
		t.Fatal("WhileRelayAllowed refused a plain Block Editor page")
	}
}
