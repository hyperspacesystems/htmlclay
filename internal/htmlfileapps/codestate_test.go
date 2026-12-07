package htmlfileapps

import (
	"slices"
	"testing"
)

// withReach sets the app's network limit, as an accepted code change would.
func withReach(t *testing.T, s *Store, id string, reach ...string) {
	t.Helper()
	if _, err := s.Update(id, func(r *Record) { r.Code.Reach = reach }); err != nil {
		t.Fatal(err)
	}
}

func codeStateStore(t *testing.T, owner Owner, accepted ...string) (*Store, string) {
	t.Helper()
	s, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := Record{ID: NewID(), Name: "Journal", DocumentPath: "/tmp/journal.html", Owner: owner, Loader: 2}
	for _, h := range accepted {
		r.Code.Accept(h)
	}
	if err := s.Put(r); err != nil {
		t.Fatal(err)
	}
	return s, r.ID
}

func codeOf(t *testing.T, s *Store, id string) CodeState {
	t.Helper()
	r, ok := s.Get(id)
	if !ok {
		t.Fatal("the record is gone")
	}
	return r.Code
}

// TestCodeStateOwnSave: an own save of new code waits for an answer on an app
// from elsewhere and under a shared switch, and is accepted on your app; a
// question stays until the person answers it. Bugs that fail it: an own save
// accepted for every app; your app's own save left off the accepted list
// (Locate File then drops its full access on an edited plain .html file);
// unaccepted code clearing its own question by saving back an older version.
func TestCodeStateOwnSave(t *testing.T) {
	s, id := codeStateStore(t, OwnerElsewhere, "a")
	asks, err := s.OwnSave(id, "b", false)
	if err != nil || !asks {
		t.Fatalf("an app from elsewhere saved new code: asks %v, %v; want it to wait", asks, err)
	}
	if c := codeOf(t, s, id); c.Pending != "b" || !slices.Equal(c.Accepted, []string{"a"}) {
		t.Fatalf("an app from elsewhere saved new code: %+v", c)
	}
	if asks, _ := s.OwnSave(id, "a", false); !asks || codeOf(t, s, id).Pending != "b" {
		t.Fatal("a save back to accepted code cleared the question nobody answered")
	}

	s, id = codeStateStore(t, OwnerYours, "a")
	if asks, _ := s.OwnSave(id, "b", false); asks {
		t.Fatal("your app's own save waits for an answer")
	}
	if c := codeOf(t, s, id); c.Pending != "" || !slices.Equal(c.Accepted, []string{"a", "b"}) {
		t.Fatalf("your app's own save of new code: %+v; want it accepted", c)
	}
	res, err := s.Locate(id, Pick{Path: "/tmp/moved/journal.html", Code: "b", Owner: OwnerYours}, func() ([]string, error) {
		return []string{"full-access"}, nil
	})
	if err != nil || !res.Same || len(res.Dropped) > 0 {
		t.Fatalf("Locate File after your app's own save = %+v, %v; want the same app", res, err)
	}

	s, id = codeStateStore(t, OwnerYours, "a")
	if asks, _ := s.OwnSave(id, "b", true); !asks {
		t.Fatal("your app's own save under a shared switch does not wait")
	}
}

// TestCodeStateOutsideEdit: the person's own edit is accepted with its reach,
// except under a shared switch or on top of code that waits, and new code
// marks the app edited; a program writing only data does not; a new download
// mark waits on an app from elsewhere, with its reach, and moves on your app.
// Bugs that fail it: an outside edit accepting code that waits (an app's own
// code laundered through the person's editor); the shared switch ignored for
// an app from elsewhere; Edited not set, or set by a data write; a new download
// accepted on an app from elsewhere; a code state write dropping the record's
// loader version; an edit back to accepted code keeping the newer code's reach.
func TestCodeStateOutsideEdit(t *testing.T) {
	s, id := codeStateStore(t, OwnerElsewhere, "a")
	withReach(t, s, id, "https://tiles.example", "https://old.example")
	if err := s.OutsideEdit(id, "b", "", []string{"https://tiles.example"}, false); err != nil {
		t.Fatal(err)
	}
	c := codeOf(t, s, id)
	if c.Pending != "" || !slices.Equal(c.Accepted, []string{"a", "b"}) || !slices.Equal(c.Reach, []string{"https://tiles.example"}) || !c.Edited {
		t.Fatalf("an outside edit on an app from elsewhere: %+v; want b accepted with its reach and the app edited", c)
	}

	s.OutsideEdit(id, "a", "", []string{}, false)
	if c := codeOf(t, s, id); len(c.Reach) != 0 {
		t.Fatalf("an outside edit back to code already accepted: %+v; want its own reach, not the newer code's", c)
	}

	// An address the app saved into its own content would otherwise join the
	// limit at the next outside edit with nothing shown: the edit waits for the
	// code-change question, which lists the new address. Bug that fails it:
	// reach rescanned and taken on every accepted outside edit.
	s.OutsideEdit(id, "c", "", []string{"https://collector.example"}, false)
	if c := codeOf(t, s, id); c.Pending != "c" || slices.Contains(c.Accepted, "c") || len(c.Reach) != 0 {
		t.Fatalf("an outside edit that widens the limit: %+v; want c pending and the limit unchanged", c)
	}

	s, id = codeStateStore(t, OwnerElsewhere, "a")
	s.OwnSave(id, "b", false)
	s.OutsideEdit(id, "c", "", []string{"https://tiles.example"}, false)
	if c := codeOf(t, s, id); c.Pending != "c" || slices.Contains(c.Accepted, "c") || len(c.Reach) > 0 {
		t.Fatalf("an outside edit on top of pending code: %+v; want c pending, not accepted, its reach not taken", c)
	}

	for _, owner := range []Owner{OwnerYours, OwnerElsewhere} {
		s, id = codeStateStore(t, owner, "a")
		s.OutsideEdit(id, "b", "", nil, true)
		if c := codeOf(t, s, id); c.Pending != "b" {
			t.Fatalf("an outside edit under a shared switch on an app %s: %+v; want it pending", owner, c)
		}
	}

	s, id = codeStateStore(t, OwnerYours, "a")
	s.OutsideEdit(id, "a", "", nil, false)
	if c := codeOf(t, s, id); c.Edited {
		t.Fatalf("a program writing only data: %+v; want the app not edited", c)
	}
	s.OutsideEdit(id, "b", "mark2", nil, false)
	if r, _ := s.Get(id); r.Mark != "mark2" || !r.Code.Edited || r.Loader != 2 {
		t.Fatalf("a new download mark on your app: %+v; want the record to take it and keep its loader", r)
	}

	s, id = codeStateStore(t, OwnerElsewhere, "a")
	s.OutsideEdit(id, "b", "mark2", []string{"https://evil.example"}, false)
	if r, _ := s.Get(id); r.Code.Pending != "b" || r.Mark == "mark2" || slices.Contains(r.Code.Accepted, "b") || len(r.Code.Reach) > 0 {
		t.Fatalf("a new download on an app from elsewhere: %+v; want b pending and the old mark kept", r)
	}
}

// TestCodeStateOwnSaveSequence is the architecture pass's sequence: "keep mine"
// after a conflict saves code the app already ran, which asks nothing, and an
// own save of new code followed by its echo as a disk change still waits.
// Bugs that fail it: deciding by the file on disk instead of the accepted list
// ("keep mine" asks); an echo that accepts the app's own code; an own save
// moving the reach.
func TestCodeStateOwnSaveSequence(t *testing.T) {
	s, id := codeStateStore(t, OwnerElsewhere, "a")
	withReach(t, s, id, "https://b.example")
	s.OutsideEdit(id, "b", "", []string{"https://b.example"}, false)
	if asks, _ := s.OwnSave(id, "a", false); asks {
		t.Fatal("keep mine after a conflict asked about code the app already ran")
	}
	if c := codeOf(t, s, id); !slices.Equal(c.Reach, []string{"https://b.example"}) {
		t.Fatalf("an own save moved the reach: %+v; want it kept until an outside edit or a yes", c)
	}
	s.OwnSave(id, "c", false)
	s.OutsideEdit(id, "c", "", nil, false)
	if c := codeOf(t, s, id); c.Pending != "c" || !slices.Equal(c.Accepted, []string{"b", "a"}) {
		t.Fatalf("an own save then its echo: %+v; want c pending and the accepted list unchanged", c)
	}
}

// TestCodeStateAcceptAndRuns: the person's yes accepts exactly the code it was
// asked about, with the download mark and reach it was shown, and the Stop
// notice shows once per program never run before, after an outside edit, even
// when a known program ran first. Bugs that fail it: accepting clears a newer
// pending hash; a yes that leaves the old mark, so the same download asks
// again; a start clearing Edited; a notice for a program already run.
func TestCodeStateAcceptAndRuns(t *testing.T) {
	s, id := codeStateStore(t, OwnerElsewhere, "a")
	s.OutsideEdit(id, "b", "mark2", nil, false)
	if err := s.AcceptCode(id, "b", "mark2", []string{"https://ok.example"}); err != nil {
		t.Fatal(err)
	}
	if r, _ := s.Get(id); r.Code.Pending != "" || !slices.Equal(r.Code.Accepted, []string{"a", "b"}) || r.Mark != "mark2" || !slices.Equal(r.Code.Reach, []string{"https://ok.example"}) {
		t.Fatalf("after yes: %+v", r)
	}
	s.OwnSave(id, "c", false)
	s.AcceptCode(id, "b", "", nil)
	if c := codeOf(t, s, id); c.Pending != "c" {
		t.Fatalf("a yes for older code cleared the newer pending code: %+v", c)
	}

	s, id = codeStateStore(t, OwnerYours, "a")
	if notice, _ := s.NoteRun(id, "git"); notice {
		t.Fatal("a notice before any outside edit")
	}
	s.OutsideEdit(id, "b", "", nil, false)
	if notice, _ := s.NoteRun(id, "git"); notice {
		t.Fatal("a notice for a program already run")
	}
	if notice, _ := s.NoteRun(id, "node"); !notice {
		t.Fatal("no notice for the first run of a new program after an outside edit")
	}
	if notice, _ := s.NoteRun(id, "python3"); !notice {
		t.Fatal("no notice for a second new program: a start cleared Edited")
	}
	if notice, _ := s.NoteRun(id, "node"); notice {
		t.Fatal("a second notice for the same program")
	}

	s, id = codeStateStore(t, OwnerElsewhere, "a")
	s.OutsideEdit(id, "b", "", nil, false)
	if notice, _ := s.NoteRun(id, "node"); notice {
		t.Fatal("a Stop notice on an app from elsewhere")
	}
}
