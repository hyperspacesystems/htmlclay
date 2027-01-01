//go:build !windows

package appworker

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/panphora/htmlclay/internal/procsweep"
)

// runSys is empty here: a process group holds a command and everything it
// starts.
type runSys struct{}

func (w *worker) exec(op Op) {
	e := op.Exec
	if e == nil || len(e.Argv) == 0 || e.Argv[0] == "" || !filepath.IsAbs(e.Dir) || e.TimeoutMs < 0 {
		w.send(Result{ID: op.ID, Done: true, Code: CodeInvalid})
		return
	}
	path, found := Find(e.Argv[0], e.Dir, e.Env)
	if !found {
		w.send(Result{ID: op.ID, Done: true, Code: CodeNotFound})
		return
	}
	pipe, err := procsweep.NewPipe()
	if err != nil {
		w.send(Result{ID: op.ID, Done: true, Code: CodeIO})
		return
	}
	cmd := &exec.Cmd{Path: path, Args: e.Argv} // not exec.Command: that searches the worker's own PATH
	cmd.Dir = e.Dir
	cmd.Env = append([]string{}, e.Env...) // never nil: nil would give the command the worker's own environment
	cmd.Stdin = strings.NewReader(e.Stdin)
	r := &running{id: op.ID, pipe: pipe, done: make(chan struct{})}
	r.out = &capture{w: w, id: op.ID, name: "stdout", stream: e.Stream}
	r.err = &capture{w: w, id: op.ID, name: "stderr", stream: e.Stream}
	cmd.Stdout, cmd.Stderr = r.out, r.err
	cmd.ExtraFiles = []*os.File{pipe.Write}
	if w.session != nil {
		cmd.ExtraFiles = append(cmd.ExtraFiles, w.session.Write)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = leaderGrace
	w.rmu.Lock()
	if w.stopped {
		w.rmu.Unlock()
		pipe.Close()
		w.send(Result{ID: op.ID, Done: true, Code: "stopped"})
		return
	}
	if err := cmd.Start(); err != nil {
		w.rmu.Unlock()
		pipe.Close()
		w.send(Result{ID: op.ID, Done: true, Code: ioCode(err)})
		return
	}
	pipe.Started()
	r.cmd = cmd
	w.runs[op.ID] = r
	w.leaders[cmd.Process.Pid] = true
	w.rmu.Unlock()
	w.send(Result{ID: op.ID, PID: cmd.Process.Pid})
	go w.wait(r, e.TimeoutMs)
}

// wait reports one command's end. When the leader exits, its group goes with
// it (as internal/runner does), and so does every process that still holds its
// sentinel pipe, unless stop-all owns the run and sweeps everything at once.
func (w *worker) wait(r *running, timeoutMs int) {
	if timeoutMs > 0 {
		t := time.AfterFunc(time.Duration(timeoutMs)*time.Millisecond, func() { w.endRun(r, "timeout") })
		defer t.Stop()
	}
	r.cmd.Wait()
	w.rmu.Lock()
	delete(w.leaders, r.cmd.Process.Pid)
	w.rmu.Unlock()
	signalGroup(r.cmd.Process.Pid, syscall.SIGKILL)
	w.rmu.Lock()
	owned, end := r.owned, r.end
	if !owned {
		delete(w.runs, r.id)
	}
	w.rmu.Unlock()
	if !owned {
		w.sweep.PipesOnly().Sweep([]*procsweep.Pipe{r.pipe}, 2, 50*time.Millisecond)
		r.pipe.Close()
	}
	if end == "" {
		end = "exited"
	}
	res := Result{ID: r.id, Done: true, End: end}
	if ps := r.cmd.ProcessState; ps != nil && ps.Exited() {
		code := ps.ExitCode()
		res.Exit = &code
	}
	res.Value, _ = json.Marshal(ExecValue{Stdout: r.out.finish(), Stderr: r.err.finish()})
	w.send(res)
	close(r.done)
}

// endRun names how a command ends, asks its group to end (git removes its lock
// files on SIGTERM), gives it half a second, then kills the group; wait does
// the rest.
func (w *worker) endRun(r *running, end string) {
	w.rmu.Lock()
	if r.end == "" {
		r.end = end
	}
	w.rmu.Unlock()
	signalGroup(r.cmd.Process.Pid, syscall.SIGTERM)
	select {
	case <-r.done:
	case <-time.After(500 * time.Millisecond):
	}
	signalGroup(r.cmd.Process.Pid, syscall.SIGKILL)
}

// kill stops one command and answers after its Done is sent.
func (w *worker) kill(op Op) Result {
	if op.Kill == nil || op.Kill.Run == "" {
		return Result{ID: op.ID, Done: true, Code: CodeInvalid}
	}
	w.rmu.Lock()
	r := w.runs[op.Kill.Run]
	w.rmu.Unlock()
	if r != nil {
		w.endRun(r, endOf(op.Kill))
		<-r.done
	}
	return Result{ID: op.ID, Done: true}
}

// stopAll stops every command and everything they started: SIGTERM to each
// group, half a second, SIGKILL, then the sweep, three passes 100 ms apart. It
// returns once every command's Done is sent.
func (w *worker) stopAll(end string) {
	w.rmu.Lock()
	runs := make([]*running, 0, len(w.runs))
	for _, r := range w.runs {
		if r.end == "" {
			r.end = end
		}
		r.owned = true
		runs = append(runs, r)
	}
	w.runs = map[string]*running{}
	w.rmu.Unlock()
	for _, r := range runs {
		signalGroup(r.cmd.Process.Pid, syscall.SIGTERM)
	}
	if len(runs) > 0 {
		time.Sleep(500 * time.Millisecond)
	}
	pipes := make([]*procsweep.Pipe, 0, len(runs))
	for _, r := range runs {
		signalGroup(r.cmd.Process.Pid, syscall.SIGKILL)
		pipes = append(pipes, r.pipe)
	}
	if w.session != nil {
		pipes = append(pipes, w.session)
	}
	w.sweep.Sweep(pipes, 3, 100*time.Millisecond)
	for _, r := range runs {
		<-r.done
		r.pipe.Close()
	}
}

func signalGroup(pgid int, sig syscall.Signal) {
	if pgid > 1 {
		syscall.Kill(-pgid, sig)
	}
}

// Find finds argv0 the way a shell would for this command: a name with a slash
// is a path, relative to dir; a bare name is searched on env's PATH. The worker
// calls it for every command. Hyperclay Desktop calls it too for an HTML file in a
// browser tab, before the question, and starts the path it answered. An
// installed app's command is found only here in its worker, so a guarded folder
// on PATH is read by the app's own process and any macOS prompt names the app.
func Find(argv0, dir string, env []string) (string, bool) {
	if strings.Contains(argv0, "/") {
		path := argv0
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		return path, executable(path)
	}
	for _, folder := range filepath.SplitList(envValue(env, "PATH")) {
		if !filepath.IsAbs(folder) {
			folder = filepath.Join(dir, folder)
		}
		if path := filepath.Join(folder, argv0); executable(path) {
			return path, true
		}
	}
	return "", false
}

func executable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0
}

// envValue is name's last value in env, as a program reading it would see.
func envValue(env []string, name string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if k, v, ok := strings.Cut(env[i], "="); ok && k == name {
			return v
		}
	}
	return ""
}
