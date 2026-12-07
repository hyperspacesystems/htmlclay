package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/panphora/htmlclay/internal/aiedit"
	"github.com/panphora/htmlclay/internal/codeset"
	"github.com/panphora/htmlclay/internal/docapps"
)

// Ask AI limits (01-design.md, "Ask AI reading files" and "Powers").
const (
	askMaxIn      = 256 << 10 // prompt plus system
	askMaxOut     = 256 << 10
	askPerHour    = 60
	askAcrossApps = 2
)

// askSlots holds the Ask AI limits: one ask per app, two across apps, and 60
// an hour per app.
type askSlots struct {
	mu      sync.Mutex
	running map[string]bool        // app id → an ask in flight
	recent  map[string][]time.Time // app id → when its asks of the last hour started
}

// take reserves a slot for appID, or says which limit refused it.
func (q *askSlots) take(appID string, now time.Time) (release func(), code string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.running == nil {
		q.running, q.recent = map[string]bool{}, map[string][]time.Time{}
	}
	if q.running[appID] || len(q.running) >= askAcrossApps {
		return nil, "busy"
	}
	kept := q.recent[appID][:0]
	for _, t := range q.recent[appID] {
		if now.Sub(t) < time.Hour {
			kept = append(kept, t)
		}
	}
	q.recent[appID] = kept
	if len(kept) >= askPerHour {
		return nil, "rate_limited"
	}
	q.running[appID] = true
	q.recent[appID] = append(kept, now)
	return func() {
		q.mu.Lock()
		delete(q.running, appID)
		q.mu.Unlock()
	}, ""
}

type askArgs struct {
	Prompt string          `json:"prompt"`
	System string          `json:"system"`
	JSON   bool            `json:"json"`
	Read   json.RawMessage `json:"read"`
}

type askReply struct {
	Text   string `json:"text"`
	Value  any    `json:"value,omitempty"`
	Engine string `json:"engine"`
	Model  string `json:"model,omitempty"`
}

// askAIWith is aiedit.Ask; tests replace it.
var askAIWith = aiedit.Ask

func (s *appSession) aiCall(ctx context.Context, c *appCall, f docapps.Frame) {
	switch f.Method {
	case "use":
		s.use(c, "ai")
	case "available":
		if rec, ok := s.record(); ok && slices.ContainsFunc(s.a.docApps.grants.Rows(rec.ID), func(g docapps.Grant) bool {
			return g.Power == "ai" && g.Answer == docapps.AnswerNever
		}) {
			s.ok(c.id, map[string]any{"ready": false, "engine": ""})
			return
		}
		def, engines := s.a.rt.cfg.AIEditEngines()
		name, ready, _ := aiedit.AskReady(def, engines, s.holdsFullAccess())
		s.ok(c.id, map[string]any{"ready": ready, "engine": name})
	case "ask":
		s.askAI(ctx, c, f)
	default:
		s.fail(c.id, "invalid")
	}
}

func (s *appSession) askAI(ctx context.Context, c *appCall, f docapps.Frame) {
	var args askArgs
	if json.Unmarshal(f.Args, &args) != nil || strings.TrimSpace(args.Prompt) == "" {
		s.fail(c.id, "invalid")
		return
	}
	if len(args.Read) > 0 && string(args.Read) != "null" {
		s.fail(c.id, "unavailable") // reading files arrives in milestone 5
		return
	}
	if len(args.Prompt)+len(args.System) > askMaxIn {
		s.fail(c.id, "too_large")
		return
	}
	out := s.check(ctx, "ai", "")
	if out.step != docapps.StepGo {
		s.refuse(ctx, c, out)
		return
	}
	def, engines := s.a.rt.cfg.AIEditEngines()
	generic := s.holdsFullAccess()
	name, ready, usesGeneric := aiedit.AskReady(def, engines, generic)
	if !ready && os.Getenv("MOCK_MODEL") != "1" {
		s.a.setNotice("ask-ai-no-engine")
		s.fail(c.id, "no_engine")
		return
	}
	if name == "" {
		name = "claude"
	}
	s.a.setNotice("")
	release, code := s.a.docApps.asks.take(out.rec.ID, time.Now())
	if code != "" {
		s.fail(c.id, code)
		return
	}
	defer release()
	if usesGeneric {
		// A hand-configured engine runs only under full access, so taking full
		// access back stops this ask too.
		s.mu.Lock()
		c.fullAccess = true
		s.mu.Unlock()
	}
	run := s.a.docApps.startRun(out.rec, c, "ai", name, "")
	s.a.changed()
	defer func() {
		s.a.docApps.endRun(run)
		s.a.changed()
	}()

	askCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	started, sent, tooLarge := time.Now(), 0, false
	result, err := askAIWith(askCtx, aiedit.AskRequest{
		System: askPreamble(out.rec.Name) + args.System,
		Prompt: args.Prompt,
	}, aiedit.AskOptions{Default: def, Engines: engines, Models: s.a.rt.cfg.AIEditModels(), Efforts: s.a.rt.cfg.AIEditEfforts(), Mock: os.Getenv("MOCK_MODEL") == "1",
		AllowGeneric: generic, Dir: filepath.Dir(out.rec.DocumentPath)}, func(chunk string) {
		if tooLarge {
			return
		}
		if sent += len(chunk); sent > askMaxOut {
			tooLarge = true
			cancel()
			return
		}
		data, _ := json.Marshal(chunk)
		s.send(docapps.Frame{Type: "event", ID: c.id, Name: "text", Data: data})
	})
	end := "done"
	switch {
	case tooLarge || err == nil && len(result.Text) > askMaxOut:
		end = "too_large"
		s.fail(c.id, "too_large")
	case ctx.Err() != nil:
		end = "stopped"
		s.stopped(c)
	case err != nil:
		end = "failed"
		var coded *aiedit.Error
		if errors.As(err, &coded) && coded.Code == "too_large" {
			end = "too_large"
			s.fail(c.id, "too_large")
		} else if errors.As(err, &coded) && (coded.Code == "engine_unavailable" || coded.Code == "unknown_engine" || coded.Code == "engine_unsupported") {
			s.fail(c.id, "no_engine")
		} else {
			s.fail(c.id, "unavailable")
		}
	default:
		reply := askReply{Text: result.Text, Engine: result.Engine, Model: result.Model}
		if args.JSON {
			if json.Unmarshal([]byte(strings.TrimSpace(result.Text)), &reply.Value) != nil {
				end = "bad_json"
				s.fail(c.id, "bad_json")
				break
			}
		}
		s.ok(c.id, reply)
	}
	s.a.logApp(out.rec.ID, docapps.Activity{Kind: "ai", Engine: result.Engine, Model: result.Model,
		In: len(args.Prompt) + len(args.System), Out: sent, Ms: time.Since(started).Milliseconds(), End: end})
}

// holdsFullAccess reports whether this load may use full access now without a
// question. Ask AI may then run an engine the person configured by hand, which
// is a command like any other (decision 64). It never asks: it judges the same
// input check builds.
func (s *appSession) holdsFullAccess() bool {
	rec, ok := s.record()
	if !ok {
		return false
	}
	s.mu.Lock()
	loaded := s.loaded
	s.mu.Unlock()
	verdict, _ := s.a.readTier(rec.DocumentPath)
	in := docapps.Input{
		Verdict:  verdict,
		Loaded:   codeset.Set{Hash: loaded.Hash, Unpinned: loaded.Unpinned},
		Declared: loaded.Can,
		Key:      "full-access",
		Rows:     s.a.docApps.grants.Rows(rec.ID),
	}
	return docapps.Judge(in, verdict.Code, false).Step == docapps.StepGo
}

// askPreamble is the fixed start of every Ask AI system prompt. It is not
// copy a person sees.
func askPreamble(name string) string {
	return "You are answering a question from the installed app \"" + name + "\". Your answer goes to the app, which shows or uses it. You have no tools and cannot read files.\n\n"
}
