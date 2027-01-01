package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	"github.com/panphora/htmlclay/internal/appworker"
	"github.com/panphora/htmlclay/internal/pagecall"
)

// pageFilesIdle is how long a page's file worker waits for another call before
// it ends, so a page that reads a hundred files starts one process.
const pageFilesIdle = 10 * time.Second

// pageFiles is the worker that touches files for one page under one answer. It
// is never the worker that runs the page's commands, so a file that never
// opens cannot hold up a command's Stop, and ending it ends no command.
type pageFiles struct {
	key, page, grant string
	worker           *pageWorker
	calls            int
	revoked          bool
	idle             *time.Timer
}

// file is one file call from a page's tab: the checks an app window's call
// passes, the gate, then one operation through the page's file worker.
func (p *pageScripts) file(ctx context.Context, page pagecall.Ref, path, method string, raw json.RawMessage) []byte {
	op, code := checkFile(method, raw, p.a.rt.configDir)
	if code != "" {
		return pageFail(code, "")
	}
	grant, code, message := p.gate(ctx, page, path, fullWant{file: op})
	if code != "" {
		return pageFail(code, message)
	}
	if op.Call == "write" {
		p.a.noteBeforeOwnWrite(op.Path, op.Data)
	}
	res, code := p.fileOp(ctx, path, grant, op)
	if code == "" {
		code = res.Code
	}
	if code != "" {
		if op.Call == "write" && p.a.htmlFileApps != nil {
			p.a.htmlFileApps.clearOwnWriteIf(canonicalPath(op.Path), op.Data)
		}
		return pageFail(code, "")
	}
	if op.Call == "write" {
		p.a.noteAppWrite(op.Path, op.Data)
	}
	return pageOK(fileValue(method, res.Value))
}

// fileOp runs one operation on the page's file worker. code is non-empty when
// no result came: the answer went away (revoked), Hyperclay Desktop is quitting
// (host_gone), the tab went away (stopped), or the worker did not answer in
// workerWait (io_error).
func (p *pageScripts) fileOp(ctx context.Context, path, grant string, op *appworker.FSOp) (workerResult, string) {
	p.mu.Lock()
	if p.closing {
		p.mu.Unlock()
		return workerResult{}, "host_gone"
	}
	// revoke deletes the row before it takes p.mu, so a call its gate let
	// through either sees the row gone here or is in p.files for revoke to end.
	if row, ok := p.grants.ByID(grant); !ok || !row.Allows() {
		p.mu.Unlock()
		return workerResult{}, "revoked"
	}
	key := pageRunKey(path, grant)
	f := p.files[key]
	if f == nil || f.worker.gone() {
		w, err := startPageWorker()
		if err != nil {
			p.mu.Unlock()
			p.a.rt.logger.Printf("Page files: could not start a worker for %s: %v", filepath.Base(path), err)
			return workerResult{}, "io_error"
		}
		f = &pageFiles{key: key, page: path, grant: grant, worker: w}
		p.files[key] = f
	}
	f.calls++
	if f.idle != nil {
		f.idle.Stop()
	}
	p.mu.Unlock()

	stuck := time.AfterFunc(workerWait, f.worker.kill)
	res, ok := f.worker.request(ctx, appworker.Op{Op: "fs", FS: op})
	stuck.Stop()

	p.mu.Lock()
	defer p.mu.Unlock()
	f.calls--
	if !ok && ctx.Err() != nil && p.files[key] == f {
		// The tab went away while the worker may still be on its file, so the
		// page's next call gets a worker of its own.
		delete(p.files, key)
		f.key = key + "\x00" + newHandleID()
		p.files[f.key] = f
	}
	if f.calls == 0 && p.files[f.key] == f {
		wait := pageFilesIdle
		if f.key != key {
			wait = workerWait
		}
		f.idle = time.AfterFunc(wait, func() { p.endIdleFiles(f) })
	}
	switch {
	case f.revoked:
		return res, "revoked"
	case p.closing && (!ok || res.Code != ""):
		return res, "host_gone"
	case ok:
		return res, ""
	case ctx.Err() != nil:
		return res, "stopped"
	}
	return res, "io_error"
}

func (p *pageScripts) endIdleFiles(f *pageFiles) {
	p.mu.Lock()
	idle := f.calls == 0 && p.files[f.key] == f
	if idle {
		delete(p.files, f.key)
	}
	p.mu.Unlock()
	if idle {
		f.worker.close("stopped")
	}
}

// revokeFilesLocked ends every file call an answer let through. The worker is
// killed, not asked, because it may be waiting on a file that never opens.
func (p *pageScripts) revokeFilesLocked(grant string) {
	for key, f := range p.files {
		if f.grant == grant {
			f.revoked = true
			f.worker.kill()
			delete(p.files, key)
		}
	}
}

// fileValue is a file operation's result as a page gets it.
func fileValue(method string, value json.RawMessage) any {
	switch method {
	case "readText", "readBytes":
		var data []byte
		json.Unmarshal(value, &data)
		if method == "readText" {
			return strings.ToValidUTF8(string(data), "\uFFFD")
		}
		return base64.StdEncoding.EncodeToString(data)
	case "list", "stat":
		return value
	}
	return nil
}
