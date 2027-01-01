//go:build windows

package svcrun

import (
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// job is the job object a worker is put in, which kills it when the job's last
// handle closes.
type job struct {
	handle windows.Handle
}

// isolate keeps the worker from opening a console window of its own.
func isolate(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NO_WINDOW
}

// assign puts a started worker in a job object that kills it with Hyperclay Desktop.
func assign(cmd *exec.Cmd) *job {
	handle, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(handle, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(handle)
		return nil
	}
	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		windows.CloseHandle(handle)
		return nil
	}
	defer windows.CloseHandle(proc)
	if err := windows.AssignProcessToJobObject(handle, proc); err != nil {
		windows.CloseHandle(handle)
		return nil
	}
	return &job{handle: handle}
}

// attach puts the started worker in a job object, and answers how to close it
// after the worker exits.
func attach(cmd *exec.Cmd) (func(), error) {
	j := assign(cmd)
	if j == nil {
		return nil, nil
	}
	return j.close, nil
}

func (j *job) close() {
	if j != nil && j.handle != 0 {
		windows.CloseHandle(j.handle)
		j.handle = 0
	}
}

// killTree kills the worker and everything in its job.
func killTree(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
}
