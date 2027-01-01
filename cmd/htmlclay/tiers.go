package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/builtin"
	"github.com/panphora/htmlclay/internal/codeset"
	"github.com/panphora/htmlclay/internal/config"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/pathrel"
	"github.com/panphora/htmlclay/internal/platform"
	"github.com/panphora/htmlclay/internal/recents"
	"github.com/panphora/htmlclay/internal/tier"
)

// strangerReadProgram names the read a page nobody vouches for asked for, so
// the warning says what the page wanted. besideReadProgram is the same for a
// file the page shows from its own folder, and servedOpenProgram for a document
// opened from a served folder.
const (
	strangerReadProgram = "read"
	besideReadProgram   = "beside"
	servedOpenProgram   = "open"
)

// documentQuestion is an open question about a document.
type documentQuestion struct {
	// done closes when the question is over.
	done chan struct{}
	// forward is when the question came to the front for the page that waits on
	// it, so the page's next file does not bring it up again. Zero while it
	// never did.
	forward time.Time
}

// besideWaitMax is how long the files a page shows wait for the answer. A
// browser follows at most 20 redirects, and each wait of server.besideWaitHop
// ends in one.
const besideWaitMax = 90 * time.Second

const (
	documentAnswerDeny    = "deny-document"
	documentAnswerTrust   = "trust-document"
	documentAnswerClaim   = "claim-document"
	documentDialogTitle   = "Allow %s?"
	documentDialogLead    = "If you allow it, this page can:"
	documentDialogFolder  = "Read and change every file in"
	documentDialogNet     = "Send what it reads to any website"
	documentDialogHolds   = "Hyperclay Desktop remembers your choice until this file's code changes."
	teamCodeDialogTitle   = "Let %s run its new code?"
	teamCodeDialogMessage = "This HTML file is in %s, a team folder, and its code changed since you last allowed it. Allowing holds until its code changes again."
)

// openTiers opens the trust store in the config folder. The first launch that
// has no upgrade record runs the upgrade: it records the trusted folders of
// that moment, and every document opened before that has no download mark
// counts as the person's own. Any command that opens the store first, such as
// hyperclay trust from a terminal, cannot skip it that way.
func (a *app) openTiers(opened *recents.Store) *tier.Store {
	store, _, err := tier.Open(filepath.Join(a.rt.configDir, "trust"))
	if err != nil {
		a.rt.logger.Printf("Could not open the record of trusted documents: %v", err)
		return nil
	}
	if _, done := store.Upgrade(); done {
		return store
	}
	var folders []string
	for _, f := range a.rt.cfg.TrustedFolderList() {
		folders = append(folders, closedPath(f.Path))
	}
	if err := store.MarkUpgrade(folders); err != nil {
		a.rt.logger.Printf("Could not record the upgrade of trusted documents: %v", err)
	}
	a.keepTeamAllows(store)
	if opened == nil {
		return store
	}
	for _, e := range opened.List() {
		if _, err := os.Stat(e.Path); err != nil || platform.Downloaded(e.Path) {
			continue
		}
		if first, err := store.NoteSeen(closedPath(e.Path), false); err == nil && first {
			_ = store.TrustPath(closedPath(e.Path), false, tier.HowUpgrade)
		}
	}
	return store
}

// tierStore is the record of where documents came from and whose code the
// person trusts. Nil when this launch has no config folder.
func (a *app) tierStore() *tier.Store {
	a.initCore()
	a.core.mu.Lock()
	defer a.core.mu.Unlock()
	return a.core.tiers
}

// tierOf decides who vouches for document's code. The first time Hyperclay Desktop
// sees a document it records whether the file carried a download mark, before
// a save of its own could change the file.
func (a *app) tierOf(document string) tier.Verdict {
	v, _ := a.readTier(document)
	return v
}

// readTier reads document once and returns its verdict with the bytes the
// verdict is for, so a caller that acts on the file's content acts on exactly
// the code that was checked. data is nil when the file cannot be read.
func (a *app) readTier(document string) (v tier.Verdict, data []byte) {
	path := closedPath(document)
	store := a.tierStore()
	if store == nil {
		return tier.Verdict{Tier: tier.Unknown, Reason: tier.ReasonUnrecorded}, nil
	}
	in := tier.Input{
		Path:       path,
		Team:       a.scopeOf(path).Kind != config.ScopeLocal,
		Downloaded: !a.madeByHTMLClay(path) && platform.Downloaded(path),
		Keys:       codeset.Ecosystem,
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > codeset.MaxDocument {
		in.Unreadable = true
	} else if data, err = os.ReadFile(path); err != nil || len(data) > codeset.MaxDocument {
		in.Unreadable, data = true, nil
	} else if set, ok := a.codeSetOfData(path, data); ok {
		in.Set = &set
	} else {
		in.Unreadable, data = true, nil
	}
	seen, known := store.Seen(path)
	if !known && !in.Unreadable {
		_, sigErr := codeset.Verify(*in.Set, in.Keys)
		sight := tier.Sight{Path: path, Code: in.Set.Hash, Downloaded: in.Downloaded, BrokenSignature: tier.BrokenSignature(sigErr), Developer: store.Developer(), Changed: platform.WrittenAt(info)}
		if err := store.Note(sight); err != nil {
			a.rt.logger.Printf("Could not record the first sight of %s: %v", path, err)
		}
		if seen, known = store.Seen(path); !known {
			seen = tier.SeenRecord{Path: path, Downloaded: in.Downloaded}
		}
	}
	// Developer mode acts through the first sight only: turning it on later
	// does not adopt documents Hyperclay Desktop already saw.
	in.Developer = seen.Developer
	return store.Of(in), data
}

type cachedCodeSet struct {
	sum [sha256.Size]byte
	set codeset.Set
}

// codeSetOf returns the document's code set. Every program call and AI request
// asks for the tier, and parsing costs about 25 ms per megabyte, so a document
// is parsed again only when its bytes changed since the last read. The bytes,
// not the file's times, decide, because trust follows the code and any program
// can set a file's times back.
func (a *app) codeSetOf(path string) (codeset.Set, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return codeset.Set{}, false
	}
	return a.codeSetOfData(path, data)
}

func (a *app) codeSetOfData(path string, data []byte) (codeset.Set, bool) {
	sum := sha256.Sum256(data)
	a.core.mu.Lock()
	cached, ok := a.core.codeSets[path]
	a.core.mu.Unlock()
	if ok && cached.sum == sum {
		return cached.set, true
	}
	set, err := codeset.Of(data)
	if err != nil {
		return codeset.Set{}, false
	}
	a.core.mu.Lock()
	if a.core.codeSets == nil {
		a.core.codeSets = make(map[string]cachedCodeSet)
	}
	a.core.codeSets[path] = cachedCodeSet{sum: sum, set: set}
	a.core.mu.Unlock()
	return set, true
}

// aiEditFiles is both hosts' answer to whether document's AI requests may
// attach its sibling files: only a document the person or a signed release
// vouches for.
func (a *app) aiEditFiles(document string) bool {
	return a.tierOf(document).Trusted()
}

// trustDocument records document as the person's own: its path, and its code
// wherever that code turns up, so another copy of the same code opens without
// asking. A document trusted while it carries a download mark stays trusted
// with it. A document with no code at all trusts only its path: every page
// without a script has that same empty code set, so trusting it everywhere
// would vouch for every plain page anyone downloads.
func (a *app) trustDocument(document string, how string) error {
	path := closedPath(document)
	store := a.tierStore()
	if store == nil {
		return fmt.Errorf("Hyperclay Desktop has no settings folder to record this in")
	}
	set, readable := a.codeSetOf(path)
	seen, _ := store.Seen(path)
	if err := store.TrustPath(path, platform.Downloaded(path) || seen.Downloaded, how); err != nil {
		return err
	}
	if !readable || set.Parts == 0 {
		return nil
	}
	return store.TrustCodeViaPath(set.Hash, path, how)
}

// recordMadeDocument records a document Hyperclay Desktop itself wrote as the person's
// own at its path. Its code is not trusted everywhere: a starter template's
// code is not only the person's, and every page without a script shares the
// same empty code set.
func (a *app) recordMadeDocument(document, how string) error {
	path := closedPath(document)
	store := a.tierStore()
	if store == nil {
		return fmt.Errorf("Hyperclay Desktop has no settings folder to record this in")
	}
	marked := platform.FileDownloadMark(path)
	if seen, ok := store.Seen(path); ok && seen.Downloaded {
		marked = true
	}
	if _, err := store.NoteSeen(path, marked); err != nil {
		return err
	}
	return store.TrustPath(path, marked, how)
}

// closedPath is document's path with its links resolved, or its cleaned
// absolute path while the file is gone.
func closedPath(document string) string {
	if real, err := resolveSymlinks(document); err == nil {
		return real
	}
	if abs, err := filepath.Abs(document); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(document)
}

// askDocument raises the one question a document's code needs before program
// reaches its folder, and returns at once because it runs on the page's own
// request: the warning for a document nobody vouches for, and the team
// question for a team document whose code the person has not allowed. One
// question per document is open at a time. After "Don't allow" on the warning
// the document never asks again until hyperclay untrust; after any other
// question that allowed nothing it stays quiet for a minute.
func (a *app) askDocument(document, program string) {
	path, err := resolveSymlinks(document)
	if err != nil {
		return
	}
	v := a.tierOf(path)
	if !a.beginDocumentAsk(path, program, v) {
		return
	}
	go a.runDocumentAsk(path, program, v, false)
}

// askServedStranger asks about a document nobody vouches for when a person opens
// it in a served folder, where it shows with its scripts off. Such a page
// cannot load itself again, so once it is allowed the app opens it again.
func (a *app) askServedStranger(document string) {
	path, err := resolveSymlinks(document)
	if err != nil || !a.servedStranger(path) {
		return
	}
	v := a.tierOf(path)
	if !answerRuns(path, v) {
		return
	}
	v.Allowed = false // an answer it has was given for another folder
	if !a.beginDocumentAsk(path, servedOpenProgram, v) {
		return
	}
	go func() {
		if a.runDocumentAsk(path, servedOpenProgram, v, false) && !a.servedStranger(path) {
			a.openPath(path)
		}
	}()
}

// beginDocumentAsk marks path as being asked about, unless it needs no warning,
// was refused, is already being asked about, or was asked about a moment ago.
func (a *app) beginDocumentAsk(path, program string, v tier.Verdict) bool {
	if !v.Warn() || v.Denied {
		return false
	}
	a.helperStateMu.Lock()
	defer a.helperStateMu.Unlock()
	if a.documentAsking[path] != nil || time.Now().Before(a.documentQuiet[path]) {
		return false
	}
	if a.documentAsking == nil {
		a.documentAsking = make(map[string]*documentQuestion)
	}
	q := &documentQuestion{done: make(chan struct{})}
	if program == besideReadProgram {
		q.forward = time.Now()
	}
	a.documentAsking[path] = q
	return true
}

// askAboutBeside raises the warning for a file the page at path shows from its
// own folder, and returns a channel that closes when the question is over, or
// nil when the page is not to wait. The page waits on that answer, so the
// question comes forward, once: after the person closed it with no answer, or
// left it for besideWaitMax, the page waits no more until the person opens the
// file again.
func (a *app) askAboutBeside(path string) <-chan struct{} {
	a.helperStateMu.Lock()
	_, closed := a.documentQuiet[path]
	a.helperStateMu.Unlock()
	if closed {
		a.askDocument(path, strangerReadProgram)
		return nil
	}
	a.askDocument(path, besideReadProgram)
	a.helperStateMu.Lock()
	q := a.documentAsking[path]
	hidden := q != nil && q.forward.IsZero()
	if hidden {
		q.forward = time.Now()
	}
	waits := q != nil && time.Since(q.forward) < besideWaitMax
	a.helperStateMu.Unlock()
	if hidden {
		a.raiseOpenQuestions(path)
	}
	if !waits {
		return nil
	}
	return q.done
}

// openedByPerson lets the question about the file at path come forward again,
// because the person just opened it.
func (a *app) openedByPerson(path string) {
	a.helperStateMu.Lock()
	defer a.helperStateMu.Unlock()
	delete(a.documentQuiet, path)
	if q := a.documentAsking[path]; q != nil {
		q.forward = time.Time{}
	}
}

// raiseOpenQuestions brings every open question about document to the front of
// the request window. It reports whether there was one.
func (a *app) raiseOpenQuestions(document string) bool {
	if !(a.shell || (a.nativeGrants && htmlfileapps.Available())) {
		return false
	}
	path := document
	if real, err := resolveSymlinks(document); err == nil {
		path = real
	}
	raised := false
	for _, p := range a.registry().Pending() {
		if (p.Ask.Document == document || p.Ask.Document == path) && a.registry().Show(p.ID) == nil {
			raised = true
		}
	}
	return raised
}

func (a *app) runDocumentAsk(path, program string, v tier.Verdict, setup bool) (kept bool) {
	defer func() {
		a.helperStateMu.Lock()
		close(a.documentAsking[path].done)
		delete(a.documentAsking, path)
		if kept {
			delete(a.documentQuiet, path)
		} else {
			if a.documentQuiet == nil {
				a.documentQuiet = make(map[string]time.Time)
			}
			a.documentQuiet[path] = time.Now().Add(pageAskQuietFor)
		}
		a.helperStateMu.Unlock()
	}()
	presenter := a.presenter(documentDialog{app: a, inTurn: program == servedOpenProgram})
	ask := a.documentAsk(path, program, v)
	if setup {
		ask.Program = program
	}
	// Setting a program up, pressing Send for an AI edit, or a page that shows
	// files beside it waits on this answer, so the question comes forward. Any
	// other question from a page opening is quiet.
	if setup || program == aiEditProgramID || program == besideReadProgram {
		ask.Raise = true
	}
	reply, err := presenter.Ask(context.Background(), ask)
	if err != nil {
		a.rt.logger.Printf("Could not ask about %s: %v", path, err)
		return
	}
	defer presenter.Close(reply.ID)
	switch reply.Choice {
	case helperAnswerAllowDocument:
		err = a.allowDocument(path, v.Code, ask.Path)
	case documentAnswerTrust:
		err = a.trustDocument(path, tier.HowAnswer)
	case documentAnswerClaim:
		if !a.askClaim(context.Background(), path) {
			a.rt.logger.Printf("%s was not made the person's own; its page can ask again in a minute", path)
			return
		}
	case documentAnswerDeny:
		if err = a.denyDocument(path); err == nil {
			a.settleRefusedDocument(path)
		}
	default:
		if reply.Choice == helperAnswerDeny {
			a.settleRefusedDocument(path)
		}
		a.rt.logger.Printf("%s was not allowed; its page can ask again in a minute", path)
		return
	}
	if err != nil {
		a.rt.logger.Printf("Could not record the answer for %s: %v", path, err)
		return
	}
	if reply.Choice == documentAnswerTrust || reply.Choice == documentAnswerClaim {
		if err := a.tierStore().OpenFolder(path, ask.Path); err != nil {
			a.rt.logger.Printf("Could not record the folder of %s: %v", path, err)
		}
	}
	kept = true
	a.rt.logger.Printf("Document %s: %s", reply.Choice, path)
	a.changed()
	return
}

// strangerRead is the server's answer to a page nobody vouches for asking to
// read file, outside what it may: the read is refused and the warning is
// raised, as for AI editing or a program. A person who wants the page to reach
// its folder answers the warning, which allows the page for the code it is
// running. While the warning is open, a read in the folder it names gets a
// channel to wait on, so what the page shows arrives with the answer.
func (a *app) strangerRead(document, file string) (refuse bool, answered <-chan struct{}) {
	path := closedPath(document)
	v := a.tierOf(path)
	if !v.Warn() {
		return false, nil
	}
	if v.Tier == tier.Unknown && pathrel.SameOrBelow(file, a.askedFolder(path)) {
		return true, a.askAboutBeside(path)
	}
	a.askDocument(path, strangerReadProgram)
	return true, nil
}

// answeredFolder is the folder the page at document may read because the person
// answered the warning about it, which named that folder: after Allow for the
// code the file has now, and after an answer there that made the file theirs.
// Empty for a page the warning was never about, and once the code of an allowed
// page has changed.
func (a *app) answeredFolder(document string) string {
	path := closedPath(document)
	v := a.tierOf(path)
	switch {
	case v.Tier == tier.Unknown && v.Allowed && answerRuns(path, v):
		return v.Folder
	case v.Tier == tier.Mine:
		rec, _ := a.tierStore().PathTrust(path)
		return rec.Folder
	}
	return ""
}

// askedFolder is the folder the warning about path names: the trusted or served
// folder around it, or else the folder it is in.
func (a *app) askedFolder(path string) string {
	if owner, err := a.ResolveDocument(path); err == nil && (owner.Kind == OwnerTrusted || owner.Kind == OwnerServed) {
		return owner.FolderPath
	}
	return filepath.Dir(path)
}

// teamCodeDetail marks the team question about a code change, so the window
// can say the code changed rather than showing the ordinary team sentence.
const teamCodeDetail = "team"

// teamCodeChanged reports a team document whose code the person allowed before
// and has changed since.
func (a *app) teamCodeChanged(path string, v tier.Verdict) bool {
	if v.Tier != tier.Team || v.Allowed || v.Denied || v.Code == "" {
		return false
	}
	store := a.tierStore()
	if store == nil {
		return false
	}
	answer, ok := store.Answer(path)
	return ok && !answer.Denied && answer.Code != "" && answer.Code != v.Code
}

// keepTeamAllows runs once, at the upgrade: each team document the settings
// already allow for AI editing, a built-in program or a helper program keeps
// that allow for the code it has now, so the upgrade asks nothing new. An
// allow given after the upgrade binds to the code only through the team
// question. It runs under core.mu, so it reads files and settings directly.
func (a *app) keepTeamAllows(store *tier.Store) {
	seen := map[string]bool{}
	var documents []string
	add := func(document string) {
		if document != "" && !seen[document] {
			seen[document] = true
			documents = append(documents, document)
		}
	}
	for _, d := range a.rt.cfg.AIEditDocumentList() {
		add(d.Document)
	}
	for _, id := range builtin.IDs {
		if a.rt.cfg.BuiltinOn(id) {
			for _, d := range a.rt.cfg.BuiltinDocuments(id) {
				add(d)
			}
		}
	}
	for _, d := range a.rt.cfg.HelperDecisionList() {
		if d.Allowed {
			add(d.Document)
		}
	}
	for _, document := range documents {
		path := closedPath(document)
		if a.scopeOf(path).Kind == config.ScopeLocal {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil || len(data) > codeset.MaxDocument {
			continue
		}
		set, err := codeset.Of(data)
		if err != nil || set.Hash == "" {
			continue
		}
		if err := store.Allow(path, set.Hash, ""); err != nil {
			a.rt.logger.Printf("Could not keep the earlier allow for %s: %v", path, err)
		}
	}
}

// settleRefusedDocument stops what an HTML file started and dismisses every
// question still waiting for it, so a refusal leaves nothing hanging: no AI
// edit running and no request waiting for an answer.
func (a *app) settleRefusedDocument(path string) {
	a.registry().CloseDocument(path)
	if core, ok := a.wireCoreFor(path); ok {
		core.CancelAIFor(path)
	}
	for _, core := range a.servedWireCores() {
		core.CancelAIFor(path)
	}
}

// allowDocument records "Allow for this document" for the code the person was
// shown, so the document asks again once its code changes. It may now run beside
// a page with commands, so the folder rule has to look again at once.
func (a *app) allowDocument(path, code, folder string) error {
	store := a.tierStore()
	if store == nil {
		return fmt.Errorf("Hyperclay Desktop has no settings folder to record this in")
	}
	if err := store.Allow(path, code, folder); err != nil {
		return err
	}
	a.pageGate().InvalidateFolders()
	return nil
}

func (a *app) denyDocument(path string) error {
	store := a.tierStore()
	if store == nil {
		return fmt.Errorf("Hyperclay Desktop has no settings folder to record this in")
	}
	if err := store.Deny(path); err != nil {
		return err
	}
	if s := a.aiToolsService(); s != nil {
		_ = s.Store().ForgetFolder(closedPath(path))
	}
	return nil
}

// allowTeamCode records the code a team document had when the person allowed
// one of its programs, so a teammate's later change to the code asks once
// more. code is what tierOf answered before the question.
func (a *app) allowTeamCode(document string, v tier.Verdict) {
	if v.Tier != tier.Team || v.Code == "" {
		return
	}
	path, err := resolveSymlinks(document)
	if err != nil {
		path = filepath.Clean(document)
	}
	if err := a.allowDocument(path, v.Code, ""); err != nil {
		a.rt.logger.Printf("Could not record the allowed code of %s: %v", path, err)
	}
}

// documentAsk is the question: for the warning, the document, the folder it
// could reach, and why Hyperclay Desktop cannot vouch for it; for a team document, the
// program that asked.
func (a *app) documentAsk(path, program string, v tier.Verdict) confirm.Ask {
	folder := a.askedFolder(path)
	if v.Tier == tier.Team {
		ask := confirm.Ask{
			Kind:     appcore.RequestTeamDocument,
			Document: path,
			Program:  program,
			Folder:   filepath.Base(folder),
			Identity: platform.DirIdentity(path),
			Answers:  []string{helperAnswerDeny, helperAnswerAllowDocument},
		}
		if a.scopeOf(path).Kind == config.ScopeUnknown {
			ask.Detail = helperDetailScopeUnknown
		} else if a.teamCodeChanged(path, v) {
			ask.Detail = teamCodeDetail
		}
		return ask
	}
	answers := unknownDocumentAnswers(runtime.GOOS)
	if !a.claimable(path, v) {
		answers = slices.DeleteFunc(answers, func(s string) bool { return s == documentAnswerClaim })
	}
	return confirm.Ask{
		Kind:     appcore.RequestUnknownDocument,
		Document: path,
		Folder:   filepath.Base(folder),
		Path:     folder,
		Identity: platform.DirIdentity(path),
		Detail:   v.Reason,
		Answers:  answers,
	}
}

// unknownDocumentAnswers are the HTML file warning's answers. On the Mac an
// installed app's full access depends on whether the file is the person's, so
// the warning never makes a file theirs in one click: This File Is Mine opens
// the typed question first (question 56, m7b). Windows and Linux keep the one
// click until they have apps (question 98). goos is runtime.GOOS, passed in
// so the Linux test box checks the Mac's answers too.
func unknownDocumentAnswers(goos string) []string {
	drop := documentAnswerClaim
	if htmlfileapps.AvailableOn(goos) {
		drop = documentAnswerTrust
	}
	return slices.DeleteFunc(appcore.AnswersFor(appcore.RequestUnknownDocument), func(a string) bool { return a == drop })
}

// claimable is a file This File Is Mine may make the person's own: one nobody
// vouches for, with code Hyperclay Desktop could read, outside a team folder. A signed
// file keeps its signature's verdict and a team file stays the team's, because
// a path the person trusts outranks neither (internal/tier.Of).
func (a *app) claimable(path string, v tier.Verdict) bool {
	return v.Tier == tier.Unknown && v.Code != "" && a.scopeOf(closedPath(path)).Kind == config.ScopeLocal
}

// claimAskable reports whether Hyperclay Desktop can ask This File Is Mine about the
// file at path now: it can read the file, the file may be claimed where it is,
// and something can show the question.
func (a *app) claimAskable(path string) bool {
	v, data := a.readTier(path)
	return a.claimAskableFor(path, v, data)
}

func (a *app) claimAskableFor(path string, v tier.Verdict, data []byte) bool {
	return data != nil && a.claimable(path, v) && (a.shell || (a.nativeGrants && htmlfileapps.Available()))
}

// askClaimFor asks the typed question behind This File Is Mine and, after I
// UNDERSTAND, records the file at path as the person's own. why is the reason
// shown above the question ("" for none). It reports whether the file is
// theirs now.
func (a *app) askClaimFor(ctx context.Context, path, why string) bool {
	v, data := a.readTier(path)
	if !a.claimAskableFor(path, v, data) {
		return false
	}
	folder := filepath.Dir(path)
	q := confirm.Ask{Kind: appcore.RequestClaimDocument, Document: path, Folder: filepath.Base(folder), Path: folder,
		Detail: v.Reason, Typed: true, Action: why, Answers: appcore.AnswersFor(appcore.RequestClaimDocument), Raise: true}
	decl, _ := htmlfileapps.ParseDeclaration(data)
	if snap, err := htmlfileapps.TakeSnapshot(data, v.Code, decl.Powers()); err == nil {
		whole := htmlfileapps.Compare(htmlfileapps.Snapshot{}, true, snap, nil)
		q.CodeChange = &whole
	}
	reg := a.registry()
	reply, err := reg.Ask(ctx, q)
	if err != nil {
		return false
	}
	reg.Close(reply.ID)
	if reply.Choice != "allow" || !confirm.PhraseOK(reply.Text) {
		return false
	}
	if now, _ := a.readTier(path); now.Code != v.Code || !a.claimable(path, now) {
		return false // the file changed, or changed hands, while the question was open
	}
	if err := a.claimDocument(path); err != nil {
		a.rt.logger.Printf("Could not record %s as the person's own: %v", path, err)
		return false
	}
	return true
}

// askClaim is askClaimFor with no reason shown.
func (a *app) askClaim(ctx context.Context, path string) bool { return a.askClaimFor(ctx, path, "") }

// claimDocument records path as the person's own, the way hyperclay trust
// records it, but for this path only: the same code elsewhere is still
// someone else's app, so another download of it still warns. An app installed
// for path becomes yours too, whether the person typed the phrase in a tab or
// in the app's Settings.
func (a *app) claimDocument(path string) error {
	store := a.tierStore()
	if store == nil {
		return fmt.Errorf("Hyperclay Desktop has no settings folder to record this in")
	}
	path = closedPath(path)
	seen, _ := store.Seen(path)
	if err := store.TrustPath(path, platform.Downloaded(path) || seen.Downloaded, tier.HowAnswer); err != nil {
		return err
	}
	a.claimInstalledApps(path)
	return nil
}

// documentDialog is the question where the request window is not there. The
// warning offers the same three answers the request window does, so "Trust it
// like a file I made" is reachable without a terminal; the team question asks
// about code and offers no trust. inTurn is for pages of a served folder: a
// browser that brings back its tabs opens many at once, and they ask one after
// the other.
type documentDialog struct {
	app    *app
	inTurn bool
}

const (
	documentDialogAllowLabel = "Allow for this HTML file"
	documentDialogDenyLabel  = "Don't allow"
	documentDialogTrustLabel = "Trust it like a file I made"
	documentDialogClaimLabel = "This File Is Mine"
)

// closeChoice is the answer a closed, cancelled or timed out dialog reports.
// The flow stores nothing for it, so the document stays undecided.
const closeChoice = "close"

func (d documentDialog) Ask(_ context.Context, ask confirm.Ask) (confirm.Reply, error) {
	if d.inTurn {
		d.app.servedAskMu.Lock()
		defer d.app.servedAskMu.Unlock()
	}
	title := fmt.Sprintf(documentDialogTitle, filepath.Base(ask.Document))
	message := unknownDocumentMessage(ask.Detail, appcore.DisplayPath(d.app.rt.home, ask.Path))
	labels := platform.ConfirmLabels{
		Allow:  documentDialogAllowLabel,
		Always: documentDialogTrustLabel,
		Deny:   documentDialogDenyLabel,
	}
	canTrust := slices.Contains(ask.Answers, documentAnswerTrust)
	claimHere := !canTrust && slices.Contains(ask.Answers, documentAnswerClaim) && d.app.nativeGrants && htmlfileapps.Available()
	if claimHere {
		labels.Always = documentDialogClaimLabel
	} else if !canTrust {
		labels.Always = ""
	}
	refuse := documentAnswerDeny
	if ask.Kind == appcore.RequestTeamDocument {
		title = fmt.Sprintf(teamCodeDialogTitle, filepath.Base(ask.Document))
		message = fmt.Sprintf(teamCodeDialogMessage, ask.Folder)
		labels = platform.ConfirmLabels{Allow: documentDialogAllowLabel, Deny: documentDialogDenyLabel}
		refuse = helperAnswerDeny
	}
	show := d.app.rt.confirmDocument
	if show == nil {
		show = func(title, message string, labels platform.ConfirmLabels) (platform.ConfirmChoice, error) {
			return d.app.dialogs().confirm(title, message, labels)
		}
	}
	choice, err := show(title, message, labels)
	if err != nil {
		return confirm.Reply{ID: ask.ID, Choice: closeChoice}, err
	}
	switch choice {
	case platform.ConfirmDeny:
		return confirm.Reply{ID: ask.ID, Choice: refuse}, nil
	case platform.ConfirmAllowAlways:
		if claimHere {
			return confirm.Reply{ID: ask.ID, Choice: documentAnswerClaim}, nil
		}
		if !canTrust {
			return confirm.Reply{ID: ask.ID, Choice: helperAnswerAllowDocument}, nil
		}
		return confirm.Reply{ID: ask.ID, Choice: documentAnswerTrust}, nil
	case platform.ConfirmAllowOnce:
		return confirm.Reply{ID: ask.ID, Choice: helperAnswerAllowDocument}, nil
	}
	return confirm.Reply{ID: ask.ID, Choice: closeChoice}, nil
}

func (documentDialog) Close(string) {}

// unknownDocumentMessage is the warning's body as short lines: why Hyperclay Desktop
// cannot vouch for the file, what allowing it lets the page do, and how long
// the answer holds. The two things the page could do are item lines: icon rows
// in the Windows dialog, bullets in the macOS and Linux ones.
func unknownDocumentMessage(reason, folder string) string {
	lines := []string{}
	if why := unknownDocumentReason(reason); why != "" {
		lines = append(lines, why, "")
	}
	lines = append(lines,
		documentDialogLead,
		platform.Item(platform.IconFolder, documentDialogFolder+" "+folder),
		platform.Item(platform.IconGlobe, documentDialogNet),
		"",
		documentDialogHolds,
	)
	return strings.Join(lines, "\n")
}

// unknownDocumentReason is the line that says why Hyperclay Desktop cannot vouch for
// the file, the same line the Mac app and the dashboard show.
func unknownDocumentReason(reason string) string {
	switch reason {
	case tier.ReasonDownloaded:
		return "This file was downloaded from the internet."
	case tier.ReasonBrokenSignature:
		return "This file's signature does not match its code."
	default:
		return "Hyperclay Desktop has no record of where this file came from."
	}
}

// scopeOf is what a program decision about document is stored and read as. The
// folder identity is the one the identity pin uses, so a team folder is still
// found after it is renamed, moved, or reached through another spelling.
func (a *app) scopeOf(document string) config.Scope {
	return a.rt.cfg.ScopeOf(document, platform.DirIdentity)
}
