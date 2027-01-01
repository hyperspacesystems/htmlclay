package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/appworker"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/pagecall"
	"github.com/panphora/htmlclay/internal/pagegrants"
	"github.com/panphora/htmlclay/internal/pathtree"
	"github.com/panphora/htmlclay/internal/tier"
)

// anyCommand is the one-command question's answer that goes on to the question
// about any command.
const anyCommand = "any-command"

// shown is what the question about any command says the page tried: a command
// line, or a file operation with the path the page wrote in target.
func (w fullWant) shown() (action, target string) {
	if w.file != nil {
		return w.file.Call, commandText([]string{w.file.Path})
	}
	argv := w.run.argv()
	if w.run.program != "" {
		argv = w.run.command()
	}
	return commandLine(argv), ""
}

// maxShownCommand is how long a command line the question shows whole. A longer
// one is asked about as any command, because an answer for one exact command
// means nothing when the person cannot read all of it.
const maxShownCommand = 1000

// fullWant is what a page asks full access for, in a tab or an app window: a
// command, or one file operation. Exactly one is set.
type fullWant struct {
	run  *runCall
	file *appworker.FSOp
}

// gate decides one run or file call: the served folder's rule, then the answers
// already given, asking when there is none. It finds a run's program first, so
// the question names the file that will run and a missing program asks nothing.
// Only an answer about any command covers a file call. grant is the id of the
// answer that lets the call go; code is "" then.
func (p *pageScripts) gate(ctx context.Context, page pagecall.Ref, path string, want fullWant) (grant, code, message string) {
	if err := p.grants.Err(); err != nil {
		p.a.rt.logger.Printf("Page commands: %v", err)
		return "", "io_error", fmt.Sprintf(pageGrantsUnreadableText, p.grants.Path())
	}
	// An installed app runs commands through its own window and grant, never
	// through a tab's (D10), on whichever route its page reached Hyperclay Desktop.
	if _, ok := p.a.installedAppAtPath(path); ok {
		return "", "invalid", pageInstalledAppText
	}
	// In a folder whose shared switch is on, someone else can change what runs
	// under this page's answer: the page itself, a script beside it, or a
	// sibling page that opens it and reads its token. So no page there runs
	// commands until the person turns the switch off (design 2.10).
	anchor := p.sharedAnchor(path)
	if p.sharedNear(path, anchor, page.Root) {
		return "", "shared_folder", pageSharedFolderText
	}
	if p.neverAny(path, anchor) {
		return "", "never", ""
	}
	if page.Root != "" {
		if code, message := p.a.pageGate().FolderGate(ctx, path, page.Root, pageCommandsNeed(want.file != nil)); code != "" {
			return "", code, message
		}
	}
	// A file call's path is never looked at here, because looking at a network
	// path makes Windows sign in to that server.
	found := true
	var q pagegrants.Query
	var command []string // what one answer can be for
	if r := want.run; r != nil {
		found = r.look(p.refreshPath)
		q.Command, q.AnyOnly = r.judged()
		q.Dir, command = r.dir, oneCommand(*r)
	}
	if found {
		// An answer that already covers this run never waits behind a question
		// about another command.
		if s, err := p.standing(path, anchor, q); err != nil {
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
	s, err := p.standing(path, anchor, q)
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
	row, answered := p.ask(ctx, page, path, anchor, command, want, s)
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
	row.ID = pagegrants.IDForCommand(row.Path, row.Command, row.Dir)
	p.a.changed()
	return p.admit(ctx, page, path, row)
}

// pathRefreshEvery is how often a missing program may make Hyperclay Desktop start the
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

// standing is what Hyperclay Desktop knows about a page before it asks.
type standing struct {
	row      pagegrants.Row
	answered bool
	owner    htmlfileapps.Owner
	mark     string // the page's download mark, which an answer for this file is tied to
	mine     bool   // the person's own file, or one they vouched for, so a folder's Allow covers it
}

// standing reads the answer that covers a run, dropping an Allow for this file
// that was given before a new download replaced it.
func (p *pageScripts) standing(path, anchor string, q pagegrants.Query) (standing, error) {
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
	// A page whose signature does not count is a stranger's too, with no
	// download mark to say so.
	stranger := p.a.stranger(path)
	if stranger {
		s.owner = htmlfileapps.OwnerElsewhere
	}
	s.mine = owner == htmlfileapps.OwnerYours && !stranger
	q.Path, q.Anchor, q.Folders = path, anchor, s.mine
	for {
		s.row, s.answered = p.grants.Decide(q)
		if !s.answered || !s.row.Allows() || !pathtree.Same(s.row.Path, path) || s.row.Mark == s.mark {
			return s, nil
		}
		if _, _, err := p.grants.Delete(s.row.ID); err != nil {
			return standing{}, err
		}
		p.a.changed()
	}
}

// sharedNear reports a page whose code someone else can reach: its folder's
// shared switch is on, or that of a folder below whose pages have its address
// and so can act as it.
func (p *pageScripts) sharedNear(path, anchor, root string) bool {
	if p.a.sharedOn(path) {
		return true
	}
	return slices.ContainsFunc(p.a.rt.cfg.SharedFoldersOn(), func(dir string) bool {
		inside := filepath.Join(dir, "page.html")
		if root != "" {
			return pathtree.Inside(canonicalPath(root), canonicalPath(dir))
		}
		if anchor == "" || !pathtree.Inside(anchor, canonicalPath(dir)) {
			return false
		}
		other, ok := p.a.trustedAnchor(inside)
		return ok && pathtree.Same(canonicalPath(other), anchor)
	})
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
// variable, the line is too long to show whole, or the program may take its
// orders from its standard input.
func oneCommand(r runCall) []string {
	command := r.command()
	if r.program == "" || len(r.args.Env) > 0 || runsItsInput(command, r.dir) ||
		len([]rune(commandText(command))) > maxShownCommand {
		return nil
	}
	return command
}

// judged is the command line the answers are read for, and whether only an
// any-command answer may allow it. A Never for the command counts either way.
func (r runCall) judged() (command []string, anyOnly bool) {
	if r.program == "" {
		return nil, true
	}
	return r.command(), oneCommand(r) == nil
}

// inlineCode is every shell and interpreter Hyperclay Desktop knows, with the options
// that give one its code on the command line.
var inlineCode = map[string][]string{
	"sh": {"-c"}, "bash": {"-c"}, "zsh": {"-c"}, "dash": {"-c"}, "ksh": {"-c"}, "fish": {"-c"}, "csh": {"-c"}, "tcsh": {"-c"},
	"powershell": {"-c", "-command"}, "pwsh": {"-c", "-command"}, "osascript": {"-e"},
	"python": {"-c"}, "pythonw": {"-c"}, "pypy": {"-c"}, "py": {"-c"}, "ruby": {"-e"}, "perl": {"-e", "-E"}, "lua": {"-e"}, "luajit": {"-e"}, "php": {"-r"},
	"node": {"-e", "-p", "--eval", "--print"}, "nodejs": {"-e", "-p", "--eval", "--print"}, "bun": {"-e", "-p", "--eval", "--print"}, "deno": nil,
}

// startsOthers are programs that start whatever program they are given, or run
// what they read somewhere else.
var startsOthers = map[string]bool{
	"env": true, "xargs": true, "ssh": true, "sudo": true, "doas": true, "nohup": true, "nice": true, "time": true,
	"timeout": true, "gtimeout": true, "script": true, "expect": true, "busybox": true, "wsl": true, "parallel": true,
	"arch": true, "xcrun": true, "caffeinate": true, "sandbox-exec": true, "setsid": true, "stdbuf": true, "taskset": true,
	"ionice": true, "chrt": true, "unshare": true, "at": true, "batch": true, "crontab": true,
	"cmd": true, "conhost": true, "forfiles": true, "cscript": true, "wscript": true, "mshta": true, "rundll": true,
	// Their input can hold a shell command.
	"sqlite": true, "psql": true, "mysql": true, "mariadb": true, "duckdb": true, "ed": true, "ex": true, "vi": true, "vim": true,
	"lldb": true, "gdb": true, "m" /* m4 */ : true, "irb": true, "tclsh": true,
}

// readsOrders are programs that take their orders from a file an argument
// names, which can be their input.
var readsOrders = map[string]bool{"make": true, "gmake": true, "awk": true, "gawk": true, "mawk": true, "nawk": true}

// plainOptions are the options before a script that take no value and never
// make a program read its input. Any other option there is asked about as any
// command, because its value can be mistaken for the script.
var plainOptions = map[string]bool{
	"-u": true, "-B": true, "-e": true, "-x": true, "-eu": true, "-ex": true, "-eux": true, "-A": true, "--allow-all": true, "--no-warnings": true,
}

// runsItsInput reports a command that may run the text it reads: a shell or an
// interpreter with neither inline code nor a script that exists, or a program
// that starts another. The page chooses the input of every run, so an answer
// for that one command line would be an answer for any command.
func runsItsInput(command []string, dir string) bool {
	program := command[0]
	if namedRunsItsInput(program, command[1:], dir) {
		return true
	}
	if runtime.GOOS == "windows" && networkPath(program) {
		return false
	}
	// A link can give a shell any name.
	real, err := filepath.EvalSymlinks(program)
	return err == nil && namedRunsItsInput(real, command[1:], dir)
}

func namedRunsItsInput(program string, args []string, dir string) bool {
	name := strings.TrimRight(strings.ToLower(programName(program)), "0123456789.-")
	if startsOthers[name] {
		return true
	}
	if readsOrders[name] {
		return namesInput(dir+"/") || slices.ContainsFunc(args, namesInput)
	}
	inline, known := inlineCode[name]
	if !known {
		return false
	}
	anyCase := name == "powershell" || name == "pwsh"
	for i, arg := range args {
		option := arg
		if anyCase {
			option = strings.ToLower(arg)
		}
		switch {
		case i == 0 && arg == "run" && (name == "bun" || name == "deno"):
		case slices.Contains(inline, option):
			// Anything beside the code can make the program read its input too.
			rest := args[i+1:]
			return len(rest) != 1 || strings.HasPrefix(rest[0], "-")
		case !strings.HasPrefix(arg, "-"):
			return !scriptAt(arg, dir)
		case !plainOptions[arg]:
			return true
		}
	}
	return true
}

// namesInput reports an argument that can name a program's own input.
func namesInput(arg string) bool {
	arg = strings.ToLower(arg)
	return strings.HasSuffix(arg, "-") || strings.Contains(arg, "dev/") || strings.Contains(arg, "proc/")
}

// scriptAt reports a script that is a plain file on this computer.
func scriptAt(path, dir string) bool {
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	if runtime.GOOS == "windows" && networkPath(path) {
		return false
	}
	path = filepath.Clean(path)
	if strings.HasPrefix(path, "/dev/") || strings.HasPrefix(path, "/proc/") {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// look is find, except that nothing on a network path is looked at before the
// person allows it, because looking makes Windows sign in to that server. Such a
// run is asked about as any command, and the worker finds its program afterwards.
func (r *runCall) look(refresh func() bool) bool {
	return runtime.GOOS == "windows" && r.namesNetwork() || r.find(refresh)
}

// namesNetwork reports a run whose program, folder or PATH the page wrote as a
// Windows network path.
func (r runCall) namesNetwork() bool {
	if networkPath(r.args.Command) || networkPath(r.args.Cwd) {
		return true
	}
	for name, value := range r.args.Env {
		if strings.EqualFold(name, "PATH") && networkPath(value) {
			return true
		}
	}
	return false
}

// networkPath reports text that holds a Windows network or device path, such as
// \\server\share, with either slash. Quotes are left out first, because Windows
// leaves them out of each folder in PATH.
func networkPath(s string) bool {
	s = strings.NewReplacer("/", `\`, `"`, "").Replace(s)
	return strings.Contains(s, `\\`) || strings.Contains(s, `\??\`)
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

// ask asks the person about a call no answer covers, and is the answer to keep.
// answered is false when they put the question away, or its tab went away. It
// asks about the one command first; about any command only when an answer for one
// command cannot cover the run, or when the person goes on to it.
func (p *pageScripts) ask(ctx context.Context, page pagecall.Ref, path, anchor string, command []string, want fullWant, s standing) (row pagegrants.Row, answered bool) {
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
		dir := want.run.dir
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
		q := confirm.Ask{Kind: appcore.RequestRunCommand, Scope: "page-commands", Program: pagegrants.IDForCommand(path, command, dir), Dir: commandText([]string{dir}),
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
		row.Command, row.Dir = command, dir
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
	action, target := want.shown()
	q := confirm.Ask{Kind: appcore.RequestAppFullAccess, Scope: "page-commands", Power: "full-access", Program: pagegrants.IDFor(place),
		Detail: filepath.Base(place), Action: action, Target: target, Answers: appcore.AnswersFor(appcore.RequestAppFullAccess)}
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
