package appworker

import (
	"sync"
	"unicode/utf8"
)

// capture keeps the first MaxOutput bytes of one stream for the Done line and,
// when streaming, sends what arrives at once, never splitting a UTF-8
// character between two lines. A slow reader slows the command: send blocks.
type capture struct {
	w      *worker
	id     string
	name   string
	stream bool
	mu     sync.Mutex
	kept   []byte
	carry  []byte
}

func (c *capture) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if room := MaxOutput - len(c.kept); room > 0 {
		c.kept = append(c.kept, p[:min(room, len(p))]...)
	}
	if c.stream {
		data := append(c.carry, p...)
		cut := wholeRunes(data)
		c.carry = append([]byte(nil), data[cut:]...)
		if cut > 0 {
			c.w.send(Result{ID: c.id, Stream: c.name, Chunk: data[:cut]})
		}
	}
	return len(p), nil
}

// finish sends what is left of a split character and returns the kept bytes.
func (c *capture) finish() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stream && len(c.carry) > 0 {
		c.w.send(Result{ID: c.id, Stream: c.name, Chunk: c.carry})
		c.carry = nil
	}
	return c.kept
}

// wholeRunes is the length of data without a character cut off at its end.
func wholeRunes(data []byte) int {
	for i := len(data) - 1; i >= 0 && i >= len(data)-utf8.UTFMax; i-- {
		if utf8.RuneStart(data[i]) {
			if utf8.FullRune(data[i:]) {
				return len(data)
			}
			return i
		}
	}
	return len(data)
}
