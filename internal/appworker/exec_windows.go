//go:build windows

package appworker

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// runSys is one command's containment on Windows: a Job Object holding the
// command and every process it starts. Closing the job, or terminating it,
// stops all of them at once, however far they detached.
type runSys struct{ job windows.Handle }

// resumeProcess starts the suspended child, so it runs only once it is in the
// job: a program it started in the meantime would escape the job.
var resumeProcess = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess")

// defaultPathExt is the extension list Windows searches when a command names no
// PATHEXT.
const defaultPathExt = ".COM;.EXE;.BAT;.CMD;.VBS;.VBE;.JS;.JSE;.WSF;.WSH;.MSC"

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
	cmd, err := commandFor(path, e.Argv, e.Env)
	if err != nil {
		w.send(Result{ID: op.ID, Done: true, Code: CodeInvalid})
		return
	}
	env := append([]string{}, e.Env...) // never nil: nil would give the command the worker's own environment
	if envValue(env, "SystemRoot") == "" {
		// CreateProcessW loads the system's own libraries from SystemRoot alone,
		// so a command waits without it; the worker's value is the same one.
		if root := os.Getenv("SystemRoot"); root != "" {
			env = append(env, "SystemRoot="+root)
		}
	}
	cmd.Dir = e.Dir
	cmd.Env = env
	cmd.Stdin = strings.NewReader(e.Stdin)
	r := &running{id: op.ID, done: make(chan struct{})}
	r.out = &capture{w: w, id: op.ID, name: "stdout", stream: e.Stream}
	r.err = &capture{w: w, id: op.ID, name: "stderr", stream: e.Stream}
	cmd.Stdout, cmd.Stderr = r.out, r.err
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NO_WINDOW | windows.CREATE_SUSPENDED
	cmd.WaitDelay = leaderGrace

	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		w.send(Result{ID: op.ID, Done: true, Code: CodeIO})
		return
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(job)
		w.send(Result{ID: op.ID, Done: true, Code: CodeIO})
		return
	}
	r.sys.job = job

	w.rmu.Lock()
	if w.stopped {
		w.rmu.Unlock()
		w.closeJob(r)
		w.send(Result{ID: op.ID, Done: true, Code: "stopped"})
		return
	}
	if err := cmd.Start(); err != nil {
		w.rmu.Unlock()
		w.closeJob(r)
		w.send(Result{ID: op.ID, Done: true, Code: ioCode(err)})
		return
	}
	r.cmd = cmd
	if err := joinJob(job, cmd.Process.Pid); err != nil {
		w.rmu.Unlock()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		w.closeJob(r)
		w.send(Result{ID: op.ID, Done: true, Code: CodeIO})
		return
	}
	w.runs[op.ID] = r
	w.leaders[cmd.Process.Pid] = true
	w.rmu.Unlock()
	w.send(Result{ID: op.ID, PID: cmd.Process.Pid})
	go w.wait(r, e.TimeoutMs)
}

// commandFor is the command to start for path: the program itself, or cmd.exe
// running a batch file, which CreateProcessW cannot start on its own.
func commandFor(path string, argv, env []string) (*exec.Cmd, error) {
	ext := strings.ToLower(filepath.Ext(path))
	if ext != ".bat" && ext != ".cmd" {
		return &exec.Cmd{Path: path, Args: argv, SysProcAttr: &syscall.SysProcAttr{}}, nil
	}
	interpreter := cmdExe(env)
	line, err := formatBatchCommandLine(interpreter, path, argv[1:])
	if err != nil {
		return nil, err
	}
	args := append([]string{interpreter, "/d", "/s", "/c"}, argv...)
	return &exec.Cmd{Path: interpreter, Args: args, SysProcAttr: &syscall.SysProcAttr{CmdLine: line}}, nil
}

// formatBatchCommandLine quotes a .bat/.cmd path and every argument for
// cmd.exe /d /s /c so cmd metacharacters (& | < > ( ) ^) stay literal inside
// double quotes, and refuses %, ", CR, LF and NUL which cmd.exe expands, splits
// or uses to step out of quotes before the batch script sees them.
func formatBatchCommandLine(interpreter, scriptPath string, args []string) (string, error) {
	if strings.ContainsAny(scriptPath, "%\"\r\n\x00") {
		return "", fmt.Errorf("batch script path %q contains a character cmd.exe cannot quote safely", scriptPath)
	}
	var line strings.Builder
	fmt.Fprintf(&line, `%s /d /s /c ""%s"`, syscall.EscapeArg(interpreter), scriptPath)
	for _, arg := range args {
		if strings.ContainsAny(arg, "%\"\r\n\x00") {
			return "", fmt.Errorf("batch argument %q contains %%, \" or a newline, which cmd.exe cannot receive literally; run an .exe directly instead", arg)
		}
		line.WriteString(` "`)
		line.WriteString(arg)
		line.WriteByte('"')
	}
	line.WriteByte('"')
	return line.String(), nil
}

// cmdExe is the command interpreter a batch file runs in, as the command's own
// environment names it.
func cmdExe(env []string) string {
	if path := envValue(env, "COMSPEC"); filepath.IsAbs(path) {
		return path
	}
	if root := envValue(env, "SystemRoot"); filepath.IsAbs(root) {
		return filepath.Join(root, "System32", "cmd.exe")
	}
	return `C:\Windows\System32\cmd.exe`
}

// joinJob puts the suspended with its Job Object and resumes it.
func joinJob(job windows.Handle, pid int) error {
	const rights = windows.PROCESS_SET_QUOTA | windows.PROCESS_TERMINATE | windows.PROCESS_SUSPEND_RESUME
	proc, err := windows.OpenProcess(rights, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(proc)
	if err := windows.AssignProcessToJobObject(job, proc); err != nil {
		return err
	}
	if status, _, _ := resumeProcess.Call(uintptr(proc)); status != 0 {
		return fmt.Errorf("appworker: resuming the command: %v", windows.NTStatus(status))
	}
	return nil
}

// wait reports one command's end. Ending the leader closes its Job Object,
// which stops every process it started, however far it detached.
func (w *worker) wait(r *running, timeoutMs int) {
	if timeoutMs > 0 {
		t := time.AfterFunc(time.Duration(timeoutMs)*time.Millisecond, func() { w.endRun(r, "timeout") })
		defer t.Stop()
	}
	_ = r.cmd.Wait()
	w.closeJob(r)
	w.rmu.Lock()
	delete(w.leaders, r.cmd.Process.Pid)
	owned, end := r.owned, r.end
	if !owned {
		delete(w.runs, r.id)
	}
	w.rmu.Unlock()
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

// endRun names how a command ends and stops its whole Job Object, then waits
// for its Done to be sent.
func (w *worker) endRun(r *running, end string) {
	w.rmu.Lock()
	if r.end == "" {
		r.end = end
	}
	w.rmu.Unlock()
	w.terminateJob(r)
	select {
	case <-r.done:
	case <-time.After(500 * time.Millisecond):
	}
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

// stopAll stops every command and everything they started, and returns once
// every command's Done is sent.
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
		w.terminateJob(r)
	}
	for _, r := range runs {
		<-r.done
	}
}

// job takes this run's Job Object handle out of the run, so only one caller
// acts on it.
func (w *worker) job(r *running) windows.Handle {
	w.rmu.Lock()
	defer w.rmu.Unlock()
	job := r.sys.job
	r.sys.job = 0
	return job
}

// terminateJob kills the command and every process it started.
func (w *worker) terminateJob(r *running) {
	if job := w.job(r); job != 0 {
		_ = windows.TerminateJobObject(job, 1)
		_ = windows.CloseHandle(job)
	}
}

// closeJob lets the job's last handle go, so its commands go with it.
func (w *worker) closeJob(r *running) {
	if job := w.job(r); job != 0 {
		_ = windows.CloseHandle(job)
	}
}

// Find finds the program argv0 names, as the command's own environment sees it:
// a path with a folder in it, relative to dir, or a name in its PATH. Windows
// adds the extensions in PATHEXT, and relative PATH entries are skipped so a
// folder beside the document cannot shadow a program. The worker calls it for
// every command. Hyperclay Desktop calls it too for an HTML file in a browser tab,
// before the question, and starts the path it answered.
func Find(argv0, dir string, env []string) (string, bool) {
	exts := pathExts(env)
	if strings.ContainsAny(argv0, `\/:`) {
		path := argv0
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		if runnable(path) {
			return path, true
		}
		for _, ext := range exts {
			if runnable(path + ext) {
				return path + ext, true
			}
		}
		return "", false
	}
	for _, folder := range filepath.SplitList(envValue(env, "PATH")) {
		if folder == "" || !filepath.IsAbs(folder) {
			continue
		}
		for _, ext := range exts {
			if path := filepath.Join(folder, argv0+ext); runnable(path) {
				return path, true
			}
		}
		if path := filepath.Join(folder, argv0); runnable(path) {
			return path, true
		}
	}
	return "", false
}

// pathExts is the extension list Windows searches, as the command's own
// environment names it.
func pathExts(env []string) []string {
	spec := envValue(env, "PATHEXT")
	if spec == "" {
		spec = defaultPathExt
	}
	var exts []string
	for _, ext := range strings.Split(spec, ";") {
		ext = strings.TrimSpace(ext)
		if ext == "" {
			continue
		}
		if !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}
		exts = append(exts, ext)
	}
	return exts
}

// runnable reports whether path is a plain file Windows can start.
func runnable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// envValue is name's last value in env, whatever its case, as Windows reads it.
func envValue(env []string, name string) string {
	value := ""
	for _, entry := range env {
		if key, rest, ok := strings.Cut(entry, "="); ok && strings.EqualFold(key, name) {
			value = rest
		}
	}
	return value
}
