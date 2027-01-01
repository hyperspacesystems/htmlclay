package appwindow

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/panphora/htmlclay/internal/appwindow/winapi"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
)

const (
	// QuestionButtonDelay is how long grant, install and script-fix buttons stay
	// disabled after a question appears, changes revision, or regains focus.
	QuestionButtonDelay = 700 * time.Millisecond

	exitFullscreenScript = `if (document.fullscreenElement && typeof document.exitFullscreen === "function") { try { await document.exitFullscreen(); } catch (e) {} } return true;`
)

// IsGrantAnswer reports whether answer grants, installs or modifies something
// and must wait for QuestionButtonDelay. Refusals work immediately.
func IsGrantAnswer(answer string) bool {
	switch answer {
	case "", "deny", "deny-document", "never":
		return false
	default:
		return true
	}
}

var macKeyNames = map[string]string{
	"↩": "Return",
	"⎋": "Escape",
	"↑": "Up",
	"↓": "Down",
	"←": "Left",
	"→": "Right",
}

// FormatShortcutScope words a Mac-symbol grant scope (such as "⇧⌘J") as
// "Ctrl+Shift+J" on Windows and Linux, keeping Mac symbols on macOS.
func FormatShortcutScope(scope, goos string) string {
	if goos == "darwin" || scope == "" {
		return scope
	}
	rest := scope
	var ctrl, alt, shift bool
	for len(rest) > 0 {
		switch {
		case strings.HasPrefix(rest, "⌃"):
			ctrl, rest = true, strings.TrimPrefix(rest, "⌃")
		case strings.HasPrefix(rest, "⌘"):
			ctrl, rest = true, strings.TrimPrefix(rest, "⌘")
		case strings.HasPrefix(rest, "⌥"):
			alt, rest = true, strings.TrimPrefix(rest, "⌥")
		case strings.HasPrefix(rest, "⇧"):
			shift, rest = true, strings.TrimPrefix(rest, "⇧")
		default:
			goto done
		}
	}
done:
	if !ctrl && !alt && !shift {
		return scope
	}
	var parts []string
	if ctrl {
		parts = append(parts, "Ctrl")
	}
	if alt {
		parts = append(parts, "Alt")
	}
	if shift {
		parts = append(parts, "Shift")
	}
	if named, ok := macKeyNames[rest]; ok {
		parts = append(parts, named)
	} else if rest != "" {
		parts = append(parts, rest)
	}
	return strings.Join(parts, "+")
}

// cleanQuestionText strips control characters and Unicode bidi overrides so an
// app's title, command line or path cannot spoof or reorder dialog prose.
// hiddenRune reports characters page text could use to disguise a question:
// control characters, line and paragraph separators, bidi overrides, isolates
// and marks, and zero-width characters.
func hiddenRune(r rune) bool {
	return htmlfileapps.HiddenRune(r)
}

func cleanQuestionText(raw string, maxRunes int) string {
	var b strings.Builder
	count := 0
	for _, r := range raw {
		if hiddenRune(r) {
			if r == '\n' || r == '\t' || r == 0x2028 || r == 0x2029 {
				r = ' '
			} else {
				continue
			}
		}
		if maxRunes > 0 && count >= maxRunes {
			b.WriteRune('…')
			break
		}
		b.WriteRune(r)
		count++
	}
	return strings.TrimSpace(b.String())
}

func cleanDiffLines(lines []string) []string {
	if len(lines) == 0 {
		return nil
	}
	out := make([]string, len(lines))
	for i, line := range lines {
		var b strings.Builder
		for _, r := range line {
			if r == '\t' {
				b.WriteString("    ")
				continue
			}
			if hiddenRune(r) {
				continue
			}
			b.WriteRune(r)
		}
		out[i] = b.String()
	}
	return out
}

func questionComputer(goos string, possessive bool) string {
	switch goos {
	case "darwin":
		if possessive {
			return "your Mac"
		}
		return "this Mac"
	case "windows":
		if possessive {
			return "your PC"
		}
		return "this PC"
	default:
		if possessive {
			return "your computer"
		}
		return "this computer"
	}
}

func questionPowerPhrase(power string) string {
	switch power {
	case "files", "files-keep":
		return "picked folders and files"
	case "ai":
		return "Ask AI"
	case "ai-hourly":
		return "asking AI more than 60 times an hour"
	case "full-access":
		return "full access to commands and files"
	case htmlfileapps.PowerCommand:
		return "the exact commands you allowed"
	case "notifications":
		return "notifications"
	case "clipboard":
		return "writing to the clipboard"
	case "clipboard-read":
		return "reading the clipboard"
	case "shortcuts":
		return "global keyboard shortcuts"
	case "menu-bar":
		return "system tray and background running"
	case "always-on-top":
		return "staying above other windows"
	default:
		return cleanQuestionText(power, 80)
	}
}

func questionOriginLine(origin, goos string) string {
	switch origin {
	case "mine":
		return fmt.Sprintf("Made on %s.", questionComputer(goos, false))
	case "ecosystem", "verified":
		return "Signed by Hyperclay Desktop."
	case "team":
		return "From a shared folder."
	case "unknown":
		return fmt.Sprintf("From outside %s.", questionComputer(goos, false))
	default:
		return ""
	}
}

func questionFileBase(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	clean := strings.ReplaceAll(path, "\\", "/")
	base := filepath.Base(clean)
	if base == "." || base == "/" {
		return cleanQuestionText(path, 120)
	}
	return cleanQuestionText(base, 120)
}

func questionFixLine(fix htmlfileapps.ScriptFix) string {
	src := cleanQuestionText(fix.Src, 200)
	switch fix.Action {
	case "pin":
		return fmt.Sprintf("%s: will be pinned with its hash.", src)
	case "copy":
		return fmt.Sprintf("%s: will be copied into the HTML file.", src)
	case "cannot":
		switch fix.Why {
		case "http":
			return fmt.Sprintf("%s: can't fix here because its address isn't https.", src)
		case "deferred":
			return fmt.Sprintf("%s: can't fix here because it loads with async, defer or module from a site that blocks hash checks.", src)
		case "unreadable":
			return fmt.Sprintf("%s: can't fix here because Hyperclay Desktop couldn't download or read this script.", src)
		case "too-large":
			return fmt.Sprintf("%s: can't fix here because it is larger than 5 MB.", src)
		case "markup":
			return fmt.Sprintf("%s: can't fix here because it isn't a plain script tag.", src)
		case "too-many":
			return fmt.Sprintf("%s: can't fix here because there are more than 20 unpinned scripts.", src)
		case "not-yours":
			return fmt.Sprintf("%s: can't fix here because this isn't your HTML file.", src)
		default:
			return fmt.Sprintf("%s: can't fix this script automatically.", src)
		}
	default:
		return src
	}
}

func questionFullAccessAction(action, target string) string {
	act := cleanQuestionText(action, 240)
	tgt := cleanQuestionText(target, 240)
	if tgt != "" {
		switch act {
		case "read":
			return fmt.Sprintf("It's trying to read: %s", tgt)
		case "write":
			return fmt.Sprintf("It's trying to write: %s", tgt)
		case "list":
			return fmt.Sprintf("It's trying to list: %s", tgt)
		case "stat":
			return fmt.Sprintf("It's trying to look at: %s", tgt)
		case "mkdir":
			return fmt.Sprintf("It's trying to make a folder: %s", tgt)
		case "remove":
			return fmt.Sprintf("It's trying to move to the Trash: %s", tgt)
		default:
			return fmt.Sprintf("It's trying to use: %s", tgt)
		}
	}
	if act != "" {
		return fmt.Sprintf("It's trying to run: %s", act)
	}
	return ""
}

func questionCodeCounts(c *htmlfileapps.Change) string {
	if c == nil {
		return ""
	}
	var parts []string
	if c.Scripts > 0 {
		if c.Scripts == 1 {
			parts = append(parts, "1 script")
		} else {
			parts = append(parts, fmt.Sprintf("%d scripts", c.Scripts))
		}
	}
	if c.Handlers > 0 {
		if c.Handlers == 1 {
			parts = append(parts, "1 event handler")
		} else {
			parts = append(parts, fmt.Sprintf("%d event handlers", c.Handlers))
		}
	}
	if c.Other > 0 {
		if c.Other == 1 {
			parts = append(parts, "1 other code part")
		} else {
			parts = append(parts, fmt.Sprintf("%d other code parts", c.Other))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "Changed: " + strings.Join(parts, ", ") + "."
}

func mapPowerPhrases(powers []string) string {
	out := make([]string, 0, len(powers))
	for _, p := range powers {
		if w := questionPowerPhrase(p); w != "" {
			out = append(out, w)
		}
	}
	return strings.Join(out, ", ")
}

// returnRefuses is whether Return presses the cautious answer: only on the
// questions where a wrong yes is hard to undo (full access, changed code,
// unpinned outside code, claiming a file). Elsewhere Return presses nothing, so
// a person who presses it right after their own click does not refuse what
// they just asked for (David, 2026-12-02).
func returnRefuses(kind string) bool {
	switch kind {
	case "appFullAccess", "appCodeChange", "appUnpinned", "claimDocument":
		return true
	}
	return false
}

// BuildQuestion builds one finished native Question from the host's wire
// Question, so Windows and Ubuntu dialogs only draw fields and never build
// wording of their own.
func BuildQuestion(q htmlfileapps.Question, goos string, position, total int) winapi.Question {
	app := cleanQuestionText(q.AppName, 120)
	doc := questionFileBase(q.Document)
	if app == "" {
		if doc != "" {
			app = doc
		} else {
			app = "this HTML file app"
		}
	}

	out := winapi.Question{
		ID:          q.ID,
		Revision:    q.Revision,
		WindowTitle: "Hyperclay Desktop",
	}
	if total > 1 && position >= 1 {
		out.Counter = fmt.Sprintf("%d of %d", position, total)
	}

	addLine := func(s string) {
		if s != "" {
			out.Lines = append(out.Lines, s)
		}
	}
	addLoads := func(hosts []string) {
		cleaned := cleanQuestionHosts(hosts)
		if len(cleaned) == 1 {
			addLine(fmt.Sprintf("This app runs code from an outside site that would get the same access: %s.", cleaned[0]))
		} else if len(cleaned) > 1 {
			addLine(fmt.Sprintf("This app runs code from outside sites that would get the same access: %s.", strings.Join(cleaned, ", ")))
		}
	}

	thisPC := questionComputer(goos, false)
	yourPC := questionComputer(goos, true)

	switch q.Kind {
	case "appPower":
		target := cleanQuestionText(q.Target, 200)
		switch q.Power {
		case "ai":
			out.Title = fmt.Sprintf("Let %s use Ask AI?", app)
			addLine("Ask AI runs your AI agent and uses your AI plan. You can turn this off in Settings › Apps.")
		case "ai-hourly":
			out.Title = fmt.Sprintf("%s has asked AI 60 times in the last hour. Let it keep asking today?", app)
			addLine("Each Ask AI request runs your AI agent and uses your AI plan. Keep Asking Today lifts the hourly limit for this app until midnight.")
		case "shortcuts":
			shortcut := FormatShortcutScope(target, goos)
			out.Title = fmt.Sprintf("Let %s use the shortcut %s?", app, shortcut)
			addLine(fmt.Sprintf("Pressing %s triggers %s even when another app is in front. You can remove it in Settings › Apps.", shortcut, app))
		case "clipboard-read":
			out.Title = fmt.Sprintf("Let %s read the clipboard?", app)
			addLine(fmt.Sprintf("%s can read the clipboard on %s while it runs, including copied passwords. You can turn this off in Settings › Apps.", app, yourPC))
		case "clipboard":
			out.Title = fmt.Sprintf("Let %s copy to the clipboard?", app)
			addLine(fmt.Sprintf("%s can copy text to the clipboard on %s without reading what is there now. You can turn this off in Settings › Apps.", app, yourPC))
		case "notifications":
			out.Title = fmt.Sprintf("Let %s show notifications?", app)
			addLine(fmt.Sprintf("%s can show alerts on %s while it runs. You can turn this off in Settings › Apps.", app, thisPC))
		case "menu-bar":
			out.Title = fmt.Sprintf("Let %s add an item to the system tray?", app)
			if q.Action == "keep-running" {
				addLine(fmt.Sprintf("%s will show its own menu in the system tray and keep running when you close its window. Quit it there or turn this off in Settings › Apps.", app))
			} else {
				addLine(fmt.Sprintf("%s will show its own menu in the system tray while its window is open. You can turn this off in Settings › Apps.", app))
			}
		case "always-on-top":
			out.Title = fmt.Sprintf("Let %s stay on top of other windows?", app)
			addLine(fmt.Sprintf("%s will float above other windows even when you switch apps. You can turn this off in Settings › Apps.", app))
		default:
			if target != "" {
				out.Title = fmt.Sprintf("Let %s keep using %s?", app, target)
				addLine(fmt.Sprintf("Next time you open %s, it can use %s without asking. You can remove this in Settings › Apps.", app, target))
			} else {
				out.Title = fmt.Sprintf("Let %s use %s?", app, questionPowerPhrase(q.Power))
			}
		}
		addLoads(q.Loads)

	case "appCodeChange":
		out.Title = fmt.Sprintf("The code in %s changed since you last allowed it. Keep its access?", app)
		if ch := q.CodeChange; ch != nil {
			addLine(questionCodeCounts(ch))
			if len(ch.Added) > 0 {
				addLine(fmt.Sprintf("It now also asks for: %s.", mapPowerPhrases(ch.Added)))
			}
			if len(ch.Removed) > 0 {
				addLine(fmt.Sprintf("It no longer asks for: %s.", mapPowerPhrases(ch.Removed)))
			}
			if ch.ValuesOnly {
				addLine("Only values inside event handlers changed, which usually means the app keeps its data in its code.")
			}
			if len(ch.Held) > 0 {
				addLine(fmt.Sprintf("This answer covers: %s.", mapPowerPhrases(ch.Held)))
			}
			addLoads(q.Loads)
			if len(ch.Diff) > 0 {
				out.ShowChanges = "Show what changed"
				out.HideChanges = "Hide changes"
				out.Changes = cleanDiffLines(ch.Diff)
			}
			if ch.DiffCut {
				addLine("Showing only the first 400 changed lines.")
			}
			if ch.NoBefore {
				addLine("Hyperclay Desktop has no saved copy of the version you last allowed, so only permission changes are shown.")
			}
		} else {
			addLoads(q.Loads)
		}
		if sites := cleanQuestionHosts(q.Addresses); len(sites) > 0 {
			addLine("The new code also reaches: " + strings.Join(sites, ", "))
		}
		if q.Typed {
			addLine(fmt.Sprintf("This HTML file wasn't made on %s, so its updated code needs I UNDERSTAND again to keep full access.", thisPC))
		}

	case "appFullAccess":
		out.Title = fmt.Sprintf("Allow %s to run commands and change files on %s?", app, thisPC)
		addLine(questionFullAccessAction(q.Action, q.Target))
		addLine(questionOriginLine(q.Origin, goos))
		if q.Typed && q.Origin == "mine" {
			// A file the person claimed ("I made this"): no "wasn't made here".
			addLine(fmt.Sprintf("Full access lets %s run any command and read, change or delete any file you can reach.", app))
			addLine(fmt.Sprintf("A command can also make changes on %s that stay after the app stops, and can change Hyperclay Desktop's own settings.", yourPC))
		} else if q.Typed {
			addLine(fmt.Sprintf("%s wasn't made on %s. Full access lets it run any command and read, change or delete any file you can reach.", app, thisPC))
			addLine(fmt.Sprintf("A command can also make changes on %s that stay after the app stops, and can change Hyperclay Desktop's own settings.", yourPC))
		}
		addLoads(q.Loads)
		if q.CodeChange != nil && len(q.CodeChange.Diff) > 0 {
			out.ShowChanges = "Show code"
			out.HideChanges = "Hide code"
			out.Changes = cleanDiffLines(q.CodeChange.Diff)
		} else {
			addLine("Hyperclay Desktop couldn't show the code for this version of the HTML file.")
		}

	case "runCommand":
		out.Title = fmt.Sprintf("Let %s run %s?", app, cleanQuestionText(q.Target, 120))
		addLine(cleanQuestionText(q.Action, questionCommandRunes))
		if q.Typed {
			addLine(fmt.Sprintf("%s wasn't made on %s.", app, thisPC))
		}
		if dir := cleanQuestionText(q.Dir, questionCommandRunes); dir != "" {
			addLine(fmt.Sprintf("The program starts in %s.", dir))
		}
		addLine("This HTML file can run this exact command any time it is open and send any text to the program. Hyperclay Desktop does not limit what the program does.")
		addLine("You can change this anytime in Settings › Apps.")

	case "appUnpinned":
		canFix := slices.Contains(q.Answers, "fix-scripts")
		if q.Origin == "mine" {
			if canFix {
				out.Title = fmt.Sprintf("%s can't have full access yet because this HTML file loads outside scripts without a fixed hash.", app)
				addLine("Hyperclay Desktop can update your HTML file now and keep the previous version in history.")
			} else {
				out.Title = fmt.Sprintf("%s can't have full access yet because this HTML file loads outside scripts without a fixed hash.", app)
				addLine("Update the scripts listed below in your HTML file, then try again.")
			}
		} else {
			out.Title = fmt.Sprintf("%s can't have full access because this HTML file loads outside scripts without a fixed hash.", app)
			addLine("Ask the author to pin each script with a hash or copy it into the HTML file.")
		}
		for _, fix := range q.Fixes {
			addLine(questionFixLine(fix))
			if fix.NoVersion {
				addLine("If this script changes later, it will stop loading until you pin it again.")
			}
		}

	case "claimDocument":
		target := doc
		if target == "" {
			target = app
		}
		out.Title = fmt.Sprintf("Treat %s as an HTML file you made?", target)
		addLine("Hyperclay Desktop stops warning about this HTML file, and an app installed from it runs as your own. Only this file counts as yours, not other copies of it.")
		addLine("Do not choose this if you did not write this HTML file and do not trust where it came from.")
		if q.CodeChange != nil && len(q.CodeChange.Diff) > 0 {
			out.ShowChanges = "Show code"
			out.HideChanges = "Hide code"
			out.Changes = cleanDiffLines(q.CodeChange.Diff)
		}

	case "installApp":
		out.Title = fmt.Sprintf("Install %s as an app?", app)
		if doc != "" {
			addLine(fmt.Sprintf("It opens in its own window and saves back into %s.", doc))
		}
		addLine(questionOriginLine(q.Origin, goos))
		if len(q.MayAskFor) > 0 {
			addLine(fmt.Sprintf("This app may ask for: %s.", mapPowerPhrases(q.MayAskFor)))
			addLine("Installing grants none of these yet. The app asks the first time it needs one.")
		}

	default:
		out.Title = fmt.Sprintf("Allow %s?", app)
	}

	if q.Typed {
		out.TypedPrompt = "Type I UNDERSTAND to confirm"
		out.TypedPhrase = confirm.TypedPhrase
	}

	out.Buttons = buildQuestionButtons(q)
	out.ReturnCancels = returnRefuses(q.Kind)
	out.DefaultFocus = -1
	for i, b := range out.Buttons {
		if b.Role == winapi.QuestionRefuse && out.CancelAnswer == "" {
			out.CancelAnswer = b.Answer
			out.DefaultFocus = i
		}
	}
	return out
}

// questionCommandRunes fits the longest command line Hyperclay Desktop asks about alone,
// so the question always shows all of what an answer covers.
const questionCommandRunes = 1000

// questionHostRunes fits any origin a browser can reach (a 253-character host
// name, its scheme and port), so a question never cuts off the part of a site
// that says who owns it.
const questionHostRunes = 300

// cleanQuestionHosts cleans each site an app's code loads from or reaches,
// dropping any that clean to nothing.
func cleanQuestionHosts(hosts []string) []string {
	cleaned := make([]string, 0, len(hosts))
	for _, h := range hosts {
		if c := cleanQuestionText(h, questionHostRunes); c != "" {
			cleaned = append(cleaned, c)
		}
	}
	return cleaned
}

func buildQuestionButtons(q htmlfileapps.Question) []winapi.QuestionButton {
	answers := slices.Clone(q.Answers)
	if len(answers) == 0 {
		answers = []string{"deny"}
	}
	// The way on to full access stands apart from the answers, at the far end
	// from the Allow button.
	if i := slices.Index(answers, "any-command"); i > 0 {
		answers = slices.Insert(slices.Delete(answers, i, i+1), 0, "any-command")
	}
	var out []winapi.QuestionButton
	for _, ans := range answers {
		if ans == "allow-follow" {
			continue
		}
		role := winapi.QuestionSecondary
		switch ans {
		case "deny", "deny-document":
			role = winapi.QuestionRefuse
		case "allow", "allow-file", "fix-scripts", "install":
			role = winapi.QuestionPrimary
		}
		delayed := IsGrantAnswer(ans)
		needsTyped := q.Typed && (ans == "allow" || ans == "allow-file")
		out = append(out, winapi.QuestionButton{
			Answer:     ans,
			Label:      questionButtonLabel(ans, q),
			Role:       role,
			Delayed:    delayed,
			NeedsTyped: needsTyped,
			Enabled:    !delayed && !needsTyped,
		})
	}
	return out
}

func questionButtonLabel(answer string, q htmlfileapps.Question) string {
	switch q.Kind {
	case "appFullAccess":
		switch answer {
		case "deny":
			if q.Typed {
				return "Keep Limited"
			}
			return "Not Now"
		case "never":
			return "Never for This App"
		case "allow":
			return "Allow Full Access"
		}
	case "runCommand":
		switch answer {
		case "deny":
			return "Not Now"
		case "never":
			return "Never for This Command"
		case "allow-file":
			return "Allow This HTML File"
		case "any-command":
			return "Allow any command instead…"
		}
	case "appUnpinned":
		switch answer {
		case "deny":
			if slices.Contains(q.Answers, "fix-scripts") {
				return "Not Now"
			}
			return "OK"
		case "fix-scripts":
			for _, f := range q.Fixes {
				if f.Action == "copy" {
					return "Copy Into File"
				}
			}
			return "Pin These Scripts"
		}
	case "appPower", "appCodeChange":
		switch answer {
		case "deny":
			return "Not Now"
		case "never":
			if q.Kind == "appPower" {
				return "Never for This App"
			}
			return cleanQuestionText(answer, 40)
		case "allow":
			if q.Kind == "appPower" && q.Power == "ai-hourly" {
				return "Keep Asking Today"
			}
			return "Allow"
		}
	case "claimDocument":
		switch answer {
		case "deny":
			return "Not Now"
		case "allow":
			return "This File Is Mine"
		}
	case "installApp":
		switch answer {
		case "deny":
			return "Cancel"
		case "install":
			return "Install"
		case "installMine":
			return "I made this"
		}
	}
	switch answer {
	case "deny", "deny-document":
		return "Don't Allow"
	case "never":
		return "Never for This App"
	case "allow":
		return "Allow"
	default:
		return cleanQuestionText(answer, 40)
	}
}

// QuestionState drives one displayed Question's 0.7s grant-arming delay, typed
// phrase check, and Return-key safety rule in pure Go without a display.
type QuestionState struct {
	q     winapi.Question
	armed bool
	gen   uint64
	typed string
	// away is set while the dialog is not the active window: grant buttons stay
	// disabled, so a click meant for another program cannot land on Allow.
	away bool
}

// NewQuestionState builds a disarmed state for q: refusals are enabled at once
// and grant buttons wait for Arm(Gen()) and any required typed phrase.
func NewQuestionState(q winapi.Question) *QuestionState {
	s := &QuestionState{q: q, gen: 1}
	s.syncButtons()
	return s
}

// Gen is the active arming generation.
func (s *QuestionState) Gen() uint64 { return s.gen }

// Question returns a copy of the current Question with up-to-date button states.
func (s *QuestionState) Question() winapi.Question {
	q := s.q
	q.Changes = slices.Clone(s.q.Changes)
	q.Lines = slices.Clone(s.q.Lines)
	q.Buttons = slices.Clone(s.q.Buttons)
	return q
}

// Buttons returns a copy of the buttons with their current Enabled flags.
func (s *QuestionState) Buttons() []winapi.QuestionButton {
	return slices.Clone(s.q.Buttons)
}

// Disarm disables delayed grant buttons and bumps the generation, invalidating
// any earlier arming timer.
func (s *QuestionState) Disarm() uint64 {
	s.gen++
	s.armed = false
	s.syncButtons()
	return s.gen
}

// Arm marks delayed buttons ready when gen matches the current generation. A
// timer from an older question, revision or focus cycle does nothing.
func (s *QuestionState) Arm(gen uint64) bool {
	if gen != s.gen || s.armed {
		return false
	}
	s.armed = true
	s.syncButtons()
	return true
}

// SetTyped records the current text in the confirmation field and reports
// whether any button's enabled state changed.
func (s *QuestionState) SetTyped(text string) bool {
	s.typed = text
	return s.syncButtons()
}

func (s *QuestionState) syncButtons() bool {
	changed := false
	for i := range s.q.Buttons {
		b := &s.q.Buttons[i]
		enabled := (!b.Delayed || s.armed) && (!b.NeedsTyped || confirm.PhraseOK(s.typed))
		if b.Enabled != enabled {
			b.Enabled = enabled
			changed = true
		}
	}
	return changed
}

// CanSubmit checks whether answer may be sent right now and returns the text to
// accompany it. Refusal and Never buttons always send an empty text so partial
// typing in the phrase box never causes the host to reject a refusal.
func (s *QuestionState) CanSubmit(answer string) (text string, ok bool) {
	for _, b := range s.q.Buttons {
		if b.Answer != answer {
			continue
		}
		if !b.Enabled {
			return "", false
		}
		if b.NeedsTyped {
			return s.typed, true
		}
		return "", true
	}
	return "", false
}

// PressReturn decides what pressing Return (Enter) does for the focused control
// kind ("expander", "entry", "changes", or anything else). Return never grants:
// on the changes toggle it flips the disclosure, inside text controls it is
// consumed without submitting, and everywhere else (including when focus was
// moved onto Allow) it triggers CancelAnswer on a dangerous question and does
// nothing on the others.
func (s *QuestionState) PressReturn(focus string) (answer string, toggleChanges, consume bool) {
	switch focus {
	case "expander":
		if len(s.q.Changes) > 0 {
			return "", true, true
		}
		return "", false, true
	case "entry", "changes":
		return "", false, true
	default:
		if s.q.ReturnCancels && s.q.CancelAnswer != "" {
			if _, ok := s.CanSubmit(s.q.CancelAnswer); ok {
				return s.q.CancelAnswer, false, true
			}
		}
		return "", false, true
	}
}

// questionQueue manages open questions on one app window: showing the head in
// the driver, queueing later questions behind it, re-arming on revision or
// focus changes, and closing when settled elsewhere.
type questionQueue struct {
	items      []htmlfileapps.Question
	state      *QuestionState
	stopTimer  func()
	noDialogs  bool
	presenting bool
}

func (w *window) heardQuestion(raw json.RawMessage) {
	var q htmlfileapps.Question
	if len(raw) == 0 || json.Unmarshal(raw, &q) != nil || q.ID == "" {
		return
	}
	if w.questions.noDialogs || w.d.Lacks("questions") {
		w.questions.noDialogs = true
		w.send(htmlfileapps.Frame{Type: "questions", OK: false})
		return
	}
	for i, existing := range w.questions.items {
		if existing.ID != q.ID {
			continue
		}
		prev := existing
		w.questions.items[i] = q
		if i == 0 {
			if prev.Revision != q.Revision {
				w.presentHeadQuestion()
			} else if q.Attention > prev.Attention {
				w.raiseForQuestion()
				w.rearmHeadQuestion()
			}
		}
		return
	}
	wasEmpty := len(w.questions.items) == 0
	w.questions.items = append(w.questions.items, q)
	if wasEmpty {
		w.presentHeadQuestion()
	} else if len(w.questions.items) == 2 {
		// Update the counter on the active question without resetting typed text,
		// while re-arming the button delay because the window content changed.
		w.presentHeadQuestion()
	}
}

func (w *window) heardQuestionClose(id string) {
	if id == "" || len(w.questions.items) == 0 {
		return
	}
	if w.questions.items[0].ID == id {
		w.questions.stopArmTimer()
		w.questions.items = w.questions.items[1:]
		w.questions.state = nil
		if len(w.questions.items) == 0 {
			w.questions.presenting = false
			w.d.CloseQuestion()
			return
		}
		w.presentHeadQuestion()
		return
	}
	for i := 1; i < len(w.questions.items); i++ {
		if w.questions.items[i].ID == id {
			w.questions.items = append(w.questions.items[:i], w.questions.items[i+1:]...)
			if len(w.questions.items) == 1 {
				w.presentHeadQuestion()
			}
			return
		}
	}
}

func (w *window) raiseForQuestion() {
	if w.b.powers.hiddenInMenuBar || !w.d.Visible() {
		w.showWindow("")
	}
	if w.state == stateOpen && w.d.URL() != "" {
		w.d.Eval(exitFullscreenScript, func(string, error) {})
	}
}

func (w *window) presentHeadQuestion() {
	if len(w.questions.items) == 0 {
		return
	}
	w.questions.stopArmTimer()
	head := w.questions.items[0]
	if head.AppName == "" {
		head.AppName = w.name
	}
	built := BuildQuestion(head, w.goos, 1, len(w.questions.items))
	state := NewQuestionState(built)
	if prev := w.questions.state; prev != nil && prev.q.ID == head.ID && prev.q.Revision == head.Revision && prev.typed != "" {
		state.SetTyped(prev.typed)
	}
	w.questions.state = state
	w.raiseForQuestion()

	gen := state.Gen()
	ok := w.d.ShowQuestion(
		state.Question(),
		func(text string) {
			if w.questions.state != state {
				return
			}
			if state.SetTyped(text) {
				w.d.SetQuestionButtons(state.Buttons())
			}
		},
		func(active bool) {
			if w.questions.state != state {
				return
			}
			if active {
				w.rearmHeadQuestion()
			} else {
				w.disarmHeadQuestion()
			}
		},
		func(choice, _ string) {
			if w.questions.state != state || len(w.questions.items) == 0 || w.questions.items[0].ID != head.ID {
				return
			}
			text, allowed := state.CanSubmit(choice)
			if !allowed {
				return
			}
			w.questions.stopArmTimer()
			w.questions.items = w.questions.items[1:]
			w.questions.state = nil
			if len(w.questions.items) == 0 {
				w.questions.presenting = false
				w.d.CloseQuestion()
			} else {
				w.presentHeadQuestion()
			}
			payload, err := json.Marshal(htmlfileapps.QuestionAnswer{
				Revision: head.Revision,
				Answer:   choice,
				Text:     text,
			})
			if err == nil {
				w.send(htmlfileapps.Frame{Type: "answer", ID: head.ID, Data: payload})
			}
		},
	)
	if !ok {
		w.questions.noDialogs = true
		w.questions.items = nil
		w.questions.state = nil
		w.questions.presenting = false
		w.send(htmlfileapps.Frame{Type: "questions", OK: false})
		return
	}
	w.questions.presenting = true
	if !state.away {
		w.scheduleQuestionArm(state, gen)
	}
}

func (w *window) rearmHeadQuestion() {
	state := w.questions.state
	if state == nil {
		return
	}
	state.away = false
	w.questions.stopArmTimer()
	gen := state.Disarm()
	w.d.SetQuestionButtons(state.Buttons())
	w.scheduleQuestionArm(state, gen)
}

// disarmHeadQuestion disables the grant buttons while the dialog is not the
// active window; they arm again 0.7 s after it becomes active.
func (w *window) disarmHeadQuestion() {
	state := w.questions.state
	if state == nil {
		return
	}
	state.away = true
	w.questions.stopArmTimer()
	state.Disarm()
	w.d.SetQuestionButtons(state.Buttons())
}

func (w *window) scheduleQuestionArm(state *QuestionState, gen uint64) {
	w.questions.stopTimer = w.d.After(QuestionButtonDelay, func() {
		if w.questions.state != state {
			return
		}
		w.questions.stopTimer = nil
		if state.Arm(gen) {
			w.d.SetQuestionButtons(state.Buttons())
		}
	})
}

func (q *questionQueue) stopArmTimer() {
	if q.stopTimer != nil {
		stop := q.stopTimer
		q.stopTimer = nil
		stop()
	}
}

func (w *window) closeAllQuestions() {
	w.questions.stopArmTimer()
	had := w.questions.presenting || len(w.questions.items) > 0
	w.questions.items = nil
	w.questions.state = nil
	w.questions.presenting = false
	if had {
		w.d.CloseQuestion()
	}
}
