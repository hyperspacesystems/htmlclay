package main

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/pagecall"
	"github.com/panphora/htmlclay/internal/pagegrants"
	"github.com/panphora/htmlclay/internal/tier"
)

// anyCommand is the one-command question's answer that goes on to the question
// about any command.
const anyCommand = "any-command"

// maxShownCommand is how long a command line the question shows whole. A longer
// one is asked about as any command, because an answer for one exact command
// means nothing when the person cannot read all of it.
const maxShownCommand = 1000

// gate decides one run: the served folder's rule, then the answers already
// given, asking when there is none. It finds the program first, so the question
// names the file that will run and a missing program asks nothing. grant is the
// id of the answer that lets the run start; code is "" then.
func (p *pageScripts) gate(ctx context.Context, page pagecall.Ref, path string, r *runCall) (grant, code, message string) {
	if err := p.grants.Err(); err != nil {
		p.a.rt.logger.Printf("Page commands: %v", err)
		return "", "io_error", fmt.Sprintf(pageGrantsUnreadableText, p.grants.Path())
	}
	// An installed app runs commands through its own window and grant, never
	// through a tab's (D10), on whichever route its page reached HTML Clay.
	if _, ok := p.a.installedAppAtPath(path); ok {
		return "", "invalid", pageInstalledAppText
	}
	// In a folder whose shared switch is on, someone else can change what runs
	// under this page's answer: the page itself, a script beside it, or a
	// sibling page that opens it and reads its token. So no page there runs
	// commands until the person turns the switch off (design 2.10).
	if p.a.sharedOn(path) {
		return "", "shared_folder", pageSharedFolderText
	}
	anchor := p.sharedAnchor(path)
	if p.neverAny(path, anchor) {
		return "", "never", ""
	}
	if page.Root != "" {
		if code, message := p.a.pageGate().FolderGate(ctx, path, page.Root, pageCommandsNeed()); code != "" {
			return "", code, message
		}
	}
	found := r.find(p.refreshPath)
	command := oneCommand(*r, path)
	if found {
		// An answer that already covers this run never waits behind a question
		// about another command.
		if s, err := p.standing(path, anchor, command); err != nil {
			return "", "io_error", ""
		} else if s.answered {
			return p.admit(ctx, page, path, s.row)
		}
	}
	key := path
	if anchor != "" {
		key = anchor
	}
	sem := p.askSem(key)
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return "", "dismissed", ""
	}
	defer func() { <-sem }()
	// Read the answers again: another call may have asked while this one waited.
	s, err := p.standing(path, anchor, command)
	if err != nil {
		return "", "io_error", ""
	}
	if found && s.answered {
		return p.admit(ctx, page, path, s.row)
	}
	p.mu.Lock()
	until := p.quiet[path]
	p.mu.Unlock()
	if time.Now().Before(until) {
		return "", "dismissed", ""
	}
	// Said only here, one call at a time and never in the quiet minute, so a page
	// cannot list the programs on this computer behind the person's back.
	if !found {
		return "", "invalid", commandNotFoundText()
	}
	// A page that could never run commands is refused before it is asked
	// about, judged by its script tags alone: nothing is fetched for a page the
	// person has not allowed.
	if code, message := p.pinned(ctx, page, path, false); code != "" {
		return "", code, message
	}
	row, answered := p.ask(ctx, page, path, anchor, command, *r, s)
	if !answered {
		p.mu.Lock()
		p.quiet[path] = time.Now().Add(pageAskQuietFor)
		p.mu.Unlock()
		return "", "dismissed", ""
	}
	if err := p.grants.Put(row); err != nil {
		p.a.rt.logger.Printf("Page commands: could not keep the answer for %s: %v", row.Name, err)
		return "", "io_error", ""
	}
	row.ID = pagegrants.IDForCommand(row.Path, row.Command)
	p.a.changed()
	return p.admit(ctx, page, path, row)
}

// pathRefreshEvery is how often a missing program may make HTML Clay start the
// person's login shell to read their PATH again, so a page that keeps calling a
// program this computer lacks does not keep it busy.
const pathRefreshEvery = 5 * time.Second

func (p *pageScripts) refreshPath() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if time.Since(p.looked) < pathRefreshEvery {
		return false
	}
	p.looked = time.Now()
	return true
}

// admit ends a gate that has its answer: never, or the pinned scripts' last word.
func (p *pageScripts) admit(ctx context.Context, page pagecall.Ref, path string, row pagegrants.Row) (grant, code, message string) {
	if !row.Allows() {
		return "", "never", ""
	}
	if code, message := p.pinned(ctx, page, path, true); code != "" {
		return "", code, message
	}
	return row.ID, "", ""
}

// standing is what HTML Clay knows about a page before it asks.
type standing struct {
	row      pagegrants.Row
	answered bool
	owner    htmlfileapps.Owner
	mark     string // the page's download mark, which an answer for this file is tied to
	mine     bool   // the person made the file, or said so with This File Is Mine
}

// standing reads the answer that covers a run, dropping an Allow for this file
// that was given before a new download replaced it.
func (p *pageScripts) standing(path, anchor string, command []string) (standing, error) {
	store := p.a.tierStore()
	var seen tier.SeenRecord
	if store != nil {
		seen, _ = store.Seen(closedPath(path))
	}
	var s standing
	var err error
	if s.owner, s.mark, err = htmlfileapps.DecideOwner(path, seen); err != nil {
		return standing{}, err
	}
	owner, _, err := decideDocumentOwner(store, path)
	if err != nil {
		return standing{}, err
	}
	s.mine = owner == htmlfileapps.OwnerYours
	for {
		s.row, s.answered = p.grants.Decide(pagegrants.Query{Path: path, Command: command, Anchor: anchor, Folders: s.mine})
		if !s.answered || !s.row.Allows() || s.row.Path != path || s.row.Mark == s.mark {
			return s, nil
		}
		if _, _, err := p.grants.Delete(s.row.ID); err != nil {
			return standing{}, err
		}
		p.a.changed()
	}
}

// neverAny reports a Never for every command the page could run.
func (p *pageScripts) neverAny(path, anchor string) bool {
	row, ok := p.grants.Decide(pagegrants.Query{Path: path, Anchor: anchor})
	return ok && !row.Allows()
}

// sharedAnchor is the trusted folder whose address a page shares with its
// neighbours, or nothing. Any of them can read the page's token, so there an
// answer is for the whole folder: one for a single file would mean nothing.
func (p *pageScripts) sharedAnchor(path string) string {
	if !p.a.onSharedTrustedAddress(path) {
		return ""
	}
	anchor, _ := p.a.trustedAnchor(path)
	return canonicalPath(anchor)
}

// oneCommand is the exact command line an answer can be for, or nothing when
// only an any-command answer may cover the run: the page set an environment
// variable or another folder, the line is too long to show whole, or the
// program takes its orders from its standard input.
func oneCommand(r runCall, path string) []string {
	command := r.command()
	if r.program == "" || len(r.args.Env) > 0 || r.dir != filepath.Dir(path) || runsItsInput(command) ||
		len([]rune(commandText(command))) > maxShownCommand {
		return nil
	}
	return command
}

// inputRunners are the shells and interpreters that run whatever text they
// read when they are started with no script.
var inputRunners = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "fish": true, "csh": true, "tcsh": true,
	"cmd": true, "powershell": true, "pwsh": true, "osascript": true,
	"python": true, "pypy": true, "node": true, "bun": true, "deno": true, "ruby": true, "perl": true, "php": true, "lua": true,
}

// runsItsInput reports a shell or an interpreter started with no script and no
// inline code. The page chooses the input of every run, so an answer for that
// one command line would be an answer for any command.
func runsItsInput(command []string) bool {
	name := strings.TrimRight(strings.ToLower(programName(command[0])), "0123456789.")
	if !inputRunners[name] {
		return false
	}
	for _, arg := range command[1:] {
		if arg == "-" || arg == "-s" {
			return true
		}
		if !strings.HasPrefix(arg, "-") {
			return false
		}
	}
	return true
}

// programName is a program's name without the ending Windows adds.
func programName(path string) string {
	name := filepath.Base(path)
	switch ext := filepath.Ext(name); strings.ToLower(ext) {
	case ".exe", ".cmd", ".bat", ".com":
		return strings.TrimSuffix(name, ext)
	}
	return name
}

// ask asks the person about a run no answer covers, and is the answer to keep.
// answered is false when they put the question away, or its tab went away. It
// asks about the one command first; about any command only when an answer for one
// command cannot cover the run, or when the person goes on to it.
func (p *pageScripts) ask(ctx context.Context, page pagecall.Ref, path, anchor string, command []string, r runCall, s standing) (row pagegrants.Row, answered bool) {
	typed := s.owner == htmlfileapps.OwnerElsewhere
	reg := p.a.registry()
	put := func(q confirm.Ask) string {
		q.Document, q.Origin, q.Owner, q.Typed, q.Raise = path, ownerOrigin(s.owner), string(s.owner), typed, true
		reply, err := reg.Ask(ctx, q)
		if err != nil {
			return confirm.ChoiceDeny
		}
		reg.Close(reply.ID)
		if typed && strings.HasPrefix(reply.Choice, "allow") && !confirm.PhraseOK(reply.Text) {
			return confirm.ChoiceDeny
		}
		return reply.Choice
	}
	at := func(place string) pagegrants.Row {
		return pagegrants.Row{Path: place, Name: filepath.Base(place), Owner: string(s.owner), At: time.Now().UTC().Format(time.RFC3339)}
	}
	if command != nil {
		folder, tree := anchor, anchor != ""
		if anchor == "" && s.mine {
			folder, tree = p.a.answerFolder(page.Root, path)
		}
		answers := appcore.AnswersFor(appcore.RequestRunCommand)
		if anchor != "" {
			answers = slices.DeleteFunc(answers, func(a string) bool { return a == "allow-file" })
		}
		if folder == "" {
			answers = slices.DeleteFunc(answers, func(a string) bool { return a == "allow-folder" })
		}
		q := confirm.Ask{Kind: appcore.RequestRunCommand, Scope: "page-commands", Program: pagegrants.IDForCommand(path, command),
			Detail: filepath.Base(path), Target: programName(command[0]), Action: commandText(command), Answers: answers}
		if folder != "" {
			q.Folder, q.Path = filepath.Base(folder), folder
		}
		choice := put(q)
		inFolder := choice == "allow-folder" || choice == "never" && anchor != ""
		if inFolder {
			row = at(folder)
			row.Folder, row.Tree = true, tree
		} else {
			row = at(path)
			row.Mark = s.mark
		}
		row.Command = command
		switch choice {
		case "allow-file", "allow-folder":
			row.Answer, row.Typed = pagegrants.AnswerAllowCommand, typed
			return row, true
		case "never":
			row.Answer = pagegrants.AnswerNeverCommand
			return row, true
		case anyCommand:
		default:
			return row, false
		}
	}
	place := path
	if anchor != "" {
		place = anchor
	}
	q := confirm.Ask{Kind: appcore.RequestAppFullAccess, Scope: "page-commands", Power: "full-access", Program: pagegrants.IDFor(place),
		Detail: filepath.Base(place), Action: commandLine(r.command()), Answers: appcore.AnswersFor(appcore.RequestAppFullAccess)}
	if anchor != "" {
		q.Folder, q.Path = filepath.Base(anchor), anchor
	}
	choice := put(q)
	row = at(place)
	if anchor == "" {
		row.Mark = s.mark
	}
	switch choice {
	case "allow":
		row.Answer, row.Typed = pagegrants.AnswerAllow, typed
	case "never":
		row.Answer = pagegrants.AnswerNever
	default:
		return row, false
	}
	return row, true
}
