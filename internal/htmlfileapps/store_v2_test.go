package htmlfileapps

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// A store a later Hyperclay Desktop wrote keeps what this build does not know through
// a write: keys at file level, on a record and in its code state. This build
// reads a later file that says this reader is enough, and writes its own
// version. Bugs that fail it: decoding into the structs and writing them back
// (the later keys vanish), or Record without its own JSON methods.
func TestStoreV2KeepsLaterFields(t *testing.T) {
	config := t.TempDir()
	if err := os.MkdirAll(Dir(config), 0o700); err != nil {
		t.Fatal(err)
	}
	later := `{"version":3,"minReader":2,"laterList":[1,2],"apps":[{"id":"0123456789abcdef","name":"Notes","documentPath":"/x/notes.html","launcherPath":"/x/Notes.app","installedAt":"2026-12-01T00:00:00Z","owner":"elsewhere","mark":"m1","pinned":{"at":7},"code":{"accepted":["h1"],"laterCode":true}}]}`
	path := filepath.Join(Dir(config), "installed-v2.json")
	if err := os.WriteFile(path, []byte(later), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := OpenStore(config)
	if err != nil {
		t.Fatal(err)
	}
	r, ok := s.Get("0123456789abcdef")
	if !ok || r.Owner != OwnerElsewhere || r.Mark != "m1" || !reflect.DeepEqual(r.Code.Accepted, []string{"h1"}) {
		t.Fatalf("read %+v, %v", r, ok)
	}
	if _, err := s.Update(r.ID, func(x *Record) { x.Name = "Notes 2" }); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Version   int               `json:"version"`
		MinReader int               `json:"minReader"`
		LaterList json.RawMessage   `json:"laterList"`
		Apps      []json.RawMessage `json:"apps"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	if file.Version != 2 || file.MinReader != 2 || compactJSON(t, file.LaterList) != "[1,2]" || len(file.Apps) != 1 {
		t.Fatalf("file after a write:\n%s", data)
	}
	var app map[string]json.RawMessage
	if err := json.Unmarshal(file.Apps[0], &app); err != nil {
		t.Fatal(err)
	}
	if compactJSON(t, app["pinned"]) != `{"at":7}` || compactJSON(t, app["name"]) != `"Notes 2"` {
		t.Fatalf("record after a write: %s", file.Apps[0])
	}
	if code := compactJSON(t, app["code"]); !strings.Contains(code, `"laterCode":true`) || !strings.Contains(code, `"accepted":["h1"]`) {
		t.Fatalf("code state after a write: %s", code)
	}
}

func compactJSON(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	if raw == nil {
		return ""
	}
	var out bytes.Buffer
	if err := json.Compact(&out, raw); err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	return out.String()
}

// "I made this" makes an app from elsewhere yours and marks it claimed, so its
// first full access asks for the typed phrase, and accepts the code that waited
// for an answer; an app already yours stays unclaimed. Bugs that fail it: Claim
// leaving the owner, leaving Pending set (your app would ask about its code
// forever, or show code that waits in Settings), or claiming an app that was
// always yours (its full access would ask to be typed for no reason).
func TestClaimMakesTheAppYours(t *testing.T) {
	config := t.TempDir()
	s, err := OpenStore(config)
	if err != nil {
		t.Fatal(err)
	}
	elsewhere := Record{ID: NewID(), Name: "Timer", DocumentPath: "/x/timer.html", LauncherPath: "/x/Timer.app", InstalledAt: time.Now().UTC(), Owner: OwnerElsewhere, Mark: "m1",
		Code: CodeState{Accepted: []string{"aaaa"}, Pending: "bbbb"}}
	yours := Record{ID: NewID(), Name: "Notes", DocumentPath: "/x/notes.html", LauncherPath: "/x/Notes.app", InstalledAt: time.Now().UTC(), Owner: OwnerYours}
	for _, r := range []Record{elsewhere, yours} {
		if err := s.Put(r); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{elsewhere.ID, yours.ID} {
		if err := s.Claim(id); err != nil {
			t.Fatal(err)
		}
	}
	again, err := OpenStore(config)
	if err != nil {
		t.Fatal(err)
	}
	if r, _ := again.Get(elsewhere.ID); r.Owner != OwnerYours || !r.Claimed || r.Mark != "m1" || r.Code.Pending != "" || !slices.Equal(r.Code.Accepted, []string{"aaaa", "bbbb"}) {
		t.Fatalf("claimed app = %+v, want yours and claimed with its mark kept and the waiting code accepted", r)
	}
	if r, _ := again.Get(yours.ID); r.Owner != OwnerYours || r.Claimed {
		t.Fatalf("an app that was yours = %+v, want it unclaimed", r)
	}
	if err := again.Claim("0000000000000000"); !errors.Is(err, ErrNoApp) {
		t.Fatalf("Claim of no app = %v", err)
	}
}

// Locate File on the app's own file at a new place (same documentid, or code
// the app accepted, and no new download mark) moves the app and keeps its
// grants. On a different file the full access and folder grants go first, then
// the record takes the new file's owner and code with nothing claimed,
// pending, edited or run; its address stays. When the grants cannot be removed
// nothing changes. Bugs that fail it: Locate treating every file as the same
// (full access carries to a file the person never vetted), taking a new
// download that carries the app's documentid as its own file, writing the
// record before dropping the grants, or keeping the old accepted list.
func TestLocateDifferentFileDropsFullAccess(t *testing.T) {
	config := t.TempDir()
	s, err := OpenStore(config)
	if err != nil {
		t.Fatal(err)
	}
	g, err := OpenGrants(config)
	if err != nil {
		t.Fatal(err)
	}
	id := NewID()
	rec := Record{ID: id, Name: "Timer", DocumentPath: "/x/timer.html", DocumentID: "doc-1", LauncherPath: "/x/Timer.app", InstalledAt: time.Now().UTC(),
		Address: "htmlclay-fig", Owner: OwnerYours, Claimed: true, Mark: "m1",
		Code: CodeState{Accepted: []string{"h1"}, Pending: "p1", Edited: true, Ran: []string{"git"}}}
	if err := s.Put(rec); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC()
	for _, row := range []Grant{
		{AppID: id, Power: "full-access", Answer: AnswerAllow, Code: "h1", At: at},
		{AppID: id, Power: "files", Scope: "r1", Answer: AnswerAllow, Code: "h1", Root: &Root{ID: "r1", Kind: "directory", Path: "/x/notes"}, At: at},
		{AppID: id, Power: "notifications", Answer: AnswerAllow, Code: "h1", At: at},
		{AppID: id, Power: KeyClipboardRead, Answer: AnswerAllow, Code: "h1", At: at},
		{AppID: id, Power: "ai", Answer: AnswerNever, At: at},
		{AppID: id, Power: PowerCommand, Scope: "c1", Command: []string{"/bin/ls"}, Dir: "/x", Answer: AnswerAllow, At: at},
	} {
		if err := g.Put(row); err != nil {
			t.Fatal(err)
		}
	}
	drop := func() ([]string, error) { return g.DropForNewFile(id) }
	for _, pick := range []Pick{
		{Path: "/y/timer.html", DocumentID: "doc-1", Code: "h9", Owner: OwnerElsewhere, Mark: "m1"},
		{Path: "/z/timer.html", Code: "h1", Owner: OwnerYours},
	} {
		res, err := s.Locate(id, pick, drop)
		if err != nil || !res.Same || res.Owner != OwnerYours || res.Dropped != nil {
			t.Fatalf("own file at %s: %+v, %v", pick.Path, res, err)
		}
		if r, _ := s.Get(id); r.DocumentPath != pick.Path || r.Owner != OwnerYours || !r.Claimed || r.Mark != "m1" || !reflect.DeepEqual(r.Code, rec.Code) {
			t.Fatalf("own file at %s: record %+v", pick.Path, r)
		}
	}
	if len(g.Rows(id)) != 6 {
		t.Fatalf("own file kept %d grant rows, want 6", len(g.Rows(id)))
	}

	before, _ := s.Get(id)
	failing := func() ([]string, error) { return nil, errors.New("disk full") }
	if _, err := s.Locate(id, Pick{Path: "/x/other.html", Code: "h2", Owner: OwnerElsewhere}, failing); err == nil {
		t.Fatal("Locate went on after the grants could not be removed")
	}
	if res, err := s.Locate(id, Pick{Path: "/y/timer.html", DocumentID: "doc-1", Code: "h1", Owner: OwnerElsewhere, Mark: "m9"}, failing); err == nil {
		t.Fatalf("a new download carrying the app's documentid was taken as its own file: %+v", res)
	}
	if r, _ := s.Get(id); !reflect.DeepEqual(r, before) {
		t.Fatalf("a failed drop changed the record: %+v", r)
	}

	res, err := s.Locate(id, Pick{Path: "/x/other.html", DocumentID: "doc-2", Code: "h2", Owner: OwnerElsewhere, Mark: "m2", Reach: []string{"https://api.example.com"}}, drop)
	if err != nil || res.Same || res.Owner != OwnerElsewhere || !reflect.DeepEqual(res.Dropped, []string{"clipboard-read", PowerCommand, "files", "full-access"}) {
		t.Fatalf("a different file: %+v, %v", res, err)
	}
	again, err := OpenStore(config)
	if err != nil {
		t.Fatal(err)
	}
	r, _ := again.Get(id)
	if r.DocumentPath != "/x/other.html" || r.DocumentID != "doc-2" || r.Owner != OwnerElsewhere || r.Claimed || r.Mark != "m2" || r.Address != "htmlclay-fig" ||
		!reflect.DeepEqual(r.Code, CodeState{Accepted: []string{"h2"}, Reach: []string{"https://api.example.com"}}) {
		t.Fatalf("a different file: record %+v", r)
	}
	var left []string
	for _, row := range g.Rows(id) {
		left = append(left, row.Power+"/"+row.Answer)
	}
	if !reflect.DeepEqual(left, []string{"notifications/allow", "ai/never"}) {
		t.Fatalf("grant rows left: %v", left)
	}
	if _, err := again.Locate("0000000000000000", Pick{}, drop); !errors.Is(err, ErrNoApp) {
		t.Fatalf("Locate of no app = %v", err)
	}
}

// The accepted list keeps the newest eight versions, newest last, and a version
// accepted again moves to the end. Bug that fails it: an unbounded list, which
// lets every version an app ever ran keep its grants.
func TestStoreV2AcceptedListIsBounded(t *testing.T) {
	var c CodeState
	for i := range 10 {
		c.Accept(string(rune('a' + i)))
	}
	c.Accept("c")
	if got := strings.Join(c.Accepted, ""); got != "defghijc" {
		t.Fatalf("Accepted = %q, want defghijc", got)
	}
}

// A windowless service's record keeps no launcher path, and still answers for
// its document on the Mac: the person never had a launcher to throw away. Bugs
// that fail it: ForDocument requiring LauncherPresent("") on macOS, or a service
// name matched case-sensitively.
func TestStoreWindowlessService(t *testing.T) {
	config := t.TempDir()
	s, err := OpenStore(config)
	if err != nil {
		t.Fatal(err)
	}
	doc := filepath.Join(t.TempDir(), "local-search.htmlclay")
	if err := os.WriteFile(doc, []byte(`<script type="text/x-clay-app">{"window":"none"}</script>`), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := Record{ID: "0123456789abcdef", Name: "Local Search", DocumentPath: doc, LauncherPath: "",
		InstalledAt: time.Now().UTC(), Owner: OwnerYours, Windowless: true, ServiceName: "local-search",
		Provides: &ServiceSpec{Name: "local-search", Ops: map[string]OpSpec{"search": {Label: "Search"}}}}
	if err := s.Put(rec); err != nil {
		t.Fatal(err)
	}
	again, err := OpenStore(config)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := again.Get(rec.ID)
	if !ok || !got.Windowless || !got.IsService() || got.ServiceName != "local-search" || got.LauncherPath != "" {
		t.Fatalf("read back %+v, %v", got, ok)
	}
	if got.Provides == nil || got.Provides.Ops["search"].Label != "Search" {
		t.Fatalf("provides read back %+v, want the ops", got.Provides)
	}
	if _, ok := again.ForDocument(doc); !ok {
		t.Fatal("ForDocument did not answer for a windowless service")
	}
	if byName, ok := again.ByServiceName("Local-Search"); !ok || byName.ID != rec.ID {
		t.Fatalf("ByServiceName = %+v, %v, want it matched ignoring case", byName, ok)
	}
	if other, taken := again.ServiceNameTaken("LOCAL-SEARCH", "another-id"); !taken || other.ID != rec.ID {
		t.Fatalf("ServiceNameTaken = %+v, %v, want the installed service", other, taken)
	}
	if _, taken := again.ServiceNameTaken("local-search", rec.ID); taken {
		t.Fatal("ServiceNameTaken matched the record it was told to skip")
	}
	if _, taken := again.ServiceNameTaken("other-service", ""); taken {
		t.Fatal("ServiceNameTaken matched a different name")
	}
}
