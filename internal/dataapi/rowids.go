package dataapi

import (
	"encoding/json"
	"strings"
)

type idRow struct {
	path []any
	id   string
}

type idLists struct {
	order []string
	rows  map[string][]idRow
}

func withPart(path []any, part any) []any {
	return append(append(make([]any, 0, len(path)+1), path...), part)
}

func rowHasID(v Value) bool {
	o, ok := v.(*Object)
	if !ok {
		return false
	}
	_, has := o.Get("id")
	return has
}

// collect finds every list whose rows carry an id field, keyed by its rule path with each index
// written as "*". A row with no id on the page reads back as id: null. Port of row-ids.js rowLists.
func (l *idLists) collect(v Value, path []any) {
	switch t := v.(type) {
	case []Value:
		rows := len(t) > 0
		for _, item := range t {
			if !rowHasID(item) {
				rows = false
				break
			}
		}
		if rows {
			parts := make([]any, len(path))
			for i, part := range path {
				if _, isIndex := part.(int); isIndex {
					parts[i] = "*"
				} else {
					parts[i] = part
				}
			}
			keyBytes, _ := json.Marshal(parts)
			key := string(keyBytes)
			if _, seen := l.rows[key]; !seen {
				l.order = append(l.order, key)
			}
			for i, item := range t {
				id, _ := item.(*Object).Get("id")
				text := ""
				if id != nil {
					text = jsString(id)
				}
				l.rows[key] = append(l.rows[key], idRow{path: withPart(path, i), id: text})
			}
		}
		for i, item := range t {
			l.collect(item, withPart(path, i))
		}
	case *Object:
		for _, k := range t.Keys() {
			item, _ := t.Get(k)
			l.collect(item, withPart(path, k))
		}
	}
}

func rowLists(v Value) *idLists {
	l := &idLists{rows: map[string][]idRow{}}
	l.collect(v, nil)
	return l
}

func blankID(id string) bool { return jsTrim(id) == "" }

func joinPath(path []any) string {
	parts := make([]string, len(path))
	for i, part := range path {
		parts[i] = jsString(part)
	}
	return strings.Join(parts, ".")
}

// checkRowIDs is row-ids.js checkRowIds: an agent's write may not leave more rows without an id, or
// more repeats of one id, in a list than the list had before.
func checkRowIDs(before, after Value) error {
	old := rowLists(before)
	now := rowLists(after)
	for _, key := range now.order {
		wasEmpty := 0
		wasCounts := map[string]int{}
		for _, row := range old.rows[key] {
			if blankID(row.id) {
				wasEmpty++
			} else {
				wasCounts[row.id]++
			}
		}
		empty := 0
		counts := map[string]int{}
		first := map[string]string{}
		for _, row := range now.rows[key] {
			if blankID(row.id) {
				empty++
				if empty > wasEmpty {
					return &NewRowNeedsId{Path: row.path}
				}
				continue
			}
			counts[row.id]++
			allowed := wasCounts[row.id]
			if allowed < 1 {
				allowed = 1
			}
			if counts[row.id] == 1 {
				first[row.id] = joinPath(row.path)
			} else if counts[row.id] > allowed {
				return &DuplicateRowId{Path: row.path, ID: row.id, First: first[row.id]}
			}
		}
	}
	return nil
}
