//go:build darwin || linux

package main

import "testing"

// TestAPageAskingForARetiredProgramShowsTheNotice: someone whose page asks for
// a retired program sees the home notice. Bug that fails it: the notice shown
// only to people who registered a program, not to those who used a built-in one.
func TestAPageAskingForARetiredProgramShowsTheNotice(t *testing.T) {
	a, _, _ := htmlFileAppsTestApp(t)
	if a.shouldShowProgramsRetiredNotice() {
		t.Fatal("the notice shows before any page asked")
	}
	servedWirePolicy{a}.NoteRetiredHelper()
	if !a.shouldShowProgramsRetiredNotice() {
		t.Fatal("the notice is hidden after a page asked for a retired program")
	}
}
