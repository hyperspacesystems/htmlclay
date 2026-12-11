package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/panphora/htmlclay/internal/appcore"
	"github.com/panphora/htmlclay/internal/confirm"
	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/pagecall"
	"github.com/panphora/htmlclay/internal/pagegate"
	"github.com/panphora/htmlclay/internal/session"
	"github.com/panphora/htmlclay/internal/svcgrants"
	"github.com/panphora/htmlclay/internal/svcrun"
)

const (
	// serviceArgsLimit is how big a service call's arguments may be.
	serviceArgsLimit = 4 << 20
	// serviceCallsPerTab is how many calls one page may have running at once.
	serviceCallsPerTab = 4
	// serviceCallsPerMinute is how many calls one page may start a minute.
	serviceCallsPerMinute = 60
	// serviceResultKeep is how long a finished call's result waits for its tab.
	serviceResultKeep = 5 * time.Minute
	// serviceQuietFor is how long a page stays quiet after a dismissed service
	// caller question.
	serviceQuietFor = time.Minute
)

const (
	serviceNeverText            = "This page may never call this service. Remove the answer in Settings › Apps to ask again."
	serviceFullAccessSystemCopy = "This service has full access to run commands and change files on this Mac."
	serviceFolderPrefix         = "folder:"
	serviceFilePrefix           = "file:"
	serviceAppPrefix            = "app:"
)

// pageServices brokers the calls pages in browser tabs make to installed
// headless services: which caller the person allowed, the prompt for one that
// has not been answered, the calls in flight, and the one event stream each tab
// reads its progress from.
type pageServices struct {
	a      *app
	grants *svcgrants.Store

	mu      sync.Mutex
	calls   map[string]*svcTabCall       // by pageServiceKey, live and recently ended
	subs    map[string]map[*pageSub]bool // by canonical page path
	asking  map[string]chan struct{}     // one question per service and caller at a time
	quiet   map[string]time.Time         // a minute of quiet after a dismissed question
	rates   map[string][]time.Time       // call start times in the last minute
	closing bool
	done    chan struct{}  // closed at quit, which ends every event stream
	live    sync.WaitGroup // one per call still running
}

// svcTabCall is one service call a page started.
type svcTabCall struct {
	id, page, serviceID, serviceName, op string
	started                              time.Time
	cancel                               context.CancelFunc
	ended                                bool
	endedAt                              time.Time
	ok                                   bool
	value                                json.RawMessage
	code, message                        string
}

func pageServiceKey(page, id string) string { return page + "\x00" + id }

// serviceGrants is the app's service caller answers, made on first use.
func (a *app) serviceGrants() *svcgrants.Store {
	a.servicesOnce.Do(func() {
		a.services = &pageServices{a: a, grants: svcgrants.Open(a.rt.configDir),
			calls: map[string]*svcTabCall{}, subs: map[string]map[*pageSub]bool{},
			asking: map[string]chan struct{}{}, quiet: map[string]time.Time{},
			rates: map[string][]time.Time{}, done: make(chan struct{})}
	})
	return a.services.grants
}

// pageServices is the app's service calls, made on first use.
func (a *app) pageServices() *pageServices {
	a.serviceGrants()
	return a.services
}

// serviceCall is both servers' ServiceCall hook.
func (a *app) serviceCall(ctx context.Context, page pagecall.Ref, body []byte) (int, []byte) {
	defer func() {
		if r := recover(); r != nil {
			a.rt.logger.Printf("Service call: %v", r)
		}
	}()
	return a.pageServices().call(ctx, page, body)
}

// serviceEvents is both servers' ServiceEvents hook.
func (a *app) serviceEvents(ctx context.Context, page pagecall.Ref, send func([]byte) bool) {
	a.pageServices().events(ctx, page, send)
}

// closePageServices ends every service event stream at quit.
func (a *app) closePageServices() { a.pageServices().close() }

// serviceGrantFacts is the service caller answers Settings lists.
func (a *app) serviceGrantFacts() []appcore.ServiceGrant {
	out := []appcore.ServiceGrant{}
	for _, r := range a.serviceGrants().List() {
		out = append(out, appcore.ServiceGrant{ID: r.ID, ServiceID: r.ServiceID, ServiceName: r.ServiceName,
			CallerOrigin: r.CallerOrigin, CallerLabel: r.CallerLabel, Answer: r.Answer, At: r.At})
	}
	return out
}

// svcEvent is one line of a page's service event stream: a call's progress, its
// result, or the stream's own hello and ping.
type svcEvent struct {
	Type    string          `json:"type"` // "hello" | "ping" | "progress" | "result" | "lagged"
	ID      string          `json:"id,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
	OK      *bool           `json:"ok,omitempty"`
	Value   json.RawMessage `json:"value,omitempty"`
	Code    string          `json:"code,omitempty"`
	Message string          `json:"message,omitempty"`
}

func (e svcEvent) line() []byte {
	data, _ := json.Marshal(e)
	return data
}

type serviceCallFrame struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Service   string          `json:"service"`
	Op        string          `json:"op"`
	Args      json.RawMessage `json:"args"`
	TimeoutMs int             `json:"timeoutMs"`
}

type serviceCallID struct {
	ID string `json:"id"`
}

// call is one call from a page's tab: describe, invoke, cancel or result.
func (p *pageServices) call(ctx context.Context, page pagecall.Ref, body []byte) (int, []byte) {
	var f serviceCallFrame
	if json.Unmarshal(body, &f) != nil || !slices.Contains([]string{"describe", "invoke", "cancel", "result"}, f.Type) {
		return http.StatusBadRequest, pageFail("invalid", "")
	}
	path := canonicalPath(page.Path)
	p.dismissFinished(time.Now())
	switch f.Type {
	case "describe":
		return http.StatusOK, p.describe(ctx, page, path, f.Service)
	case "invoke":
		return http.StatusOK, p.invoke(ctx, page, path, f)
	case "cancel":
		id := f.ID
		if id == "" && len(f.Args) > 0 {
			var a serviceCallID
			_ = json.Unmarshal(f.Args, &a)
			id = a.ID
		}
		return http.StatusOK, p.cancelCall(path, id)
	case "result":
		id := f.ID
		if id == "" && len(f.Args) > 0 {
			var a serviceCallID
			_ = json.Unmarshal(f.Args, &a)
			id = a.ID
		}
		return http.StatusOK, p.result(path, id)
	}
	return http.StatusOK, pageFail("invalid", "")
}

// describe answers what an installed service offers, without ever asking the
// person a question: `clay.use("service:<slug>")` must reach this to decide
// whether the page may ask at all.
func (p *pageServices) describe(ctx context.Context, page pagecall.Ref, path, service string) []byte {
	if p.grants.Err() != nil {
		return pageFail("io_error", "")
	}
	_, code, message := p.a.pageGate().Check(ctx, page, pagegate.ServiceProbeNeed())
	if code != "" {
		return pageFail(pageGateCallerCode(code), message)
	}
	rec, spec, reply := p.a.serviceForCall(service)
	if reply != nil {
		return reply
	}
	if row, ok := p.grants.MatchForPath(rec.ID, path); ok && row.Answer == svcgrants.AnswerNever {
		return pageFail("never", "")
	}
	return pageOK(map[string]any{"name": rec.ServiceName, "summary": summaryOf(rec), "ops": sortedOpNames(spec.Ops)})
}

// invoke authorizes the caller, checks the call against the service's
// declaration and starts it, answering with the call's id before it finishes.
func (p *pageServices) invoke(ctx context.Context, page pagecall.Ref, path string, f serviceCallFrame) []byte {
	if p.grants.Err() != nil {
		return pageFail("io_error", "")
	}
	if !pageRunID.MatchString(f.ID) {
		return pageFail("invalid", "")
	}
	if len(f.Args) > serviceArgsLimit {
		return pageFail(svcrun.CodeTooLarge, "")
	}
	res, code, message := p.a.pageGate().Check(ctx, page, pagegate.ServiceCallNeed())
	if code != "" {
		return pageFail(pageGateCallerCode(code), message)
	}
	rec, spec, reply := p.a.serviceForCall(f.Service)
	if reply != nil {
		return reply
	}
	opSpec, ok := spec.Ops[f.Op]
	if !ok {
		return pageFail(svcrun.CodeUnknownOp, "")
	}
	if err := htmlfileapps.ValidateOpArgs(opSpec, f.Args); err != nil {
		return pageFail(svcrun.CodeInvalidArgs, err.Error())
	}
	origins, labels, recursive := p.originsForPage(page, path)
	if reply := p.authorizeCaller(ctx, rec, spec, path, origins, labels, recursive, res.Mark); reply != nil {
		return reply
	}
	if code, message := p.a.pageGate().CheckPinned(ctx, page, path, true, ""); code != "" {
		return pageFail(pageGateCallerCode(code), message)
	}
	var timeout time.Duration
	if f.TimeoutMs > 0 {
		timeout = time.Duration(f.TimeoutMs) * time.Millisecond
		if max := time.Duration(htmlfileapps.MaxServiceOpTimeoutMs) * time.Millisecond; timeout > max {
			timeout = max
		}
	}
	p.mu.Lock()
	if p.closing {
		p.mu.Unlock()
		return pageFail(svcrun.CodeHostStopped, "")
	}
	if _, dup := p.calls[pageServiceKey(path, f.ID)]; dup {
		p.mu.Unlock()
		return pageFail("invalid", "")
	}
	if n := p.runningLocked(path); n >= serviceCallsPerTab {
		p.mu.Unlock()
		return pageFail(svcrun.CodeBusy, "")
	}
	if !p.allowRateLocked(rec.ID, path) {
		p.mu.Unlock()
		return pageFail("rate_limited", "")
	}
	callCtx, cancel := context.WithCancel(context.Background())
	call := &svcTabCall{id: f.ID, page: path, serviceID: rec.ID, serviceName: rec.ServiceName, op: f.Op,
		started: time.Now(), cancel: cancel}
	p.calls[pageServiceKey(path, f.ID)] = call
	p.live.Add(1)
	p.mu.Unlock()
	p.a.logApp(rec.ID, htmlfileapps.Activity{Kind: "service-call", Power: f.Op, Root: filepath.Base(path)})
	go p.run(callCtx, call, f, rec, timeout)
	return pageOK(map[string]any{"id": f.ID})
}

// run executes one service call and publishes its end to the page's tab,
// whether or not the tab is still there to hear it.
func (p *pageServices) run(ctx context.Context, call *svcTabCall, f serviceCallFrame, rec htmlfileapps.Record, timeout time.Duration) {
	defer p.live.Done()
	defer call.cancel()
	value, err := p.a.callHeadlessService(ctx, rec.ServiceName, svcrun.CallRequest{
		Op: f.Op, Args: f.Args, Timeout: timeout,
		Caller:     svcrun.CallerInfo{Kind: "page", Label: filepath.Base(call.page), Origin: serviceFilePrefix + call.page},
		OnProgress: func(data json.RawMessage) { p.publishProgress(call.page, call.id, data) },
	})
	p.mu.Lock()
	call.ended, call.endedAt = true, time.Now()
	if err != nil {
		call.ok = false
		call.code, call.message = svcrun.CodeFailed, err.Error()
		var se *svcrun.ServiceError
		if errors.As(err, &se) {
			call.code, call.message = se.Code, se.Message
		}
	} else {
		call.ok, call.value = true, value
	}
	snapshot := p.resultLine(call)
	p.mu.Unlock()
	p.publish(call.page, snapshot)
}

// resultLine is the event a tab reads a finished call's outcome from.
func (p *pageServices) resultLine(call *svcTabCall) svcEvent {
	ok := call.ok
	if call.ok {
		return svcEvent{Type: "result", ID: call.id, OK: &ok, Value: call.value}
	}
	return svcEvent{Type: "result", ID: call.id, OK: &ok, Code: call.code, Message: call.message}
}

// publishProgress sends one call's progress to the page's tab.
func (p *pageServices) publishProgress(path, id string, data json.RawMessage) {
	p.publish(path, svcEvent{Type: "progress", ID: id, Data: data})
}

// publish sends one event to every tab of the page.
func (p *pageServices) publish(path string, e svcEvent) {
	p.mu.Lock()
	defer p.mu.Unlock()
	subs := p.subs[path]
	if len(subs) == 0 {
		return
	}
	line := e.line()
	for sub := range subs {
		select {
		case sub.ch <- line:
		default:
			delete(subs, sub)
			close(sub.ch)
		}
	}
}

// cancelCall stops one running call.
func (p *pageServices) cancelCall(path, id string) []byte {
	p.mu.Lock()
	call := p.calls[pageServiceKey(path, id)]
	if call != nil && !call.ended {
		call.cancel()
	}
	p.mu.Unlock()
	if call == nil {
		return pageFail("unknown_call", "")
	}
	return pageOK(nil)
}

// result answers a call's outcome, for a tab that came back after it finished.
func (p *pageServices) result(path, id string) []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	call := p.calls[pageServiceKey(path, id)]
	if call == nil {
		return pageFail("unknown_call", "")
	}
	if !call.ended {
		return pageFail("running", "")
	}
	if call.ok {
		if len(call.value) == 0 {
			return pageOK(nil)
		}
		return pageOK(call.value)
	}
	return pageFail(call.code, call.message)
}

// runningLocked is how many calls one page has going now.
func (p *pageServices) runningLocked(path string) int {
	n := 0
	for _, c := range p.calls {
		if c.page == path && !c.ended {
			n++
		}
	}
	return n
}

// allowRateLocked records one call start and says whether the caller is under
// its minute's limit.
func (p *pageServices) allowRateLocked(serviceID, path string) bool {
	key := serviceID + "\x00" + path
	now := time.Now()
	kept := p.rates[key][:0]
	for _, at := range p.rates[key] {
		if now.Sub(at) < time.Minute {
			kept = append(kept, at)
		}
	}
	if len(kept) >= serviceCallsPerMinute {
		p.rates[key] = kept
		return false
	}
	p.rates[key] = append(kept, now)
	return true
}

// events streams the page's service events to one tab until the tab goes away.
func (p *pageServices) events(ctx context.Context, page pagecall.Ref, send func([]byte) bool) {
	path := canonicalPath(page.Path)
	sub := &pageSub{ch: make(chan []byte, 256)}
	p.mu.Lock()
	if p.subs[path] == nil {
		p.subs[path] = map[*pageSub]bool{}
	}
	p.subs[path][sub] = true
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		if p.subs[path][sub] {
			delete(p.subs[path], sub)
		}
		if len(p.subs[path]) == 0 {
			delete(p.subs, path)
		}
		p.mu.Unlock()
	}()
	if !send(svcEvent{Type: "hello"}.line()) {
		return
	}
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case line, ok := <-sub.ch:
			if !ok {
				send(svcEvent{Type: "lagged"}.line())
				return
			}
			if !send(line) {
				return
			}
		case <-ping.C:
			if !send(svcEvent{Type: "ping"}.line()) {
				return
			}
		case <-ctx.Done():
			return
		case <-p.done:
			for {
				select {
				case line, ok := <-sub.ch:
					if !ok || !send(line) {
						return
					}
				default:
					return
				}
			}
		}
	}
}

// close stops every running call at quit and ends every event stream.
func (p *pageServices) close() {
	p.mu.Lock()
	first := !p.closing
	p.closing = true
	var cancels []context.CancelFunc
	for _, c := range p.calls {
		if !c.ended {
			cancels = append(cancels, c.cancel)
		}
	}
	p.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	if !first {
		return
	}
	ended := make(chan struct{})
	go func() {
		p.live.Wait()
		close(ended)
	}()
	select {
	case <-ended:
	case <-time.After(closeExitWait):
	}
	close(p.done)
}

// hasActiveCallsFor reports whether a page has a service call in flight.
func (p *pageServices) hasActiveCallsFor(path string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.calls {
		if c.page == path && !c.ended {
			return true
		}
	}
	return false
}

// dismissFinished forgets calls that ended long enough ago that their tab has
// had its chance to read the result.
func (p *pageServices) dismissFinished(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, c := range p.calls {
		if c.ended && now.Sub(c.endedAt) > serviceResultKeep {
			delete(p.calls, key)
		}
	}
}

// cancelCallsForGrant stops running page calls whose caller the grant covered:
// the page file itself, or, for a folder grant, direct children (or subtree when recursive).
func (p *pageServices) cancelCallsForGrant(serviceID, callerOrigin string, recursive bool) {
	p.mu.Lock()
	var cancels []context.CancelFunc
	for _, c := range p.calls {
		if c.ended || c.serviceID != serviceID {
			continue
		}
		matched := serviceFilePrefix+c.page == callerOrigin
		if !matched && strings.HasPrefix(callerOrigin, serviceFolderPrefix) {
			dir := strings.TrimSuffix(callerOrigin[len(serviceFolderPrefix):], string(filepath.Separator))
			if recursive {
				matched = c.page == dir || strings.HasPrefix(c.page, dir+string(filepath.Separator))
			} else {
				matched = filepath.Dir(c.page) == dir
			}
		}
		if matched {
			cancels = append(cancels, c.cancel)
		}
	}
	p.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

// removeServiceGrant forgets one caller answer and stops the calls it allowed.
func (a *app) removeServiceGrant(grantID string) *appcore.Refusal {
	row, ok, err := a.serviceGrants().Delete(grantID)
	if err != nil {
		a.rt.logger.Printf("Service calls: could not remove an answer: %v", err)
		return &appcore.Refusal{Code: appcore.RefuseAppFailed, SubjectID: grantID}
	}
	if !ok {
		return &appcore.Refusal{Code: appcore.RefuseAppFailed, SubjectID: grantID}
	}
	a.pageServices().cancelCallsForGrant(row.ServiceID, row.CallerOrigin, row.Recursive)
	a.logApp(row.ServiceID, htmlfileapps.Activity{Kind: "revoke", Power: "service:" + row.ServiceName, End: row.CallerOrigin})
	if d := a.htmlFileApps; d != nil && strings.HasPrefix(row.CallerOrigin, serviceAppPrefix) {
		if v, ok := d.sessions.Load(strings.TrimPrefix(row.CallerOrigin, serviceAppPrefix)); ok {
			v.(*appSession).revoke([]string{"service:" + row.ServiceName}, false, nil)
		}
	}
	a.changed()
	return nil
}

// serviceForCall finds the installed service a call names and the spec its
// worker runs with, or the refusal to answer with.
func (a *app) serviceForCall(service string) (htmlfileapps.Record, svcrun.Spec, []byte) {
	if strings.TrimSpace(service) == "" {
		return htmlfileapps.Record{}, svcrun.Spec{}, pageFail("invalid", "")
	}
	d := a.htmlFileApps
	if d == nil {
		return htmlfileapps.Record{}, svcrun.Spec{}, pageFail(svcrun.CodeNotInstalled, "")
	}
	if !a.rt.cfg.HTMLFileAppsEnabled() {
		return htmlfileapps.Record{}, svcrun.Spec{}, pageFail("unavailable", appsOffMessage)
	}
	rec, ok := d.store.ByServiceName(service)
	if !ok || rec.Owner != htmlfileapps.OwnerYours {
		return htmlfileapps.Record{}, svcrun.Spec{}, pageFail(svcrun.CodeNotInstalled, "")
	}
	spec, err := a.serviceSpecFor(rec)
	if err != nil {
		var se *svcrun.ServiceError
		if errors.As(err, &se) {
			return htmlfileapps.Record{}, svcrun.Spec{}, pageFail(pageGateCallerCode(se.Code), se.Message)
		}
		return htmlfileapps.Record{}, svcrun.Spec{}, pageFail(svcrun.CodeNotInstalled, "")
	}
	return rec, spec, nil
}

// originsForPage is who a page is as a service caller, most specific first: the
// file itself, then the folder HTML Clay serves (or the page's own folder).
func (p *pageServices) originsForPage(page pagecall.Ref, path string) ([]string, []string, bool) {
	origins := []string{serviceFilePrefix + path}
	labels := []string{filepath.Base(path)}
	folder, label, recursive := p.folderOriginFor(page, path)
	if folder != "" {
		origins = append(origins, folder)
		labels = append(labels, label)
	}
	return origins, labels, recursive
}

// folderOriginFor names the folder a page's answer may cover: the served
// folder it is in, a trusted folder above it, or else the folder holding it
// when that is a real choice. recursive marks a folder whose whole tree the
// answer covers.
func (p *pageServices) folderOriginFor(page pagecall.Ref, path string) (origin, label string, recursive bool) {
	home := canonicalPath(p.a.rt.home)
	if page.Root != "" {
		root := canonicalPath(page.Root)
		return serviceFolderPrefix + root, filepath.Base(root), true
	}
	if anchor, ok := p.a.trustedAnchor(path); ok {
		anchorCanon := canonicalPath(anchor)
		if anchorCanon != home && !p.a.isMainFolder(anchorCanon) {
			return serviceFolderPrefix + anchorCanon, filepath.Base(anchorCanon), true
		}
	}
	dir := canonicalPath(filepath.Dir(path))
	if dir == "" || dir == home || dir == filepath.Dir(dir) {
		return "", "", false
	}
	if _, ok := session.ContainWithinHome(p.a.rt.home, dir); !ok {
		return "", "", false
	}
	// The folder is the page's own, so the pinned-folder rule applies: a folder
	// inside Documents is fine, Documents itself or an ancestor of it is not.
	if p.a.isMainFolder(dir) || p.a.rt.policy.RefuseOwnFolder(dir) {
		return "", "", false
	}
	return serviceFolderPrefix + dir, filepath.Base(dir), false
}

// authorizeCaller is the one question a caller sees before its first call: it
// checks the answers already given, asks when there are none, and records what
// the person chose. A refusal is the reply to answer with, or nil to go on.
func (p *pageServices) authorizeCaller(ctx context.Context, rec htmlfileapps.Record, spec svcrun.Spec, path string, origins, labels []string, recursive bool, mark string) []byte {
	if allowed, reply := p.standingAnswer(rec.ID, path, mark); reply != nil {
		return reply
	} else if allowed {
		return nil
	}
	// Installing the service was the consent for the person's own pages in a
	// trusted folder: every page at that address is theirs or vouched for.
	if p.a.onSharedTrustedAddress(path) {
		return nil
	}
	sem := p.askSem(rec.ID + "\x00" + origins[0])
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return pageFail("caller_denied", "")
	}
	defer func() { <-sem }()
	// Another call may have answered while this one waited for its turn.
	if allowed, reply := p.standingAnswer(rec.ID, path, mark); reply != nil {
		return reply
	} else if allowed {
		return nil
	}
	quietKey := rec.ID + "\x00" + origins[0]
	p.mu.Lock()
	until := p.quiet[quietKey]
	p.mu.Unlock()
	if time.Now().Before(until) {
		return pageFail("caller_denied", "")
	}
	answers := []string{"deny", "never", "allow-file"}
	if len(origins) > 1 {
		answers = append(answers, "allow-folder")
	}
	q := confirm.Ask{Kind: appcore.RequestServiceCaller, Document: path, Detail: rec.Name,
		ServiceName: rec.ServiceName, ServiceSummary: summaryOf(rec), ServiceOps: sortedOpLabels(spec.Ops),
		MayAskFor: spec.Powers, Answers: answers, Raise: true}
	if len(origins) > 1 {
		q.Folder, q.Path = labels[1], origins[1][len(serviceFolderPrefix):]
	}
	if slices.Contains(spec.Powers, "full-access") {
		q.PreferFile, q.ServiceWarning = true, appcore.ForSystem(serviceFullAccessSystemCopy, runtime.GOOS)
	}
	reg := p.a.registry()
	reply, err := reg.Ask(ctx, q)
	if err != nil {
		return pageFail("caller_denied", "")
	}
	reg.Close(reply.ID)
	at := time.Now().UTC().Format(time.RFC3339)
	switch {
	case reply.Choice == "allow-file" || reply.Choice == "allow-folder":
		i := 0
		if reply.Choice == "allow-folder" && len(origins) > 1 {
			i = 1
		}
		if _, ok := p.a.htmlFileApps.store.Get(rec.ID); !ok {
			return pageFail(svcrun.CodeNotInstalled, "")
		}
		if err := p.grants.Put(svcgrants.Row{ServiceID: rec.ID, ServiceName: rec.ServiceName,
			CallerOrigin: origins[i], CallerLabel: labels[i], Answer: svcgrants.AnswerAllow, Recursive: i == 1 && recursive, Mark: mark, At: at}); err != nil {
			p.a.rt.logger.Printf("Service calls: could not keep the answer for %s: %v", labels[i], err)
			return pageFail("io_error", "")
		}
		p.a.logApp(rec.ID, htmlfileapps.Activity{Kind: "grant", Power: "service:" + rec.ServiceName, End: origins[i]})
		p.a.changed()
		return nil
	case reply.Choice == "never":
		if err := p.grants.Put(svcgrants.Row{ServiceID: rec.ID, ServiceName: rec.ServiceName,
			CallerOrigin: origins[0], CallerLabel: labels[0], Answer: svcgrants.AnswerNever, Mark: mark, At: at}); err != nil {
			p.a.rt.logger.Printf("Service calls: could not keep the answer for %s: %v", labels[0], err)
			return pageFail("io_error", "")
		}
		p.a.logApp(rec.ID, htmlfileapps.Activity{Kind: "never", Power: "service:" + rec.ServiceName, End: origins[0]})
		p.a.changed()
		return pageFail("never", serviceNeverText)
	}
	p.mu.Lock()
	p.quiet[quietKey] = time.Now().Add(serviceQuietFor)
	p.mu.Unlock()
	return pageFail("caller_denied", "")
}

// standingAnswer is the caller's answer as it stands now: allowed, refused with
// the reply to answer with, or neither (ask).
func (p *pageServices) standingAnswer(serviceID, path string, mark string) (bool, []byte) {
	row, ok := p.grants.MatchForPath(serviceID, path)
	if !ok {
		return false, nil
	}
	if row.Answer == svcgrants.AnswerNever {
		return false, pageFail("never", serviceNeverText)
	}
	if row.Mark == "" || row.Mark == mark {
		return true, nil
	}
	// A new download replaced the caller the person answered for: ask again.
	if _, _, err := p.grants.Delete(row.ID); err == nil {
		p.a.changed()
	}
	return false, nil
}

// askSem is the one question per service and caller at a time.
func (p *pageServices) askSem(key string) chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	sem, ok := p.asking[key]
	if !ok {
		sem = make(chan struct{}, 1)
		p.asking[key] = sem
	}
	return sem
}

// pageGateCallerCode maps the shared gate's codes to the ones a page's service
// calls answer with, so a caller learns why it was refused without a sentence
// about the gate's internals.
func pageGateCallerCode(code string) string {
	switch code {
	case "untrusted":
		return "caller_untrusted"
	case "dismissed":
		return "caller_denied"
	case "shared_folder", "folder_downloads", "unpinned_script":
		return code
	}
	return code
}

func summaryOf(rec htmlfileapps.Record) string {
	if rec.Provides == nil {
		return ""
	}
	return rec.Provides.Summary
}

func sortedOpNames(ops map[string]htmlfileapps.OpSpec) []string {
	names := make([]string, 0, len(ops))
	for name := range ops {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func sortedOpLabels(ops map[string]htmlfileapps.OpSpec) []string {
	names := sortedOpNames(ops)
	labels := make([]string, 0, len(names))
	for _, name := range names {
		labels = append(labels, ops[name].Label)
	}
	return labels
}

// isServiceCallerActive reports whether a page may call a service, or is
// calling one now. Live sync keeps its snapshots away from such a page.
func (a *app) isServiceCallerActive(path string) bool {
	canon := canonicalPath(path)
	if a.serviceGrants().HasActiveGrantForPath(canon) {
		return true
	}
	return a.pageServices().hasActiveCallsFor(canon)
}

// serviceCall answers a windowed app's call to one installed background
// service: "use" and "describe" say what the service offers, and "invoke" runs
// one op, streaming its progress back to the app's window.
func (s *appSession) serviceCall(ctx context.Context, c *appCall, f htmlfileapps.Frame) {
	slug := strings.TrimPrefix(f.Power, "service:")
	appRec, ok := s.record()
	if !ok {
		s.fail(c.id, "revoked")
		return
	}
	if appRec.Owner != htmlfileapps.OwnerYours {
		s.fail(c.id, "caller_untrusted")
		return
	}
	if s.a.sharedOn(appRec.DocumentPath) {
		s.fail(c.id, "shared_folder")
		return
	}
	if htmlfileapps.NeedsAnswer(appRec) {
		s.fail(c.id, "code_changed")
		return
	}
	s.mu.Lock()
	loaded := s.loaded
	s.mu.Unlock()
	if loaded.Hash == "" {
		s.pushReload()
		s.fail(c.id, "code_changed")
		return
	}
	if !slices.Contains(loaded.Can, f.Power) {
		s.fail(c.id, "not_declared")
		return
	}
	diskHash, diskCan, _ := s.diskCode(appRec.DocumentPath)
	if diskHash != "" && diskHash != loaded.Hash && !slices.Contains(appRec.Code.Accepted, diskHash) {
		s.pushReload()
		s.fail(c.id, "code_changed")
		return
	}
	if diskHash != "" && !slices.Contains(diskCan, f.Power) {
		s.fail(c.id, "not_declared")
		return
	}
	d := s.a.htmlFileApps
	if d == nil {
		s.fail(c.id, svcrun.CodeNotInstalled)
		return
	}
	if s.a.serviceGrants().Err() != nil {
		s.fail(c.id, "io_error")
		return
	}
	svcRec, ok := d.store.ByServiceName(slug)
	if !ok || svcRec.Owner != htmlfileapps.OwnerYours {
		s.fail(c.id, svcrun.CodeNotInstalled)
		return
	}
	spec, err := s.a.serviceSpecFor(svcRec)
	if err != nil {
		var se *svcrun.ServiceError
		if errors.As(err, &se) {
			s.failWith(c.id, se.Code, se.Message)
			return
		}
		s.fail(c.id, "unavailable")
		return
	}
	callerOrigin := serviceAppPrefix + appRec.ID
	value := map[string]any{"name": svcRec.ServiceName, "summary": summaryOf(svcRec), "ops": sortedOpNames(spec.Ops)}
	switch f.Method {
	case "use", "describe":
		if row, ok := s.a.serviceGrants().Get(svcRec.ID, callerOrigin); ok && row.Answer == svcgrants.AnswerNever {
			s.fail(c.id, "never")
			return
		}
		s.ok(c.id, value)
	case "invoke":
		if len(loaded.Unpinned) > 0 {
			go s.offerScriptFix(appRec)
			s.send(htmlfileapps.Frame{Type: "reply", ID: c.id, Code: "unpinned_script", Message: appErrorMessage("unpinned_script"), URL: loaded.Unpinned[0]})
			return
		}
		var req struct {
			Op        string          `json:"op"`
			Args      json.RawMessage `json:"args"`
			TimeoutMs int             `json:"timeoutMs"`
		}
		if len(f.Args) > 0 && json.Unmarshal(f.Args, &req) != nil {
			s.fail(c.id, "invalid")
			return
		}
		opSpec, ok := spec.Ops[req.Op]
		if !ok {
			s.fail(c.id, svcrun.CodeUnknownOp)
			return
		}
		if len(req.Args) > serviceArgsLimit {
			s.fail(c.id, svcrun.CodeTooLarge)
			return
		}
		if err := htmlfileapps.ValidateOpArgs(opSpec, req.Args); err != nil {
			s.failWith(c.id, svcrun.CodeInvalidArgs, err.Error())
			return
		}
		if !s.authorizeServiceCaller(ctx, c, appRec, svcRec, spec, callerOrigin) {
			return
		}
		var timeout time.Duration
		if req.TimeoutMs > 0 {
			timeout = time.Duration(req.TimeoutMs) * time.Millisecond
			if max := time.Duration(htmlfileapps.MaxServiceOpTimeoutMs) * time.Millisecond; timeout > max {
				timeout = max
			}
		}
		s.a.logApp(svcRec.ID, htmlfileapps.Activity{Kind: "service-call", Power: req.Op, Root: appRec.Name})
		out, err := s.a.callHeadlessService(ctx, slug, svcrun.CallRequest{Op: req.Op, Args: req.Args, Timeout: timeout,
			Caller: svcrun.CallerInfo{Kind: "app", Label: appRec.Name, Origin: callerOrigin},
			OnProgress: func(data json.RawMessage) {
				s.send(htmlfileapps.Frame{Type: "event", ID: c.id, Name: "progress", Data: data})
			},
		})
		if err != nil {
			var se *svcrun.ServiceError
			switch {
			case ctx.Err() != nil:
				s.mu.Lock()
				revoked := c.revoked
				s.mu.Unlock()
				if revoked {
					s.fail(c.id, "revoked")
				} else {
					s.fail(c.id, "stopped")
				}
			case errors.As(err, &se):
				s.failWith(c.id, se.Code, se.Message)
			default:
				s.fail(c.id, svcrun.CodeFailed)
			}
		} else {
			if len(out) == 0 {
				out = json.RawMessage("null")
			}
			s.ok(c.id, out)
		}
	default:
		s.fail(c.id, "invalid")
	}
}

// authorizeServiceCaller is the one question an app's first call to a service
// sees. It answers the call with a failure itself and reports false when the
// person did not allow it.
func (s *appSession) authorizeServiceCaller(ctx context.Context, c *appCall, appRec, svcRec htmlfileapps.Record, spec svcrun.Spec, callerOrigin string) bool {
	id := c.id
	if row, ok := s.a.serviceGrants().Get(svcRec.ID, callerOrigin); ok {
		if row.Answer == svcgrants.AnswerNever {
			s.failWith(id, "never", serviceNeverText)
			return false
		}
		return true
	}
	d := s.a.htmlFileApps
	key := "service:" + svcRec.ServiceName
	sem := d.askSem(appRec.ID)
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		s.stopped(c)
		return false
	}
	defer func() { <-sem }()
	if row, ok := s.a.serviceGrants().Get(svcRec.ID, callerOrigin); ok {
		if row.Answer == svcgrants.AnswerNever {
			s.failWith(id, "never", serviceNeverText)
			return false
		}
		return true
	}
	if !userStarted(ctx) && d.isQuiet(appRec.ID, key) {
		s.failWith(id, "caller_denied", "")
		return false
	}
	q := confirm.Ask{Kind: appcore.RequestServiceCaller, Document: appRec.DocumentPath, Detail: svcRec.Name,
		ServiceName: svcRec.ServiceName, ServiceSummary: summaryOf(svcRec), ServiceOps: sortedOpLabels(spec.Ops),
		MayAskFor: spec.Powers, Answers: []string{"deny", "never", "allow-file"},
		Power: key, Scope: key, Raise: true}
	if slices.Contains(spec.Powers, "full-access") {
		q.PreferFile, q.ServiceWarning = true, appcore.ForSystem(serviceFullAccessSystemCopy, runtime.GOOS)
	}
	presenter := s.a.registry()
	reply, err := presenter.Ask(ctx, q)
	if ctx.Err() != nil {
		s.stopped(c)
		return false
	}
	if err != nil {
		s.failWith(id, "caller_denied", "")
		return false
	}
	presenter.Close(reply.ID)
	at := time.Now().UTC().Format(time.RFC3339)
	switch reply.Choice {
	case "allow-file", "allow":
		if _, ok := s.a.htmlFileApps.store.Get(svcRec.ID); !ok {
			s.failWith(id, svcrun.CodeNotInstalled, "")
			return false
		}
		if err := s.a.serviceGrants().Put(svcgrants.Row{ServiceID: svcRec.ID, ServiceName: svcRec.ServiceName,
			CallerOrigin: callerOrigin, CallerLabel: appRec.Name, Answer: svcgrants.AnswerAllow, At: at}); err != nil {
			s.a.rt.logger.Printf("Service calls: could not keep the answer for %s: %v", appRec.Name, err)
			s.failWith(id, "io_error", "")
			return false
		}
		s.a.logApp(svcRec.ID, htmlfileapps.Activity{Kind: "grant", Power: key, End: callerOrigin})
		s.a.changed()
		return true
	case "never":
		if _, ok := s.a.htmlFileApps.store.Get(svcRec.ID); !ok {
			s.failWith(id, svcrun.CodeNotInstalled, "")
			return false
		}
		if err := s.a.serviceGrants().Put(svcgrants.Row{ServiceID: svcRec.ID, ServiceName: svcRec.ServiceName,
			CallerOrigin: callerOrigin, CallerLabel: appRec.Name, Answer: svcgrants.AnswerNever, At: at}); err != nil {
			s.a.rt.logger.Printf("Service calls: could not keep the answer for %s: %v", appRec.Name, err)
		}
		s.a.logApp(svcRec.ID, htmlfileapps.Activity{Kind: "never", Power: key, End: callerOrigin})
		s.a.changed()
		s.failWith(id, "never", serviceNeverText)
		return false
	}
	d.quietFor(appRec.ID, key, serviceQuietFor)
	s.failWith(id, "caller_denied", "")
	return false
}
