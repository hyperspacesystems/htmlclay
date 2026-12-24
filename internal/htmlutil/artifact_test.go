package htmlutil

import "testing"

func TestCallsClaude(t *testing.T) {
	for page, want := range map[string]bool{
		`<script>const db = await window.claude.use("db")</script>`:            true,
		`<script>window?.claude?.complete("hi")</script>`:                      true,
		`<script>claude.use("db")</script>`:                                    true,
		`<script>const { claude, name } = window;claude["use"]("db")</script>`: true,
		`<script>await window.storage.get("votes")</script>`:                   true,
		`<meta name="claude:artifact" content="1">`:                            true,
		// Catches: an ordinary page that starts the service, and waits for it, because of a word in its text.
		`<p>My storage list</p>`:                                false,
		`<p>Written with claude, for cold storage.</p>`:         false,
		`<script>localStorage.setItem("storage", "1")</script>`: false,
		`<p>Lunch</p>`: false,
	} {
		if got := CallsClaude([]byte(page)); got != want {
			t.Errorf("CallsClaude(%s) = %v", page, got)
		}
	}
}
