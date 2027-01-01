package codeset

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// codeListJSON is ClayJS's tests/fixtures/codeset/code-list.json, copied here
// by scripts/vendor-code-list.mjs. It names what version 2 counts as code.
//
//go:embed codelist.json
var codeListJSON []byte

// codeListPins is the SHA-256 of the code list each version was defined by. A
// version's list never changes: a changed list is a new version.
var codeListPins = map[string]string{
	Version2: "53aaf1cfdf31d1dc4a7241d197c68ba3adb55933d31b1334c9aa082ad8da7e20",
	Version3: "75f50fe5443218d2ca47e7ce7f8acf23c48f623d729f9481f5cfa91adef9833a",
}

// Version3 names the third code list: version 2's, plus SapJS's use, bind:,
// with:, from: and mount:, whose values run code or steer it. The hash keeps
// version 2's tag (v2.go), so a document that uses none of them hashes exactly
// as it did under version 2 and every app trusted then stays trusted with no
// question; a document that uses one hashes differently, and Hyperclay Desktop asks
// again.
const Version3 = "clay-codeset-v3"

type codeList struct {
	Version             string   `json:"version"`
	AttrPrefixes        []string `json:"attrPrefixes"`
	AttrExact           []string `json:"attrExact"`
	SapRoot             string   `json:"sapRoot"`
	SapAttrs            []string `json:"sapAttrs"`
	ActiveTags          []string `json:"activeTags"`
	DataScriptTypes     []string `json:"dataScriptTypes"`
	ToolArtifactKeys    []string `json:"toolArtifactKeys"`
	ExcusedScriptSource string   `json:"excusedScriptSource"`
	excused             *regexp.Regexp
}

var list = mustCodeList(codeListJSON)

func mustCodeList(data []byte) *codeList {
	var l codeList
	if err := json.Unmarshal(data, &l); err != nil {
		panic(fmt.Sprintf("codeset: codelist.json: %v", err))
	}
	if l.Version != Version3 {
		panic(fmt.Sprintf("codeset: codelist.json defines %q, want %q", l.Version, Version3))
	}
	l.excused = regexp.MustCompile(l.ExcusedScriptSource)
	return &l
}

// CodeAttr reports whether the code list counts an attribute's value as code,
// inside a [sap] root when inSap is set.
func CodeAttr(name string, inSap bool) bool { return list.codeAttr(name, inSap) }

// SapRoot is the attribute that marks a [sap] root.
func SapRoot() string { return list.SapRoot }

// codeAttr reports whether an attribute's value runs as code. The SapJS names
// count only inside a [sap] root, where SapJS compiles them; elsewhere they are
// ordinary attributes such as a table cell's scope.
func (l *codeList) codeAttr(name string, inSap bool) bool {
	for _, p := range l.AttrPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return slices.Contains(l.AttrExact, name) || (inSap && slices.Contains(l.SapAttrs, name))
}
