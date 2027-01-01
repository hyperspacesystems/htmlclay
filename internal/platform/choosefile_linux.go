//go:build linux

package platform

import (
	"errors"
	"os"
	"os/exec"
	"strings"

	"github.com/panphora/htmlclay/internal/pagename"
)

func chooseFile(title, dir string) (string, bool, error) {
	if bin, err := exec.LookPath("zenity"); err == nil {
		return runChooser(exec.Command(bin, zenityFileArgs(title, dir)...))
	}
	if bin, err := exec.LookPath("kdialog"); err == nil {
		start := dir
		if start == "" {
			start, _ = os.UserHomeDir()
		}
		return runChooser(exec.Command(bin, "--title", title, "--getopenfilename", start, strings.Join(pagename.Globs(), " ")+"|HTML files"))
	}
	return "", false, errors.New("no native dialog tool (zenity or kdialog) found")
}

func zenityFileArgs(title, dir string) []string {
	args := []string{"--file-selection", "--title=" + title, "--file-filter=HTML files | " + strings.Join(pagename.Globs(), " ")}
	if dir != "" {
		args = append(args, "--filename="+dir+"/")
	}
	return args
}

// runChooser runs a chooser that prints the path and exits 0, or exits 1 when
// cancelled.
func runChooser(cmd *exec.Cmd) (string, bool, error) {
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	path := strings.TrimRight(string(out), "\r\n")
	return path, path != "", nil
}
