package wire

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/panphora/htmlclay/internal/logging"
)

// TestMain pins HOME for the whole package so nothing here touches the real
// ~/htmlclay.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "htmlclay-test-home")
	if err != nil {
		fmt.Fprintln(os.Stderr, "test home:", err)
		os.Exit(1)
	}
	os.Setenv("HOME", home)
	os.Setenv("USERPROFILE", home)
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

func writeHelperDocument(t *testing.T, path string, names ...string) {
	t.Helper()
	var metas strings.Builder
	for _, name := range names {
		fmt.Fprintf(&metas, "<meta name=\"htmlclay-helper\" content=\"%s\">", name)
	}
	if err := os.WriteFile(path, []byte("<!doctype html><head>"+metas.String()+"</head><body></body>"), 0644); err != nil {
		t.Fatal(err)
	}
}

func observer(t *testing.T, c *Core, file string) *Sub {
	t.Helper()
	sub := &Sub{Key: file, Ch: make(chan []byte, 64), Done: make(chan struct{})}
	if _, _, err := c.Hub.Add(sub, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Hub.Remove(sub) })
	return sub
}

func receiveHelperEnvelope(t *testing.T, sub *Sub) Envelope {
	t.Helper()
	select {
	case raw := <-sub.Ch:
		env, err := DecodeEnvelope(raw)
		if err != nil {
			t.Fatal(err)
		}
		return env
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for helper frame")
		return Envelope{}
	}
}

func receiveHelperType(t *testing.T, sub *Sub, typ, id string) Envelope {
	t.Helper()
	for i := 0; i < 8; i++ {
		env := receiveHelperEnvelope(t, sub)
		if env.Type == typ && env.ID == id {
			return env
		}
	}
	t.Fatalf("did not receive %s for %s", typ, id)
	return Envelope{}
}

func helperErrorCode(t *testing.T, env Envelope) string {
	t.Helper()
	var payload struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(env.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	return payload.Code
}

type fakeDocs struct {
	root   string
	mu     sync.Mutex
	mayUse bool
	leases int
	pokes  int
}

func (f *fakeDocs) Caller(r *http.Request) (isBrowser, ok bool) {
	if r.Header.Get("Sec-Fetch-Site") == "same-origin" {
		return true, true
	}
	if r.Header.Get("Sec-Fetch-Site") == "" && r.Header.Get("Origin") == "" {
		return false, true
	}
	return false, false
}

func (f *fakeDocs) Target(r *http.Request, isBrowser bool, supplied string) (Document, bool) {
	if isBrowser {
		u, err := url.Parse(PageURL(r))
		if err != nil || u.Path == "" {
			return Document{}, false
		}
		return f.At(filepath.Join(f.root, path.Base(u.Path)))
	}
	return f.At(supplied)
}

func (f *fakeDocs) At(p string) (Document, bool) {
	if filepath.Dir(p) != f.root {
		return Document{}, false
	}
	if _, err := os.Stat(p); err != nil {
		return Document{}, false
	}
	return Document{Path: p, Name: filepath.Base(p)}, true
}

func (f *fakeDocs) MayUsePrograms(doc Document, isBrowser bool, presented string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.mayUse
}

func (f *fakeDocs) OpenHistory(doc Document) error { return nil }
func (f *fakeDocs) Lease(doc Document)             { f.mu.Lock(); f.leases++; f.mu.Unlock() }
func (f *fakeDocs) Unlease(doc Document)           { f.mu.Lock(); f.leases--; f.mu.Unlock() }
func (f *fakeDocs) Poke(doc Document)              { f.mu.Lock(); f.pokes++; f.mu.Unlock() }
func (f *fakeDocs) Internal(absPath string) bool   { return false }

type fakePolicy struct {
	mu           sync.Mutex
	aiOffered    bool
	aiOn         bool
	aiAsk        bool
	aiFiles      bool
	toolReady    bool
	bound        bool
	appInstalled map[string]bool
	relayBlocked map[string]bool
	asked        []string
}

func (p *fakePolicy) AIEditOffered() bool           { return p.aiOffered }
func (p *fakePolicy) AIEditFor(string) (bool, bool) { return p.aiOn, p.aiAsk }
func (p *fakePolicy) AppInstalled(doc string) bool  { return p.appInstalled[doc] }
func (p *fakePolicy) RelayBlockedDocument(doc string) bool {
	return p.relayBlocked[doc]
}
func (p *fakePolicy) AskAIEdit(document string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked = append(p.asked, document)
}
func (p *fakePolicy) AIEditFiles(string) bool                       { return p.aiFiles }
func (p *fakePolicy) AIToolReady() bool                             { return p.toolReady }
func (p *fakePolicy) AgentSessionBound(string) bool                 { return p.bound }
func (p *fakePolicy) AIEditEngines() (string, map[string][]string)  { return "", nil }
func (p *fakePolicy) AIEditModels() map[string]string               { return nil }
func (p *fakePolicy) AIEditEfforts() map[string]string              { return nil }
func (*fakePolicy) NoteAIEditResult(string, string, string, string) {}
func (*fakePolicy) NoteRetiredHelper()                              {}
func (*fakePolicy) NoteDocumentSaved(string, []byte)                {}

func newFakeCore(t *testing.T) (*Core, *fakeDocs, *fakePolicy, string) {
	t.Helper()
	root := t.TempDir()
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	docs := &fakeDocs{root: root, mayUse: true}
	policy := &fakePolicy{}
	core := NewCore(docs, policy, logging.NewStdout(), func(w http.ResponseWriter, status int, message string) { http.Error(w, message, status) })
	t.Cleanup(core.Shutdown)
	file := filepath.Join(root, "doc.htmlclay")
	writeHelperDocument(t, file, "marker")
	return core, docs, policy, file
}
