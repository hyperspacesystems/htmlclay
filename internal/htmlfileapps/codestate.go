package htmlfileapps

import "slices"

// MaxRan is how many programs an app's Ran list keeps; the oldest drops off.
const MaxRan = 100

// NeedsAnswer reports whether the app's file carries new code waiting for the
// person's answer before full access or a kept folder runs.
func NeedsAnswer(rec Record) bool {
	return rec.Code.Pending != ""
}

// Checked reports whether new code waits for an answer: always for an app
// from elsewhere, and for any app while its folder's shared switch is on.
func Checked(owner Owner, shared bool) bool {
	return owner != OwnerYours || shared
}

// ownSave records code the app's own page wrote. Your app outside a shared
// folder accepts it, so Locate File still knows an edited plain .html file at
// a new place. Checked code that is not accepted waits; accepted code moves to
// newest when nothing waits, and an unanswered Pending stays until the person
// answers, so unaccepted code cannot clear its own question by saving back an
// older version.
func (c *CodeState) ownSave(code string, owner Owner, shared bool) {
	if code == "" {
		return
	}
	switch {
	case !Checked(owner, shared):
		c.Accept(code)
		c.Pending = ""
	case slices.Contains(c.Accepted, code):
		if c.Pending == "" {
			c.Accept(code)
		}
	default:
		c.Pending = code
	}
}

// outsideEdit records code the person's editor, AI tool or program wrote, with
// the file's download mark now, and reports whether the record changed. A
// write that leaves the code and the mark as they were (a program writing
// data) changes nothing; new code marks the app edited, for the Stop notice.
// A new download mark on an app from elsewhere waits for the person, and the
// record keeps its old mark until they accept. Your app outside a shared
// folder, and code already accepted, take the code and clear Pending. Other
// new code waits when wait is set (the shared switch is on, or no person chose
// the write) or an answer is already pending, and is accepted when not. Code
// accepted here, new or already on the list, takes reach when it is not nil,
// unless that reach adds an address: then the code waits too, so the
// code-change question shows the new addresses and the limit never widens
// unseen (an app could otherwise save an address into its own content and
// have it join the limit at the next outside edit).
func (r *Record) outsideEdit(code, mark string, reach []string, wait bool) bool {
	c := &r.Code
	current := c.Pending
	if current == "" {
		current = lastOf(c.Accepted)
	}
	newMark := mark != "" && mark != r.Mark
	if code == "" || (code == current && !newMark) {
		return false
	}
	if code != current {
		c.Edited = true
	}
	switch {
	case newMark && r.Owner != OwnerYours:
		c.Pending = code
		return true
	case widens(reach, c.Reach):
		c.Pending = code
		return true
	case !Checked(r.Owner, wait) || slices.Contains(c.Accepted, code):
		c.Accept(code)
		c.Pending = ""
	case wait || c.Pending != "":
		c.Pending = code
		return true
	default:
		c.Accept(code)
	}
	if reach != nil {
		c.Reach = slices.Clone(reach)
	}
	if newMark {
		r.Mark = mark
	}
	return true
}

// widens reports whether reach names an address the app's limit does not
// hold yet.
func widens(reach, current []string) bool {
	for _, o := range reach {
		if !slices.Contains(current, o) {
			return true
		}
	}
	return false
}

// change runs f on the record with id under the store's lock and writes the
// file only when f reports a change, so a write that changes no code costs no
// store write.
func (s *Store) change(id string, f func(*Record) bool) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.apps, func(x Record) bool { return x.ID == id })
	if i < 0 {
		return Record{}, ErrNoApp
	}
	next := slices.Clone(s.apps)
	r := next[i]
	r.Code.Accepted = slices.Clone(r.Code.Accepted)
	r.Code.Ran = slices.Clone(r.Code.Ran)
	if !f(&r) {
		return s.apps[i], nil
	}
	r.ID = id
	next[i] = r
	if err := s.writeLocked(next); err != nil {
		return Record{}, err
	}
	s.apps = next
	return r, nil
}

// OwnSave records code, a version 2 hash, that the app's own page wrote into
// its file. asks reports whether the code now waits for the person's answer.
func (s *Store) OwnSave(id, code string, shared bool) (asks bool, err error) {
	rec, err := s.change(id, func(r *Record) bool {
		before := r.Code.Pending + "\x00" + lastOf(r.Code.Accepted)
		r.Code.ownSave(code, r.Owner, shared)
		return r.Code.Pending+"\x00"+lastOf(r.Code.Accepted) != before
	})
	return NeedsAnswer(rec), err
}

// OutsideEdit records code the person's editor, AI tool or program wrote into
// the app's file. mark, when set, is the file's download mark now. reach, when
// not nil, is the network reach found in code that is accepted.
func (s *Store) OutsideEdit(id, code, mark string, reach []string, shared bool) error {
	_, err := s.change(id, func(r *Record) bool {
		return r.outsideEdit(code, mark, reach, shared)
	})
	return err
}

// AppWrite records code an app's full-access file call wrote into an installed
// app's file. No person chose it, so on an app from elsewhere new code waits
// for an answer even when nothing is pending; your app takes it as an outside
// edit, which waits too when its folder's shared switch is on.
func (s *Store) AppWrite(id, code, mark string, shared bool) error {
	_, err := s.change(id, func(r *Record) bool {
		return r.outsideEdit(code, mark, nil, r.Owner != OwnerYours || shared)
	})
	return err
}

// AcceptCode records the person's yes to the code-change question for hash:
// it joins the accepted list and stops waiting. A different pending hash, from
// a save made while the question was open, keeps waiting. mark and reach, when
// set, move with the accepted code.
func (s *Store) AcceptCode(id, hash, mark string, reach []string) error {
	_, err := s.change(id, func(r *Record) bool {
		r.Code.Accept(hash)
		if r.Code.Pending == hash {
			r.Code.Pending = ""
		}
		if mark != "" {
			r.Mark = mark
		}
		if reach != nil {
			r.Code.Reach = slices.Clone(reach)
		}
		return true
	})
	return err
}

// NoteRun records that the app started program under full access. notice
// reports the Stop notice's case: your app, an outside edit since install, and
// a program it never ran before. A program already in Ran changes nothing.
func (s *Store) NoteRun(id, program string) (notice bool, err error) {
	_, err = s.change(id, func(r *Record) bool {
		if slices.Contains(r.Code.Ran, program) {
			return false
		}
		notice = r.Owner == OwnerYours && r.Code.Edited
		r.Code.Ran = append(r.Code.Ran, program)
		if len(r.Code.Ran) > MaxRan {
			r.Code.Ran = r.Code.Ran[len(r.Code.Ran)-MaxRan:]
		}
		return true
	})
	return notice, err
}

func lastOf(list []string) string {
	if len(list) == 0 {
		return ""
	}
	return list[len(list)-1]
}
