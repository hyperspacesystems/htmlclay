package jsonkeep

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

type item struct {
	ID    string                     `json:"id"`
	Name  string                     `json:"name,omitempty"`
	Extra map[string]json.RawMessage `json:"-"`
}

func (it *item) UnmarshalJSON(data []byte) error {
	type plain item
	var p plain
	extra, err := Split(data, &p)
	if err != nil {
		return err
	}
	*it = item(p)
	it.Extra = extra
	return nil
}

func (it item) MarshalJSON() ([]byte, error) {
	type plain item
	return Join(plain(it), it.Extra)
}

func compact(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := json.Compact(&buf, data); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type file struct {
	Items []item `json:"items"`
}

// A later Hyperclay Desktop adds keys to the file and to each record; this build reads
// the file, changes a field it knows and writes it back, and every key it did
// not know is still there with its value, and a kept key never brings back a
// field this build cleared, in any case of its name. Bugs that fail it: Write
// encoding only the known struct, a record's MarshalJSON dropping its kept
// keys, Join laying the kept keys over the known fields, or matching key names
// by case when encoding/json does not.
func TestKeepsUnknownFieldsThroughAWrite(t *testing.T) {
	later := `{"version":2,"minReader":2,"items":[{"id":"a","name":"Notes","pinned":{"at":7}}],"laterList":[1,2,3]}`
	var f file
	h, extra, err := Read([]byte(later), 2, &f)
	if err != nil {
		t.Fatal(err)
	}
	if h != (Header{Version: 2, MinReader: 2}) || len(f.Items) != 1 || f.Items[0].Name != "Notes" {
		t.Fatalf("read %+v %+v", h, f)
	}
	f.Items[0].Name = "Notes 2"
	out, err := Write(f, h, extra)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(compact(t, out), &got); err != nil {
		t.Fatal(err)
	}
	if string(got["laterList"]) != "[1,2,3]" {
		t.Fatalf("the file-level key a later version added is gone: %s", out)
	}
	if string(got["version"]) != "2" || string(got["minReader"]) != "2" {
		t.Fatalf("header not written: %s", out)
	}
	var items []map[string]json.RawMessage
	if err := json.Unmarshal(got["items"], &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || string(items[0]["pinned"]) != `{"at":7}` || string(items[0]["name"]) != `"Notes 2"` {
		t.Fatalf("the record lost a key a later version added, or the change: %s", got["items"])
	}
	if !strings.HasSuffix(string(out), "}\n") {
		t.Fatalf("no trailing newline: %q", out)
	}
	stale, err := json.Marshal(item{ID: "b", Extra: map[string]json.RawMessage{"name": json.RawMessage(`"Old"`), "Name": json.RawMessage(`"Old"`), "pinned": json.RawMessage(`true`)}})
	if err != nil || string(stale) != `{"id":"b","pinned":true}` {
		t.Fatalf("a cleared field came back from the kept keys: %s, %v", stale, err)
	}
}

// A file whose minReader is above this build's reader version is refused with
// a message, and nothing is decoded from it; a file with no minReader needs a
// reader of its own version. Bugs that fail it: reading a newer file anyway,
// which would drop or misread what its fields now mean.
func TestRefusesAFileForANewerReader(t *testing.T) {
	for _, data := range []string{`{"version":3,"minReader":3,"items":[{"id":"a"}]}`, `{"version":3,"items":[{"id":"a"}]}`} {
		var f file
		_, _, err := Read([]byte(data), 2, &f)
		if !errors.Is(err, ErrTooNew) || !strings.Contains(err.Error(), "version 3") {
			t.Fatalf("Read(%s) = %v, want ErrTooNew naming version 3", data, err)
		}
		if len(f.Items) != 0 {
			t.Fatalf("a refused file was decoded: %+v", f)
		}
	}
	var f file
	if _, _, err := Read([]byte(`{"version":3,"minReader":2,"items":[]}`), 2, &f); err != nil {
		t.Fatalf("a later version that only adds fields must still read: %v", err)
	}
}
