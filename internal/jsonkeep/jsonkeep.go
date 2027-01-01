// Package jsonkeep reads and writes Hyperclay Desktop's stored JSON files so that a key
// this build does not know survives a read and a write. A later Hyperclay Desktop that
// only adds fields can then write a file this build still reads, and this
// build never drops what the later one wrote. Every file carries a version and
// the oldest reader version that may read it; a reader older than that refuses
// the file instead of guessing.
package jsonkeep

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
)

// Header is the two keys every kept file starts from. MinReader is the oldest
// reader version that understands the file: a version that only adds fields
// keeps it, and a version that changes what a field means raises it.
type Header struct {
	Version   int `json:"version"`
	MinReader int `json:"minReader"`
}

// ErrTooNew is a file written for readers newer than this one.
var ErrTooNew = errors.New("jsonkeep: written by a newer Hyperclay Desktop")

// Read decodes data into known, a pointer to a struct, and returns the file's
// header and every top-level key known does not name. reader is the version
// this build reads; a file whose minReader is above it is refused with
// ErrTooNew and known is left untouched. A file with no minReader is read as
// needing its own version.
func Read(data []byte, reader int, known any) (Header, map[string]json.RawMessage, error) {
	var h Header
	if err := json.Unmarshal(data, &h); err != nil {
		return Header{}, nil, err
	}
	if h.MinReader == 0 {
		h.MinReader = h.Version
	}
	if h.MinReader > reader {
		return h, nil, fmt.Errorf("%w: it needs a reader of version %d, and this one reads version %d", ErrTooNew, h.MinReader, reader)
	}
	extra, err := Split(data, known)
	if err != nil {
		return h, nil, err
	}
	delete(extra, "version")
	delete(extra, "minReader")
	if len(extra) == 0 {
		extra = nil
	}
	return h, extra, nil
}

// Write encodes known with the header and the kept keys, indented, with a
// trailing newline. A kept key that known also names is dropped: known wins.
func Write(known any, h Header, extra map[string]json.RawMessage) ([]byte, error) {
	data, err := Join(known, extra)
	if err != nil {
		return nil, err
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, err
	}
	all["version"], _ = json.Marshal(h.Version)
	all["minReader"], _ = json.Marshal(h.MinReader)
	out, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// Split decodes raw, one JSON object, into known and returns the keys known
// does not name. Names match as encoding/json matches them, ignoring case.
// It returns nil when every key is known.
func Split(raw json.RawMessage, known any) (map[string]json.RawMessage, error) {
	var all map[string]json.RawMessage
	if err := json.Unmarshal(raw, &all); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, known); err != nil {
		return nil, err
	}
	names := fieldNames(reflect.TypeOf(known))
	var extra map[string]json.RawMessage
	for key, value := range all {
		if names.has(key) {
			continue
		}
		if extra == nil {
			extra = map[string]json.RawMessage{}
		}
		extra[key] = value
	}
	return extra, nil
}

// Join encodes known, a struct, with the kept keys added beside its own.
func Join(known any, extra map[string]json.RawMessage) ([]byte, error) {
	data, err := json.Marshal(known)
	if err != nil || len(extra) == 0 {
		return data, err
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, err
	}
	names := fieldNames(reflect.TypeOf(known))
	for key, value := range extra {
		if !names.has(key) {
			all[key] = value
		}
	}
	return json.Marshal(all)
}

type nameSet []string

func (n nameSet) has(key string) bool {
	for _, name := range n {
		if strings.EqualFold(name, key) {
			return true
		}
	}
	return false
}

// fieldNames is every JSON key a struct type's exported fields decode from.
func fieldNames(t reflect.Type) nameSet {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return nil
	}
	var names nameSet
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, _, _ := strings.Cut(tag, ",")
		if f.Anonymous && name == "" {
			names = append(names, fieldNames(f.Type)...)
			continue
		}
		if name == "" {
			name = f.Name
		}
		names = append(names, name)
	}
	return names
}
