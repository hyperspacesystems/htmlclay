package platform

import "testing"

// Guards: item lines reach each dialog in the shape it can draw. Fails when
// macOS or Linux shows the raw marks, or Windows gets an icon name instead of
// its glyph, or an ordinary line is rewritten.
func TestItemLinesBecomeBulletsOrGlyphs(t *testing.T) {
	message := "Why.\n\nLead:\n" + Item(IconFolder, "Read & change ~/a: b") + "\n" + Item(IconGlobe, "Send") + "\n\nHolds."
	if got, want := plainItems(message), "Why.\n\nLead:\n• Read & change ~/a: b\n• Send\n\nHolds."; got != want {
		t.Errorf("plainItems = %q, want %q", got, want)
	}
	if got, want := glyphItems(message), "Why.\n\nLead:\n\x1e\x1fRead & change ~/a: b\n\x1e\x1fSend\n\nHolds."; got != want {
		t.Errorf("glyphItems = %q, want %q", got, want)
	}
}
