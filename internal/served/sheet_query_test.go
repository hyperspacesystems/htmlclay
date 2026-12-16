package served

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sheetCasesDir = "../dataapi/testdata/conformance/sheet"

// sheetQueryCase is one params-* case: the page, the query it sends, and what it must answer.
type sheetQueryCase struct {
	name, params, html string
	ok                 bool
	expected           []byte
}

func sheetQueryCases(t *testing.T) []sheetQueryCase {
	t.Helper()
	metas, err := filepath.Glob(filepath.Join(sheetCasesDir, "params-*.meta"))
	if err != nil || len(metas) == 0 {
		t.Fatalf("no params cases in %s (%v)", sheetCasesDir, err)
	}
	var out []sheetQueryCase
	for _, metaPath := range metas {
		base := strings.TrimSuffix(metaPath, ".meta")
		meta, err := os.ReadFile(metaPath)
		if err != nil {
			t.Fatal(err)
		}
		c := sheetQueryCase{name: filepath.Base(base)}
		for _, line := range strings.Split(string(meta), "\n") {
			if v, ok := strings.CutPrefix(line, "params:"); ok {
				c.params = strings.TrimSpace(v)
			}
			if v, ok := strings.CutPrefix(line, "expect:"); ok {
				c.ok = strings.TrimSpace(v) == "ok"
			}
		}
		if !namesSheetParam(c.params) {
			continue
		}
		html, err := os.ReadFile(base + ".html")
		if err != nil {
			t.Fatal(err)
		}
		c.html = string(html)
		suffix := ".error.json"
		if c.ok {
			suffix = ".expected.json"
		}
		if c.expected, err = os.ReadFile(base + suffix); err != nil {
			t.Fatal(err)
		}
		out = append(out, c)
	}
	if len(out) < 8 {
		t.Fatalf("only %d sheet query cases found", len(out))
	}
	return out
}

func namesSheetParam(params string) bool {
	for _, piece := range strings.Split(params, "&") {
		key, _, _ := strings.Cut(piece, "=")
		switch key {
		case "shape", "sheet", "range", "render":
			return true
		}
	}
	return false
}

func newSheetQueryServer(t *testing.T, html string) *rootServer {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "book.htmlclay"), []byte(html), 0o644); err != nil {
		t.Fatal(err)
	}
	registry := newConsentRegistry(dir, nil)
	registry.Ready()
	return &rootServer{baseDir: registry.BaseReal(), registry: registry}
}

func getSheetQuery(t *testing.T, srv *rootServer, name, rawQuery string) *httptest.ResponseRecorder {
	t.Helper()
	target := "/_/api/" + name
	if rawQuery != "" {
		target += "?" + rawQuery
	}
	recorder := httptest.NewRecorder()
	srv.ServeHTTP(recorder, withLocalPort(newGateRequest("GET", target, nil), 4321))
	return recorder
}

func compactJSON(t *testing.T, raw []byte) string {
	t.Helper()
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		t.Fatalf("not JSON: %v: %s", err, raw)
	}
	return buf.String()
}

// Bug this guards: the folder host ignored shape, sheet, range and render, answering every sheet
// query with the whole workbook and never refusing a bad one.
func TestServedSheetQueryCases(t *testing.T) {
	for _, c := range sheetQueryCases(t) {
		t.Run(c.name, func(t *testing.T) {
			srv := newSheetQueryServer(t, c.html)
			w := getSheetQuery(t, srv, "book.htmlclay", c.params)
			if c.ok {
				if w.Code != 200 {
					t.Fatalf("status = %d: %s", w.Code, w.Body.String())
				}
				if got, want := compactJSON(t, w.Body.Bytes()), compactJSON(t, c.expected); got != want {
					t.Errorf("body = %s\nwant  = %s", got, want)
				}
				return
			}
			var want struct {
				Message string `json:"message"`
				Status  int    `json:"status"`
				Code    string `json:"code"`
			}
			if err := json.Unmarshal(c.expected, &want); err != nil {
				t.Fatal(err)
			}
			var got struct{ Error, Message, Code string }
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatalf("status %d, not JSON: %s", w.Code, w.Body.String())
			}
			if w.Code != want.Status || got.Error != "Invalid sheet query" || got.Code != want.Code || got.Message != want.Message {
				t.Errorf("answer = %d %s, want %d Invalid sheet query %s %q", w.Code, w.Body.String(), want.Status, want.Code, want.Message)
			}
		})
	}
}

// Bug this guards: a refusal that waited for the file would tell a caller which files exist.
func TestServedSheetQueryRefusedBeforeTheFileIsResolved(t *testing.T) {
	srv := newSheetQueryServer(t, "<html><body></body></html>")
	w := getSheetQuery(t, srv, "missing.htmlclay", "range=A1&range=B2")
	want := `{"error":"Invalid sheet query","message":"range appears 2 times; send it once","code":"bad_query"}`
	if w.Code != 400 || compactJSON(t, w.Body.Bytes()) != want {
		t.Errorf("answer = %d %s, want 400 %s", w.Code, w.Body.String(), want)
	}
}

// Bug this guards: a partial read stored in the /_/api cache file would answer later whole reads.
func TestServedSheetQueryLeavesTheWholeReadAlone(t *testing.T) {
	var index sheetQueryCase
	for _, c := range sheetQueryCases(t) {
		if c.name == "params-index" {
			index = c
		}
	}
	if index.html == "" {
		t.Fatal("params-index case missing")
	}
	srv := newSheetQueryServer(t, index.html)
	whole := getSheetQuery(t, srv, "book.htmlclay", "")
	if whole.Code != 200 {
		t.Fatalf("whole read = %d: %s", whole.Code, whole.Body.String())
	}
	if w := getSheetQuery(t, srv, "book.htmlclay", "shape=index"); w.Code != 200 {
		t.Fatalf("index read = %d: %s", w.Code, w.Body.String())
	}
	again := getSheetQuery(t, srv, "book.htmlclay", "")
	if compactJSON(t, again.Body.Bytes()) != compactJSON(t, whole.Body.Bytes()) {
		t.Errorf("whole read after a sheet query = %s, want %s", again.Body.String(), whole.Body.String())
	}
}
