package dataapi

import (
	"bytes"

	"golang.org/x/net/html"
)

// WriteResult is what a write produced. Changed reports whether the body moved anything; Spliced
// reports whether the output is the original bytes with the changed spans replaced rather than a
// whole-document render. A splice is only reported when it could be proved, so a false Spliced with
// a true Changed means the file was written correctly but re-serialized in full.
type WriteResult struct {
	HTML    []byte
	Changed bool
	Spliced bool
	// Stale is true when a rule reads a computed value (computed.go), which this write did not
	// recalculate. It never changes the bytes.
	Stale bool
}

// WriteOptions changes how a write applies its body. StrictRows is for an agent's write: a new row
// starts blank instead of copying the row it was cloned from, must carry an id when its rule has
// one, and no two rows under one rule path may share an id.
type WriteOptions struct {
	StrictRows bool
}

// WriteDocument applies data to src through the document's own rules tag under the content-only
// policy. It never returns partial output: every error is returned before any bytes are produced.
func WriteDocument(src []byte, data Value, token string) (*WriteResult, error) {
	return WriteDocumentWith(src, data, token, WriteOptions{})
}

// WriteDocumentWith is WriteDocument with options.
func WriteDocumentWith(src []byte, data Value, token string, opts WriteOptions) (*WriteResult, error) {
	return writeDocument(src, data, func(d *Document) (Value, string, error) {
		found, err := d.FindRulesIn(token)
		if err != nil {
			return nil, "", err
		}
		if found == nil {
			return nil, "", &NoRulesTag{Token: token}
		}
		return found.Rules, found.Version, nil
	}, opts)
}

// WriteDocumentWithRules applies caller rules without reading a document rules tag.
func WriteDocumentWithRules(src []byte, data Value, rules Value) (*WriteResult, error) {
	switch rules.(type) {
	case string, []Value, *Object:
	default:
		return nil, &RulesParseError{Message: "Invalid extraction rules: expected a selector, array, or object."}
	}
	return writeDocument(src, data, func(_ *Document) (Value, string, error) { return rules, "1", nil }, WriteOptions{})
}

// writeDocument is the shared write pipeline. resolve turns the parsed document into the rules to
// apply, so the tag face and the caller-rules face run the same plan, policy and splice.
func writeDocument(src []byte, data Value, resolve func(*Document) (Value, string, error), opts WriteOptions) (*WriteResult, error) {
	// The BOM is not part of the document and x/net/html would parse it as text, so the whole write
	// runs on the bytes after it and the mark is put back on the output. Spans and the splice edit
	// the same BOM-less body; a no-op write returns the original src, mark included.
	var bom []byte
	body := src
	if bytes.HasPrefix(src, utf8BOM) {
		bom = src[:len(utf8BOM)]
		body = src[len(utf8BOM):]
	}

	d, err := ParseBytes(body)
	if err != nil {
		return nil, err
	}

	rules, version, err := resolve(d)
	if err != nil {
		return nil, err
	}
	codecs := map[string]Codec{"sheet": SheetCodec}
	if err := checkCodecRules(rules, version, codecs); err != nil {
		return nil, err
	}
	data = withoutMeta(rules, data)

	unknownKeys, unmatched, err := planWrite(d.Root, rules, data)
	if err != nil {
		return nil, err
	}
	if len(unknownKeys) > 0 || len(unmatched) > 0 {
		return nil, &WriteRejected{UnknownKeys: unknownKeys, Unmatched: unmatched}
	}

	var mismatches []Mismatch
	validateShape(rules, data, nil, &mismatches)
	if len(mismatches) > 0 {
		return nil, &ShapeMismatch{Mismatches: mismatches}
	}

	// The spans describe the tree as it was parsed, so they have to be taken before apply runs:
	// a write that clones an element would otherwise find a byte range for the clone, copied from
	// the source it was cloned from. Nothing above this line touched the tree, and a write the
	// plan rejected never gets here at all.
	spans, owner := sourceSpans(d, body)

	var subset Value = rules
	var before Value
	if opts.StrictRows {
		subset = writtenRules(rules, data)
		before, err = extractAt(d, d.Root, subset, trace{})
		if err != nil {
			return nil, err
		}
	}

	w := &writer{
		d:          d,
		codecs:     codecs,
		dirty:      map[*html.Node]bool{},
		cloned:     map[*html.Node]bool{},
		spans:      spans,
		owner:      owner,
		strictRows: opts.StrictRows,
	}
	if _, err := w.applyAt(d.Root, rules, data, 0, nil); err != nil {
		return nil, err
	}
	if len(w.refusals) > 0 {
		return nil, &WriteRefused{Refusals: w.refusals}
	}

	if len(w.dirty) == 0 {
		return &WriteResult{HTML: src, Changed: false, Spliced: true, Stale: hasComputedRules(d.Root, rules)}, nil
	}
	result := w.splice(body, []byte(outerHTML(d, d.Root)))
	// Stale is judged on the bytes written, re-parsed, as the reference does: the tree apply left
	// behind can differ from what a reader of the file sees (an attribute set as readOnly reads
	// back as readonly).
	written, err := ParseBytes(result.HTML)
	if err != nil {
		return nil, err
	}
	if opts.StrictRows {
		after, err := extractAt(written, written.Root, subset, trace{})
		if err != nil {
			return nil, err
		}
		if err := checkRowIDs(before, after); err != nil {
			return nil, err
		}
	}
	result.Stale = hasComputedRules(written.Root, rules)
	// Only a write that changed the bytes leaves the mark, as the reference does: a typed value equal
	// to the stored text (1 into value="1") dirties the tree but splices back the same bytes.
	if result.Changed && result.Stale && hasComputedRulesBesideSheets(written.Root, rules) {
		result.HTML = withStaleMark(result.HTML)
	}
	if len(bom) > 0 {
		result.HTML = append(append([]byte{}, bom...), result.HTML...)
	}
	return result, nil
}

// writtenRules is write.js writtenRules: the top-level subset of rules the payload names, which is
// exactly what the round-trip guard checks. An omitted rule is not part of this write. A scalar or
// list rule already IS the whole projection.
func writtenRules(rules, data Value) Value {
	rulesObj, ok := rules.(*Object)
	if !ok {
		return rules
	}
	dataObj, ok := data.(*Object)
	if !ok {
		return rules
	}
	subset := NewObject()
	for _, key := range dataObj.Keys() {
		if v, has := rulesObj.Get(key); has {
			subset.Set(key, v)
		}
	}
	return subset
}
