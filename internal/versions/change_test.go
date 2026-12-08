package versions

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

type changeCase struct {
	Name   string         `json:"name"`
	Before *string        `json:"before"`
	After  string         `json:"after"`
	Change map[string]any `json:"change"`
}

func decodeChange(t *testing.T, c Change) map[string]any {
	t.Helper()
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func checkChange(t *testing.T, before *string, after string, want map[string]any) {
	t.Helper()
	hasBefore := before != nil
	var b []byte
	if hasBefore {
		b = []byte(*before)
	}
	change, ok := Describe(b, hasBefore, []byte(after))
	if !ok {
		t.Fatalf("change = not described, want %v", want)
	}
	got := decodeChange(t, change)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("change = %v, want %v", got, want)
	}
}

func TestDescribeSharedCases(t *testing.T) {
	data, err := os.ReadFile("testdata/change-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []changeCase
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		c := c
		t.Run(c.Name, func(t *testing.T) {
			checkChange(t, c.Before, c.After, c.Change)
		})
	}
}

func TestDescribeUnicodeWhitespace(t *testing.T) {
	before := "one\u00a0two"
	after := "one two"
	checkChange(t, &before, after, map[string]any{"same": true})
}

func TestDescribeCutsLongNonASCIISHeading(t *testing.T) {
	heading := strings.Repeat("é", 70)
	before := "<h1>" + heading + "</h1><p>a</p>"
	after := "<h1>" + heading + "</h1><p>b</p>"
	checkChange(t, &before, after, map[string]any{
		"text":  true,
		"where": strings.Repeat("é", 60),
	})
}

func TestDescribeUppercaseTags(t *testing.T) {
	before := "<TR><TD>a</TD></TR><INPUT TYPE=CHECKBOX CHECKED>"
	after := "<TR><TD>a</TD></TR><INPUT TYPE=CHECKBOX>"
	checkChange(t, &before, after, map[string]any{"unchecked": float64(1)})
}

// TestDescribeStaysLinear guards the forward-only scan: hostile or malformed
// markup costs time in proportion to its length, never more.
func TestDescribeStaysLinear(t *testing.T) {
	const size = 900 * 1024
	for _, unit := range []string{"<a ", "<", "<!--"} {
		unit := unit
		t.Run(unit, func(t *testing.T) {
			before := []byte(strings.Repeat(unit, size/len(unit)))
			after := []byte(string(before) + "x")
			start := time.Now()
			if _, ok := Describe(before, true, after); !ok {
				t.Fatal("a 900 KiB pair was not described")
			}
			if d := time.Since(start); d >= 2*time.Second {
				t.Fatalf("describing 900 KiB of %q took %s", unit, d)
			}
		})
	}
}

// TestDescribeOverLimitIsNotDescribed guards the size cap on either side.
func TestDescribeOverLimitIsNotDescribed(t *testing.T) {
	huge := []byte(strings.Repeat("<p>x</p>", (1<<20)/8+1))
	if _, ok := Describe(huge, true, []byte("<p>y</p>")); ok {
		t.Fatal("a pair with an oversized before was described")
	}
	if _, ok := Describe(nil, false, huge); ok {
		t.Fatal("a pair with an oversized after was described")
	}
}
