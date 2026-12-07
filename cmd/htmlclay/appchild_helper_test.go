//go:build !windows

package main

import (
	"bufio"
	"encoding/json"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"

	"github.com/panphora/htmlclay/internal/htmlfileapps"
	"github.com/panphora/htmlclay/internal/procsweep"
)

// runFakeAppChild is a window process without a window: it says hello with the
// secret, starts a command that leaves its process group holding the session
// pipe and reports its pid through an open frame, answers push focus with an
// open frame naming the token, and on push quit exits without stopping the
// command, as a crashed window would.
func runFakeAppChild() int {
	in := bufio.NewReader(os.Stdin)
	secret, _ := in.ReadString('\n')
	out := json.NewEncoder(os.Stdout)
	out.Encode(map[string]any{"type": "hello", "v": htmlfileapps.ProtocolVersion, "id": os.Args[2], "pid": os.Getpid(), "secret": strings.TrimSpace(secret)})
	for {
		line, err := in.ReadBytes('\n')
		if err != nil {
			return 0
		}
		var f htmlfileapps.Frame
		json.Unmarshal(line, &f)
		switch {
		case f.Type == "launch":
			cmd := exec.Command("/bin/bash", "-c", "exec -a sleep-"+os.Getenv(procsweep.TestMarkerEnv)+" sleep 300")
			cmd.ExtraFiles = []*os.File{os.NewFile(3, "session")}
			cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			if cmd.Start() == nil {
				out.Encode(map[string]any{"type": "open", "url": "https://pid.test/" + strconv.Itoa(cmd.Process.Pid)})
			}
		case f.Type == "push" && f.Name == "focus":
			out.Encode(map[string]any{"type": "open", "url": "https://focus.test/" + f.Message})
		case f.Type == "push" && f.Name == "quit":
			return 0
		}
	}
}
