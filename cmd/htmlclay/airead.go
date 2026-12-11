package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"path/filepath"
	"sync"
	"time"

	"github.com/panphora/htmlclay/internal/aiedit"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

// aiReadTimeout is how long one AI read of an HTML file may take. The install
// question never waits for it: the read only adds advice while it is open.
const aiReadTimeout = 3 * time.Minute

// aiReadWith is aiedit.Read; tests replace it.
var aiReadWith = aiedit.Read

// aiReadCacheSize is how many reads the app remembers: the newest, shared by
// every question that asks for the same code.
const aiReadCacheSize = 32

// aiReadEntry is one read of one file's code. done closes once result is set,
// so a question that asks for code already being read waits for it instead of
// starting another.
type aiReadEntry struct {
	done   chan struct{}
	result htmlfileapps.AIRead
}

// aiReadCache holds the app's reads by the digest of the text they send, so
// two files with the same code are read once.
type aiReadCache struct {
	mu      sync.Mutex
	entries map[[32]byte]*aiReadEntry
	order   [][32]byte
}

// begin returns the entry for key and whether the caller must run the read:
// false means somebody else is already running it.
func (c *aiReadCache) begin(key [32]byte) (*aiReadEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry, ok := c.entries[key]; ok {
		return entry, false
	}
	if c.entries == nil {
		c.entries = map[[32]byte]*aiReadEntry{}
	}
	entry := &aiReadEntry{done: make(chan struct{})}
	c.entries[key] = entry
	c.order = append(c.order, key)
	for len(c.order) > aiReadCacheSize {
		delete(c.entries, c.order[0])
		c.order = c.order[1:]
	}
	return entry, true
}

// finish stores result, releases the questions waiting on it, and forgets a
// read that did not finish, so the next ask tries again. A read that finished,
// found no tool or was too large stays.
func (c *aiReadCache) finish(key [32]byte, entry *aiReadEntry, result htmlfileapps.AIRead) {
	c.mu.Lock()
	entry.result = result
	close(entry.done)
	if result.State == htmlfileapps.AIReadFailed && result.Reason == htmlfileapps.AIReadDidNotFinish && c.entries[key] == entry {
		delete(c.entries, key)
	}
	c.mu.Unlock()
}

// aiReadApplies reports whether the install question about facts gets an AI
// read: the person turned the read on, and the file is a windowed app from
// elsewhere. A headless service from elsewhere is left out: it installs only
// after the person types that the file is theirs, with its whole code shown.
func (a *app) aiReadApplies(facts *installFacts) bool {
	return a.rt.cfg.AIReadAppsEnabled() && facts.owner == htmlfileapps.OwnerElsewhere && !facts.service
}

// aiReadAdvice is the AI read the install question about absPath runs while
// it is open, over data, the bytes the question describes. Only a read with
// problems raises the question's revision, so an Install click that raced the
// advice is refused once and the person sees it; a clean, failed or too-large
// read only changes the line. One read per file content is shared: a question
// about code another question is already reading waits for that read. Nothing
// here writes a record, a grant or a Decide input.
func (a *app) aiReadAdvice(absPath string, data []byte) confirm.Advice {
	return func(question context.Context, show func(htmlfileapps.AIRead, bool)) {
		ctx, cancel := context.WithTimeout(question, aiReadTimeout)
		defer cancel()
		options := a.aiReadOptions()
		key := sha256.Sum256([]byte(a.aiReadEngine(options) + "\n" + aiedit.SentText(data)))
		entry, first := a.aiReads.begin(key)
		if !first {
			select {
			case <-entry.done:
			case <-ctx.Done():
				return
			}
			if question.Err() != nil {
				return
			}
			read := entry.result
			show(read, len(read.Findings) > 0)
			return
		}
		result, err := aiReadWith(ctx, data, options)
		read := aiReadOf(result, err)
		if read.Engine == "" {
			read.Engine = a.aiReadEngine(options)
		}
		a.aiReads.finish(key, entry, read)
		if question.Err() != nil {
			return
		}
		if err != nil {
			a.rt.logger.Printf("HTML file apps: the AI read of %s did not finish: %v", filepath.Base(absPath), err)
		}
		show(read, len(read.Findings) > 0)
	}
}

// aiReadRunningRead is the read the install question shows while it runs. It
// names the AI tool that will read the file, so the running line can say which
// one it is; the engine is "" when none is installed.
func (a *app) aiReadRunningRead() *htmlfileapps.AIRead {
	return &htmlfileapps.AIRead{State: htmlfileapps.AIReadRunning, Engine: a.aiReadEngine(a.aiReadOptions())}
}

// aiReadOptions are the engines and models the person picked in the AI tab.
func (a *app) aiReadOptions() aiedit.ReadOptions {
	def, engines := a.rt.cfg.AIEditEngines()
	return aiedit.ReadOptions{Default: def, Engines: engines, Models: a.rt.cfg.AIEditModels()}
}

// aiReadEngine names the AI tool a read runs with, or "" when none is installed.
func (a *app) aiReadEngine(o aiedit.ReadOptions) string {
	label, err := aiedit.ReadEngine(o)
	if err != nil {
		return ""
	}
	return label
}

// aiReadOf is what the install question shows for one read's outcome.
func aiReadOf(result aiedit.ReadResult, err error) htmlfileapps.AIRead {
	if err != nil {
		reason := htmlfileapps.AIReadDidNotFinish
		var failure *aiedit.Error
		if errors.As(err, &failure) {
			switch failure.Code {
			case "too_large":
				reason = htmlfileapps.AIReadTooLarge
			case "engine_unavailable":
				reason = htmlfileapps.AIReadNoTool
			}
		}
		return htmlfileapps.AIRead{State: htmlfileapps.AIReadFailed, Reason: reason}
	}
	read := htmlfileapps.AIRead{State: htmlfileapps.AIReadDone, Engine: result.Engine}
	for _, f := range result.Findings {
		read.Findings = append(read.Findings, htmlfileapps.AIFinding{Kind: f.Kind, Host: f.Host, Line: f.Line})
	}
	return read
}
