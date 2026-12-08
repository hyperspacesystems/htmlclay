package versions

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// retentionCase is one shared thinning case. The file is plain data because the
// other side of the product reads the same cases from its own copy of it.
type retentionCase struct {
	Name  string   `json:"name"`
	Now   string   `json:"now"`
	Times []string `json:"times"`
	Kept  []int    `json:"kept"`
}

func loadRetentionCases(t *testing.T) []retentionCase {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "retention-cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []retentionCase
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("the shared retention cases are empty")
	}
	return cases
}

// TestRetainedMatchesSharedCases pins the schedule to the cases both sides of the
// product are written against, so a thinning rule cannot drift on one platform.
func TestRetainedMatchesSharedCases(t *testing.T) {
	for _, c := range loadRetentionCases(t) {
		t.Run(c.Name, func(t *testing.T) {
			now, err := time.Parse(time.RFC3339, c.Now)
			if err != nil {
				t.Fatal(err)
			}
			times := make([]time.Time, len(c.Times))
			for i, stamp := range c.Times {
				if times[i], err = time.Parse(time.RFC3339, stamp); err != nil {
					t.Fatal(err)
				}
			}
			want := make([]bool, len(times))
			for _, i := range c.Kept {
				if i < 0 || i >= len(times) {
					t.Fatalf("case keeps index %d, out of %d versions", i, len(times))
				}
				want[i] = true
			}
			got := Retained(times, now, time.UTC)
			for i := range want {
				if got[i] != want[i] {
					t.Fatalf("version %d (%s) kept = %v, want %v; all = %v, want %v",
						i, c.Times[i], got[i], want[i], got, want)
				}
			}
		})
	}
}

// TestRetainedCollapsesTheDSTFallBackHour covers the hour that happens twice: the
// slot is read as local wall time, so both passes of 01:00 are one slot and only
// the newer version in it survives. Picking the wall time over the instant is what
// keeps a person's "one per hour" meaning their own clock.
func TestRetainedCollapsesTheDSTFallBackHour(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	before := time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC) // 01:30 EDT
	after := time.Date(2026, 11, 1, 6, 30, 0, 0, time.UTC)  // 01:30 EST
	if before.In(loc).Hour() != 1 || after.In(loc).Hour() != 1 {
		t.Fatalf("fixture is not inside the repeated hour: %s and %s", before.In(loc), after.In(loc))
	}
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)

	keep := Retained([]time.Time{before, after}, now, loc)
	if keep[0] || !keep[1] {
		t.Fatalf("versions in the repeated hour kept = %v, want only the newer", keep)
	}

	// The same two instants read in UTC are two slots, and both survive.
	if keep := Retained([]time.Time{before, after}, now, time.UTC); !keep[0] || !keep[1] {
		t.Fatalf("versions an hour apart in UTC kept = %v, want both", keep)
	}
}

// TestRetainedNeverUnkeepsAVersionLater is the property thinning itself relies on:
// a version the schedule dropped is never wanted by a later run, so running the
// pruner again and again can only ever take more away, never leave the history
// missing a version the schedule still names.
func TestRetainedNeverUnkeepsAVersionLater(t *testing.T) {
	base := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	times := make([]time.Time, 0, 80)
	seed := uint64(1)
	for i := 0; i < 80; i++ {
		seed = seed*6364136223846793005 + 1442695040888963407
		times = append(times, base.Add(-time.Duration(seed>>33)*time.Minute))
	}
	for i := 1; i < len(times); i++ {
		for j := i; j > 0 && times[j].Before(times[j-1]); j-- {
			times[j], times[j-1] = times[j-1], times[j]
		}
	}

	previous := Retained(times, base, time.UTC)
	for _, later := range []time.Duration{time.Hour, 25 * time.Hour, 3 * 24 * time.Hour, 20 * 24 * time.Hour, 200 * 24 * time.Hour} {
		now := base.Add(later)
		keep := Retained(times, now, time.UTC)
		for i := range keep {
			if keep[i] && !previous[i] {
				t.Fatalf("at %v the schedule dropped version %d (%s) but at %v, %v later, it keeps it",
					base, i, times[i].Format(time.RFC3339), now, later)
			}
		}
		previous = keep
	}
}

// TestRetainedDropsNothingInside48Hours states the coarsest rule on its own, so a
// malformed slot function in any tier cannot hide behind the MinKeep floor.
func TestRetainedDropsNothingInside48Hours(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	times := make([]time.Time, 0, 24)
	for i := 0; i < 24; i++ {
		times = append(times, now.Add(-time.Duration(i)*time.Hour))
	}
	for i, kept := range Retained(times, now, time.UTC) {
		if !kept {
			t.Fatalf("%s, %v old, was thinned", fmt.Sprint(times[i]), now.Sub(times[i]))
		}
	}
}
