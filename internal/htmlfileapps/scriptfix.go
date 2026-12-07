package htmlfileapps

// ScriptFix is one unpinned script in the refusal panel and what fixing would
// do to it: "pin", "copy", or "cannot" with a reason the panel words.
type ScriptFix struct {
	Src       string `json:"src"`
	Action    string `json:"action"`
	Why       string `json:"why,omitempty"` // http | root-relative | deferred | unreadable | too-large | markup | too-many | not-yours
	NoVersion bool   `json:"noVersion,omitempty"`
}
