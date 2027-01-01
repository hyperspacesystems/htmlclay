package served

import (
	"encoding/json"
	"os"
	"testing"
)

// TestPatternsReadEveryPageName holds the patterns of a save to the names internal/pagename knows. Bug
// that fails it: NOTES.HTML opens for editing, and then every save of it is refused as a bad path.
func TestPatternsReadEveryPageName(t *testing.T) {
	data, err := os.ReadFile("../pagename/testdata/names.json")
	if err != nil {
		t.Fatal(err)
	}
	var names struct {
		Pages    map[string]string `json:"pages"`
		NotPages []string          `json:"notPages"`
	}
	if err := json.Unmarshal(data, &names); err != nil {
		t.Fatal(err)
	}
	if len(names.Pages) == 0 || len(names.NotPages) == 0 {
		t.Fatal("no example names")
	}
	for name := range names.Pages {
		if !documentTargetPattern.MatchString(name) {
			t.Errorf("a save of %q is refused", name)
		}
		if match := htmlResourcePattern.FindStringSubmatch(name + "/client/route"); match == nil || match[1] != name {
			t.Errorf("the page behind %q reads as %q", name+"/client/route", match)
		}
		if !apiDocumentPattern.MatchString("/api/" + name) {
			t.Errorf("the data API does not find %q", name)
		}
	}
	for _, name := range names.NotPages {
		if documentTargetPattern.MatchString(name) {
			t.Errorf("a save of %q is taken for a page", name)
		}
	}
}
