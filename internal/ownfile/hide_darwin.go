package ownfile

import "os/exec"

// hideLink keeps the link out of Finder and Launchpad. A link that stays
// visible still works, so a failure changes nothing.
func hideLink(path string) { _ = exec.Command("/usr/bin/chflags", "-h", "hidden", path).Run() }
